package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type fakePhase8Querier struct {
	store.Querier
	mu        sync.Mutex
	products  []store.ListProductsForForecastRow
	alerts    map[int64]store.Alert
	outSums   []store.SumOutMovementsSinceRow
	movements []store.ListStockMovementsRow
	valuation store.GetInventoryValuationRow
}

func newFakePhase8Querier() *fakePhase8Querier {
	return &fakePhase8Querier{
		alerts: make(map[int64]store.Alert),
	}
}

func (f *fakePhase8Querier) findProduct(id int64) store.ListProductsForForecastRow {
	for _, p := range f.products {
		if p.ID == id {
			return p
		}
	}
	return store.ListProductsForForecastRow{}
}

func (f *fakePhase8Querier) ListAlerts(_ context.Context, arg store.ListAlertsParams) ([]store.ListAlertsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := make([]store.ListAlertsRow, 0)
	for _, a := range f.alerts {
		if arg.Status.Valid && a.Status != arg.Status.AlertsStatus {
			continue
		}
		p := f.findProduct(a.ProductID)
		rows = append(rows, store.ListAlertsRow{
			ID:                  a.ID,
			ProductID:           a.ProductID,
			ProductSku:          p.Sku,
			ProductName:         p.Name,
			ProductCurrentQty:   p.CurrentQty,
			ProductReorderPoint: p.ReorderPoint,
			AlertType:           a.AlertType,
			Status:              a.Status,
			Message:             a.Message,
			CreatedAt:           a.CreatedAt,
			ResolvedAt:          a.ResolvedAt,
		})
	}
	if int(arg.Limit) > 0 && len(rows) > int(arg.Limit) {
		rows = rows[:arg.Limit]
	}
	return rows, nil
}

func (f *fakePhase8Querier) CountAlerts(_ context.Context, arg store.CountAlertsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int64
	for _, a := range f.alerts {
		if !arg.Status.Valid || a.Status == arg.Status.AlertsStatus {
			count++
		}
	}
	return count, nil
}

func (f *fakePhase8Querier) CountOpenAlerts(_ context.Context) (int64, error) {
	return f.CountAlerts(context.Background(), store.CountAlertsParams{
		Status: store.NullAlertsStatus{AlertsStatus: store.AlertsStatusOPEN, Valid: true},
	})
}

func (f *fakePhase8Querier) GetAlertCountsByStatus(_ context.Context) (store.GetAlertCountsByStatusRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var row store.GetAlertCountsByStatusRow
	for _, a := range f.alerts {
		switch a.Status {
		case store.AlertsStatusOPEN:
			row.OpenCount++
		case store.AlertsStatusACKNOWLEDGED:
			row.AcknowledgedCount++
		case store.AlertsStatusRESOLVED:
			row.ResolvedCount++
		}
	}
	return row, nil
}

func (f *fakePhase8Querier) GetAlertByID(_ context.Context, id int64) (store.GetAlertByIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.alerts[id]
	if !ok {
		return store.GetAlertByIDRow{}, sql.ErrNoRows
	}
	p := f.findProduct(a.ProductID)
	return store.GetAlertByIDRow{
		ID:                  a.ID,
		ProductID:           a.ProductID,
		ProductSku:          p.Sku,
		ProductName:         p.Name,
		ProductCurrentQty:   p.CurrentQty,
		ProductReorderPoint: p.ReorderPoint,
		AlertType:           a.AlertType,
		Status:              a.Status,
		Message:             a.Message,
		CreatedAt:           a.CreatedAt,
		ResolvedAt:          a.ResolvedAt,
	}, nil
}

func (f *fakePhase8Querier) AcknowledgeAlert(_ context.Context, id int64) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.alerts[id]
	if !ok || a.Status != store.AlertsStatusOPEN {
		return fakeResult{rows: 0}, nil
	}
	a.Status = store.AlertsStatusACKNOWLEDGED
	f.alerts[id] = a
	return fakeResult{rows: 1}, nil
}

func (f *fakePhase8Querier) ResolveAlert(_ context.Context, id int64) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.alerts[id]
	if !ok || a.Status == store.AlertsStatusRESOLVED {
		return fakeResult{rows: 0}, nil
	}
	a.Status = store.AlertsStatusRESOLVED
	a.ResolvedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	f.alerts[id] = a
	return fakeResult{rows: 1}, nil
}

func (f *fakePhase8Querier) GetInventoryValuation(_ context.Context) (store.GetInventoryValuationRow, error) {
	return f.valuation, nil
}

func (f *fakePhase8Querier) CountProducts(_ context.Context, arg store.CountProductsParams) (int64, error) {
	lowOnly, _ := arg.LowStockOnly.(bool)
	var count int64
	for _, p := range f.products {
		if !lowOnly || p.CurrentQty <= p.ReorderPoint {
			count++
		}
	}
	return count, nil
}

func (f *fakePhase8Querier) SumOutMovementsSince(_ context.Context, _ time.Time) ([]store.SumOutMovementsSinceRow, error) {
	return append([]store.SumOutMovementsSinceRow(nil), f.outSums...), nil
}

func (f *fakePhase8Querier) ListProductsForForecast(_ context.Context) ([]store.ListProductsForForecastRow, error) {
	return append([]store.ListProductsForForecastRow(nil), f.products...), nil
}

func (f *fakePhase8Querier) ListStockMovements(_ context.Context, _ store.ListStockMovementsParams) ([]store.ListStockMovementsRow, error) {
	return append([]store.ListStockMovementsRow(nil), f.movements...), nil
}

func TestAlertServiceLifecycleRBACAndSSE(t *testing.T) {
	fq := newFakePhase8Querier()
	fq.products = []store.ListProductsForForecastRow{
		{ID: 1, Sku: "SKU-001", Name: "Hex Nut", CurrentQty: 2, ReorderPoint: 10, LeadTimeDays: 7},
	}
	fq.alerts[100] = store.Alert{
		ID:        100,
		ProductID: 1,
		AlertType: store.AlertsAlertTypeLOWSTOCK,
		Status:    store.AlertsStatusOPEN,
		Message:   "Low stock",
		CreatedAt: time.Now().UTC(),
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := NewValkeyEventBus(nil, logger)
	_, sseCh, cancel := bus.Subscribe()
	defer cancel()

	svc := NewAlertService(fq, logger)
	svc.SetEventPublisher(bus)

	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}
	staff := Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}

	// Viewer can list alerts, but cannot acknowledge or resolve.
	list, err := svc.ListAlerts(context.Background(), viewer, AlertFilter{Status: store.AlertsStatusOPEN})
	if err != nil || list.Total != 1 || list.Counts.Open != 1 {
		t.Fatalf("unexpected ListAlerts result: err=%v list=%+v", err, list)
	}
	if _, err := svc.ListAlerts(context.Background(), viewer, AlertFilter{Status: "INVALID"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid status filter, got %v", err)
	}
	if _, err := svc.AcknowledgeAlert(context.Background(), viewer, 100); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer acknowledge, got %v", err)
	}
	if _, err := svc.ResolveAlert(context.Background(), viewer, 100); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer resolve, got %v", err)
	}

	// Staff acknowledges OPEN -> ACKNOWLEDGED; SSE open count drops to 0.
	acked, err := svc.AcknowledgeAlert(context.Background(), staff, 100)
	if err != nil || acked.Status != store.AlertsStatusACKNOWLEDGED {
		t.Fatalf("AcknowledgeAlert failed: err=%v row=%+v", err, acked)
	}
	select {
	case evt := <-sseCh:
		if evt.Alert == nil || evt.Alert.OpenCount != 0 {
			t.Fatalf("expected SSE OpenCount=0 after acknowledge, got %+v", evt.Alert)
		}
	default:
		t.Fatal("expected SSE event on acknowledge")
	}

	// Re-acknowledging returns ErrConflict.
	if _, err := svc.AcknowledgeAlert(context.Background(), staff, 100); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate acknowledge, got %v", err)
	}

	// Staff resolves ACKNOWLEDGED -> RESOLVED.
	resolved, err := svc.ResolveAlert(context.Background(), staff, 100)
	if err != nil || resolved.Status != store.AlertsStatusRESOLVED || !resolved.ResolvedAt.Valid {
		t.Fatalf("ResolveAlert failed: err=%v row=%+v", err, resolved)
	}
	if _, err := svc.ResolveAlert(context.Background(), staff, 100); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate resolve, got %v", err)
	}
	if _, err := svc.ResolveAlert(context.Background(), staff, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on unknown alert, got %v", err)
	}
}

func TestDashboardServiceOverview(t *testing.T) {
	fq := newFakePhase8Querier()
	fq.valuation = store.GetInventoryValuationRow{
		TotalSkus:      3,
		TotalUnits:     120,
		TotalCostValue: "1450.50",
	}
	fq.products = []store.ListProductsForForecastRow{
		{ID: 1, Sku: "SKU-EMPTY", Name: "Empty Part", CurrentQty: 0, ReorderPoint: 5, LeadTimeDays: 7},
		{ID: 2, Sku: "SKU-SOON", Name: "Fast Mover", CurrentQty: 15, ReorderPoint: 5, LeadTimeDays: 7},
		{ID: 3, Sku: "SKU-SAFE", Name: "Slow Mover", CurrentQty: 105, ReorderPoint: 10, LeadTimeDays: 7},
	}
	fq.outSums = []store.SumOutMovementsSinceRow{
		{ProductID: 2, TotalOutQty: 90}, // 3.0/day => 5.0 days <= 7d lead time
	}
	fq.alerts[1] = store.Alert{ID: 1, ProductID: 1, AlertType: store.AlertsAlertTypeLOWSTOCK, Status: store.AlertsStatusOPEN}

	svc := NewDashboardService(fq, 30)
	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}

	overview, err := svc.GetOverview(context.Background(), viewer)
	if err != nil {
		t.Fatalf("GetOverview failed: %v", err)
	}
	if overview.KPIs.TotalSKUs != 3 || overview.KPIs.TotalUnits != 120 || overview.KPIs.TotalCostValue != "1450.50" {
		t.Fatalf("unexpected KPIs: %+v", overview.KPIs)
	}
	if overview.KPIs.LowStockSKUs != 1 || overview.KPIs.OpenAlerts != 1 || overview.KPIs.OutboundUnits30d != 90 {
		t.Fatalf("unexpected alert/velocity KPIs: %+v", overview.KPIs)
	}
	if len(overview.AtRiskSKUs) != 2 || overview.AtRiskSKUs[0].SKU != "SKU-EMPTY" || overview.AtRiskSKUs[1].SKU != "SKU-SOON" {
		t.Fatalf("unexpected AtRiskSKUs ordering: %+v", overview.AtRiskSKUs)
	}
}

func TestPasswordDoSAndMalformedPHCHardening(t *testing.T) {
	oversized := strings.Repeat("A", 2048)

	if _, err := HashPassword(oversized); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation when hashing oversized password, got %v", err)
	}

	validHash, err := HashPassword("ValidPass123456!")
	if err != nil {
		t.Fatalf("HashPassword valid failed: %v", err)
	}
	ok, err := VerifyPassword(oversized, validHash)
	if err != nil || ok {
		t.Fatalf("expected oversized password VerifyPassword=(false, nil), got (%v, %v)", ok, err)
	}

	// Malformed PHC hash claiming 4 GiB Argon2id memory must be rejected without allocating memory.
	maliciousPHC := "$argon2id$v=19$m=4194304,t=3,p=4$c21hcnQtaW52LWR1bW15IQ$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := VerifyPassword("ValidPass123456!", maliciousPHC); err == nil {
		t.Fatal("expected error for out-of-bounds Argon2id memory parameter")
	}

	// AuthService.Login must reject oversized passwords before touching DB.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc := NewAuthService(newFakePhase8Querier(), nil, validator.New(), logger)
	if _, _, err := authSvc.Login(context.Background(), "admin@local", oversized, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized on oversized login password, got %v", err)
	}
}
