package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const (
	defaultForecastWindowDays  = 30
	defaultDeadStockWindowDays = 90
	defaultAlertNotifyMaxAge   = 12 * time.Hour
	maxAlertMessageLen         = 255
)

// AlertNotificationEnqueuer schedules asynchronous alert notification jobs with an outage-safe deadline.
type AlertNotificationEnqueuer interface {
	EnqueueAlertNotification(ctx context.Context, alertID int64, deadline time.Time) error
}

// ForecastConfig controls rolling burn-rate and dead-stock evaluation windows.
type ForecastConfig struct {
	WindowDays          int
	DeadStockWindowDays int
	NotifyMaxAge        time.Duration
}

// BurnRateMetrics captures 30-day consumption velocity and projected stockout horizon for a product.
type BurnRateMetrics struct {
	ProductID         int64
	SKU               string
	CurrentQty        int32
	ReorderPoint      int32
	LeadTimeDays      int32
	TotalOutWindow    int64
	DailyBurnRate     float64
	DaysUntilStockout *float64
}

// ForecastSummary reports counts from a single catalog-wide forecast pass.
type ForecastSummary struct {
	EvaluatedProducts     int
	AlertsCreated         int
	AlertsDeduplicated    int
	NotificationsEnqueued int
	NotificationErrors    int
}

type alertCandidate struct {
	AlertType store.AlertsAlertType
	Message   string
}

// ForecastService computes 30-day burn rates, creates deduplicated OPEN alerts, and enqueues notifications.
type ForecastService struct {
	queries   store.Querier
	tx        TxRunner
	enqueuer  AlertNotificationEnqueuer
	publisher EventPublisher
	cfg       ForecastConfig
	logger    *slog.Logger
	nowFn     func() time.Time
}

// NewForecastService constructs a ForecastService with sane defaults.
func NewForecastService(
	queries store.Querier,
	tx TxRunner,
	enqueuer AlertNotificationEnqueuer,
	cfg ForecastConfig,
	logger *slog.Logger,
) *ForecastService {
	if cfg.WindowDays <= 0 {
		cfg.WindowDays = defaultForecastWindowDays
	}
	if cfg.DeadStockWindowDays <= 0 {
		cfg.DeadStockWindowDays = defaultDeadStockWindowDays
	}
	if cfg.NotifyMaxAge <= 0 {
		cfg.NotifyMaxAge = defaultAlertNotifyMaxAge
	}
	return &ForecastService{
		queries:  queries,
		tx:       tx,
		enqueuer: enqueuer,
		cfg:      cfg,
		logger:   logger,
		nowFn:    func() time.Time { return time.Now().UTC() },
	}
}

// SetEventPublisher attaches a best-effort publisher for real-time SSE alert badge updates.
func (s *ForecastService) SetEventPublisher(pub EventPublisher) {
	s.publisher = pub
}

// CalculateBurnRate computes daily burn rate and projected days until stockout over windowDays.
func CalculateBurnRate(
	productID int64,
	sku string,
	currentQty int32,
	reorderPoint int32,
	leadTimeDays int32,
	totalOut int64,
	windowDays int,
) BurnRateMetrics {
	if windowDays <= 0 {
		windowDays = defaultForecastWindowDays
	}
	if totalOut < 0 {
		totalOut = 0
	}

	metrics := BurnRateMetrics{
		ProductID:      productID,
		SKU:            sku,
		CurrentQty:     currentQty,
		ReorderPoint:   reorderPoint,
		LeadTimeDays:   leadTimeDays,
		TotalOutWindow: totalOut,
	}

	if totalOut > 0 {
		rate := float64(totalOut) / float64(windowDays)
		metrics.DailyBurnRate = rate
		days := float64(currentQty) / rate
		metrics.DaysUntilStockout = &days
	}
	return metrics
}

// EvaluateAllProducts scans all catalog products, inserts deduplicated OPEN alerts, and enqueues notifications.
func (s *ForecastService) EvaluateAllProducts(ctx context.Context) (ForecastSummary, error) {
	now := s.nowFn().UTC()
	burnSince := now.AddDate(0, 0, -s.cfg.WindowDays)
	deadCutoff := now.AddDate(0, 0, -s.cfg.DeadStockWindowDays)

	products, err := s.queries.ListProductsForForecast(ctx)
	if err != nil {
		return ForecastSummary{}, fmt.Errorf("list products for forecast: %w", err)
	}

	outRows, err := s.queries.SumOutMovementsSince(ctx, burnSince)
	if err != nil {
		return ForecastSummary{}, fmt.Errorf("sum outbound movements since %s: %w", burnSince.Format(time.RFC3339), err)
	}
	outByProduct := make(map[int64]int64, len(outRows))
	for _, row := range outRows {
		outByProduct[row.ProductID] = row.TotalOutQty
	}

	firstRows, err := s.queries.ListProductFirstMovements(ctx)
	if err != nil {
		return ForecastSummary{}, fmt.Errorf("list first product movements: %w", err)
	}
	firstByProduct := make(map[int64]time.Time, len(firstRows))
	for _, row := range firstRows {
		firstByProduct[row.ProductID] = row.FirstMovementAt.UTC()
	}

	lastOutRows, err := s.queries.ListProductLastOutMovements(ctx)
	if err != nil {
		return ForecastSummary{}, fmt.Errorf("list last outbound product movements: %w", err)
	}
	lastOutByProduct := make(map[int64]time.Time, len(lastOutRows))
	for _, row := range lastOutRows {
		lastOutByProduct[row.ProductID] = row.LastOutAt.UTC()
	}

	var summary ForecastSummary
	summary.EvaluatedProducts = len(products)
	deadline := now.Add(s.cfg.NotifyMaxAge)

	for _, prod := range products {
		metrics := CalculateBurnRate(
			prod.ID,
			prod.Sku,
			prod.CurrentQty,
			prod.ReorderPoint,
			prod.LeadTimeDays,
			outByProduct[prod.ID],
			s.cfg.WindowDays,
		)

		firstAt, hasFirst := firstByProduct[prod.ID]
		lastOutAt, hasLastOut := lastOutByProduct[prod.ID]
		candidates := evaluateProductCandidates(prod, metrics, hasFirst, firstAt, hasLastOut, lastOutAt, deadCutoff, s.cfg.DeadStockWindowDays)

		for _, candidate := range candidates {
			alertID, created, createErr := s.createAlertIfNotActive(ctx, prod.ID, candidate)
			if createErr != nil {
				return summary, fmt.Errorf("create %s alert for product %d: %w", candidate.AlertType, prod.ID, createErr)
			}
			if !created {
				summary.AlertsDeduplicated++
				continue
			}

			summary.AlertsCreated++
			s.publishAlertBadge(ctx, prod.ID, prod.Sku, candidate.AlertType)

			if s.enqueuer != nil {
				if enqueueErr := s.enqueuer.EnqueueAlertNotification(ctx, alertID, deadline); enqueueErr != nil {
					summary.NotificationErrors++
					s.logger.Warn("enqueue alert notification failed",
						slog.Int64("alert_id", alertID),
						slog.Int64("product_id", prod.ID),
						slog.String("sku", prod.Sku),
						slog.Any("error", enqueueErr),
					)
				} else {
					summary.NotificationsEnqueued++
				}
			}
		}
	}

	s.logger.Info("forecast burn-rate evaluation complete",
		slog.Int("evaluated_products", summary.EvaluatedProducts),
		slog.Int("alerts_created", summary.AlertsCreated),
		slog.Int("alerts_deduplicated", summary.AlertsDeduplicated),
		slog.Int("notifications_enqueued", summary.NotificationsEnqueued),
		slog.Int("notification_errors", summary.NotificationErrors),
	)
	return summary, nil
}

func evaluateProductCandidates(
	prod store.ListProductsForForecastRow,
	metrics BurnRateMetrics,
	hasFirst bool,
	firstAt time.Time,
	hasLastOut bool,
	lastOutAt time.Time,
	deadCutoff time.Time,
	deadStockWindowDays int,
) []alertCandidate {
	var candidates []alertCandidate
	lowStock := prod.CurrentQty <= prod.ReorderPoint

	if lowStock {
		var msg string
		if metrics.DaysUntilStockout != nil {
			msg = fmt.Sprintf(
				"SKU %s is at or below reorder point (%d left, reorder %d; %.1f/day burn, ~%.1f days left).",
				prod.Sku, prod.CurrentQty, prod.ReorderPoint, metrics.DailyBurnRate, *metrics.DaysUntilStockout,
			)
		} else {
			msg = fmt.Sprintf(
				"SKU %s is at or below reorder point (%d left, reorder point %d).",
				prod.Sku, prod.CurrentQty, prod.ReorderPoint,
			)
		}
		candidates = append(candidates, alertCandidate{
			AlertType: store.AlertsAlertTypeLOWSTOCK,
			Message:   truncateMessage(msg, maxAlertMessageLen),
		})
	} else if metrics.DaysUntilStockout != nil && *metrics.DaysUntilStockout <= float64(prod.LeadTimeDays) {
		msg := fmt.Sprintf(
			"SKU %s projected to stock out in %.1f days (%d left, %.1f/day burn, %dd lead time).",
			prod.Sku, *metrics.DaysUntilStockout, prod.CurrentQty, metrics.DailyBurnRate, prod.LeadTimeDays,
		)
		candidates = append(candidates, alertCandidate{
			AlertType: store.AlertsAlertTypePROJECTEDSTOCKOUT,
			Message:   truncateMessage(msg, maxAlertMessageLen),
		})
	}

	if prod.CurrentQty > 0 && !lowStock && hasFirst && !firstAt.After(deadCutoff) {
		if !hasLastOut || !lastOutAt.After(deadCutoff) {
			msg := fmt.Sprintf(
				"SKU %s has %d unit(s) with no outbound movement in the last %d days.",
				prod.Sku, prod.CurrentQty, deadStockWindowDays,
			)
			candidates = append(candidates, alertCandidate{
				AlertType: store.AlertsAlertTypeDEADSTOCK,
				Message:   truncateMessage(msg, maxAlertMessageLen),
			})
		}
	}

	return candidates
}

func (s *ForecastService) createAlertIfNotActive(ctx context.Context, productID int64, candidate alertCandidate) (int64, bool, error) {
	var alertID int64
	var created bool

	err := s.tx.WithTx(ctx, func(q store.Querier) error {
		// Lock product row to serialize concurrent forecast runs for the same SKU.
		if _, err := q.GetProductForUpdate(ctx, productID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("lock product %d for alert dedup: %w", productID, err)
		}

		_, err := q.GetActiveAlertByProductAndType(ctx, store.GetActiveAlertByProductAndTypeParams{
			ProductID: productID,
			AlertType: candidate.AlertType,
		})
		if err == nil {
			// Active OPEN or ACKNOWLEDGED alert already exists for this SKU and alert type.
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check active alert: %w", err)
		}

		res, err := q.CreateAlert(ctx, store.CreateAlertParams{
			ProductID: productID,
			AlertType: candidate.AlertType,
			Message:   candidate.Message,
		})
		if err != nil {
			return fmt.Errorf("insert alert: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("read inserted alert id: %w", err)
		}
		alertID = id
		created = true
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return alertID, created, nil
}

func (s *ForecastService) publishAlertBadge(ctx context.Context, productID int64, sku string, alertType store.AlertsAlertType) {
	if s.publisher == nil {
		return
	}
	openCount, err := s.queries.CountOpenAlerts(ctx)
	if err != nil {
		s.logger.Warn("count open alerts for pubsub", slog.Any("error", err))
		return
	}
	if err := s.publisher.PublishAlertUpdate(ctx, AlertUpdateEvent{
		OpenCount: openCount,
		ProductID: productID,
		SKU:       sku,
		AlertType: string(alertType),
	}); err != nil {
		s.logger.Warn("publish alert update event", slog.Int64("product_id", productID), slog.Any("error", err))
	}
}

func truncateMessage(msg string, maxLen int) string {
	trimmed := strings.TrimSpace(msg)
	if len(trimmed) <= maxLen {
		return trimmed
	}
	runes := []rune(trimmed)
	if len(runes) <= maxLen {
		return trimmed
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
}
