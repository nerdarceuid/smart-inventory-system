package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const (
	dashboardMaxAlerts    = 5
	dashboardMaxAtRisk    = 5
	dashboardMaxMovements = 6
)

// DashboardKPIs summarizes top-level warehouse health metrics.
type DashboardKPIs struct {
	TotalSKUs          int64
	TotalUnits         int64
	TotalCostValue     string
	LowStockSKUs       int64
	OpenAlerts         int64
	AcknowledgedAlerts int64
	OutboundUnits30d   int64
}

// AtRiskProduct captures a product approaching stockout or sitting at/below its reorder point.
type AtRiskProduct struct {
	ID                int64
	SKU               string
	Name              string
	CurrentQty        int32
	ReorderPoint      int32
	LeadTimeDays      int32
	DailyBurnRate     float64
	DaysUntilStockout *float64
}

// DashboardOverview bundles KPI cards, open alerts, burn-rate watchlist, and recent ledger activity.
type DashboardOverview struct {
	KPIs            DashboardKPIs
	OpenAlerts      []store.ListAlertsRow
	AtRiskSKUs      []AtRiskProduct
	RecentMovements []store.ListStockMovementsRow
}

// DashboardService aggregates executive and operational KPIs for the Overview screen.
type DashboardService struct {
	queries    store.Querier
	windowDays int
	nowFn      func() time.Time
}

// NewDashboardService constructs a DashboardService.
func NewDashboardService(queries store.Querier, windowDays int) *DashboardService {
	if windowDays <= 0 {
		windowDays = defaultForecastWindowDays
	}
	return &DashboardService{
		queries:    queries,
		windowDays: windowDays,
		nowFn:      func() time.Time { return time.Now().UTC() },
	}
}

// GetOverview loads dashboard KPI metrics, active OPEN alerts, burn-rate watchlist, and recent movements.
func (s *DashboardService) GetOverview(ctx context.Context, actor Actor) (DashboardOverview, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return DashboardOverview{}, err
	}

	valuation, err := s.queries.GetInventoryValuation(ctx)
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("get inventory valuation: %w", err)
	}

	lowStockCount, err := s.queries.CountProducts(ctx, store.CountProductsParams{
		LowStockOnly: true,
	})
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("count low stock products: %w", err)
	}

	alertCounts, err := s.queries.GetAlertCountsByStatus(ctx)
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("get alert counts: %w", err)
	}

	since := s.nowFn().UTC().AddDate(0, 0, -s.windowDays)
	outRows, err := s.queries.SumOutMovementsSince(ctx, since)
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("sum outbound movements: %w", err)
	}
	outByProduct := make(map[int64]int64, len(outRows))
	var totalOut30d int64
	for _, row := range outRows {
		outByProduct[row.ProductID] = row.TotalOutQty
		totalOut30d += row.TotalOutQty
	}

	openAlerts, err := s.queries.ListAlerts(ctx, store.ListAlertsParams{
		Status: store.NullAlertsStatus{AlertsStatus: store.AlertsStatusOPEN, Valid: true},
		Limit:  dashboardMaxAlerts,
		Offset: 0,
	})
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("list open alerts for dashboard: %w", err)
	}

	products, err := s.queries.ListProductsForForecast(ctx)
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("list products for dashboard burn-rate watchlist: %w", err)
	}
	atRisk := selectTopAtRiskProducts(products, outByProduct, s.windowDays, dashboardMaxAtRisk)

	recentMovements, err := s.queries.ListStockMovements(ctx, store.ListStockMovementsParams{
		Limit:  dashboardMaxMovements,
		Offset: 0,
	})
	if err != nil {
		return DashboardOverview{}, fmt.Errorf("list recent stock movements: %w", err)
	}

	costValue := valuation.TotalCostValue
	if costValue == "" {
		costValue = "0.00"
	}

	return DashboardOverview{
		KPIs: DashboardKPIs{
			TotalSKUs:          valuation.TotalSkus,
			TotalUnits:         valuation.TotalUnits,
			TotalCostValue:     costValue,
			LowStockSKUs:       lowStockCount,
			OpenAlerts:         alertCounts.OpenCount,
			AcknowledgedAlerts: alertCounts.AcknowledgedCount,
			OutboundUnits30d:   totalOut30d,
		},
		OpenAlerts:      openAlerts,
		AtRiskSKUs:      atRisk,
		RecentMovements: recentMovements,
	}, nil
}

func selectTopAtRiskProducts(
	products []store.ListProductsForForecastRow,
	outByProduct map[int64]int64,
	windowDays int,
	limit int,
) []AtRiskProduct {
	candidates := make([]AtRiskProduct, 0)
	for _, prod := range products {
		metrics := CalculateBurnRate(
			prod.ID,
			prod.Sku,
			prod.CurrentQty,
			prod.ReorderPoint,
			prod.LeadTimeDays,
			outByProduct[prod.ID],
			windowDays,
		)

		isLow := prod.CurrentQty <= prod.ReorderPoint
		isProjectedStockout := metrics.DaysUntilStockout != nil && *metrics.DaysUntilStockout <= float64(prod.LeadTimeDays)
		if !isLow && !isProjectedStockout {
			continue
		}

		candidates = append(candidates, AtRiskProduct{
			ID:                prod.ID,
			SKU:               prod.Sku,
			Name:              prod.Name,
			CurrentQty:        prod.CurrentQty,
			ReorderPoint:      prod.ReorderPoint,
			LeadTimeDays:      prod.LeadTimeDays,
			DailyBurnRate:     metrics.DailyBurnRate,
			DaysUntilStockout: metrics.DaysUntilStockout,
		})
	}

	slices.SortFunc(candidates, func(a, b AtRiskProduct) int {
		// Prioritize out-of-stock first, then shortest projected stockout horizon, then lowest current_qty.
		if (a.CurrentQty == 0) != (b.CurrentQty == 0) {
			if a.CurrentQty == 0 {
				return -1
			}
			return 1
		}
		if a.DaysUntilStockout != nil && b.DaysUntilStockout != nil {
			if c := cmp.Compare(*a.DaysUntilStockout, *b.DaysUntilStockout); c != 0 {
				return c
			}
		} else if (a.DaysUntilStockout != nil) != (b.DaysUntilStockout != nil) {
			if a.DaysUntilStockout != nil {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.CurrentQty, b.CurrentQty); c != 0 {
			return c
		}
		return cmp.Compare(a.SKU, b.SKU)
	})

	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}
