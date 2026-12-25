package service

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type fakeForecastQuerier struct {
	store.Querier
	mu            sync.Mutex
	products      []store.ListProductsForForecastRow
	outSums       []store.SumOutMovementsSinceRow
	firstMoves    []store.ListProductFirstMovementsRow
	lastOutMoves  []store.ListProductLastOutMovementsRow
	alerts        []store.Alert
	nextAlertID   int64
	lastSinceTime time.Time
}

func newFakeForecastQuerier() *fakeForecastQuerier {
	return &fakeForecastQuerier{nextAlertID: 1}
}

func (f *fakeForecastQuerier) WithTx(_ context.Context, fn TxFunc) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fn(f)
}

func (f *fakeForecastQuerier) ListProductsForForecast(_ context.Context) ([]store.ListProductsForForecastRow, error) {
	return append([]store.ListProductsForForecastRow(nil), f.products...), nil
}

func (f *fakeForecastQuerier) SumOutMovementsSince(_ context.Context, since time.Time) ([]store.SumOutMovementsSinceRow, error) {
	f.lastSinceTime = since
	return append([]store.SumOutMovementsSinceRow(nil), f.outSums...), nil
}

func (f *fakeForecastQuerier) ListProductFirstMovements(_ context.Context) ([]store.ListProductFirstMovementsRow, error) {
	return append([]store.ListProductFirstMovementsRow(nil), f.firstMoves...), nil
}

func (f *fakeForecastQuerier) ListProductLastOutMovements(_ context.Context) ([]store.ListProductLastOutMovementsRow, error) {
	return append([]store.ListProductLastOutMovementsRow(nil), f.lastOutMoves...), nil
}

func (f *fakeForecastQuerier) GetProductForUpdate(_ context.Context, id int64) (store.GetProductForUpdateRow, error) {
	for _, p := range f.products {
		if p.ID == id {
			return store.GetProductForUpdateRow{
				ID:           p.ID,
				Sku:          p.Sku,
				Name:         p.Name,
				CurrentQty:   p.CurrentQty,
				ReorderPoint: p.ReorderPoint,
				LeadTimeDays: p.LeadTimeDays,
			}, nil
		}
	}
	return store.GetProductForUpdateRow{}, sql.ErrNoRows
}

func (f *fakeForecastQuerier) GetActiveAlertByProductAndType(_ context.Context, arg store.GetActiveAlertByProductAndTypeParams) (store.Alert, error) {
	for _, a := range f.alerts {
		if a.ProductID == arg.ProductID && a.AlertType == arg.AlertType &&
			(a.Status == store.AlertsStatusOPEN || a.Status == store.AlertsStatusACKNOWLEDGED) {
			return a, nil
		}
	}
	return store.Alert{}, sql.ErrNoRows
}

func (f *fakeForecastQuerier) CreateAlert(_ context.Context, arg store.CreateAlertParams) (sql.Result, error) {
	id := f.nextAlertID
	f.nextAlertID++
	f.alerts = append(f.alerts, store.Alert{
		ID:        id,
		ProductID: arg.ProductID,
		AlertType: arg.AlertType,
		Status:    store.AlertsStatusOPEN,
		Message:   arg.Message,
		CreatedAt: time.Now().UTC(),
	})
	return fakeResult{lastID: id, rows: 1}, nil
}

func (f *fakeForecastQuerier) CountOpenAlerts(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int64
	for _, a := range f.alerts {
		if a.Status == store.AlertsStatusOPEN {
			count++
		}
	}
	return count, nil
}

type enqueuedAlertCall struct {
	alertID  int64
	deadline time.Time
}

type stubAlertEnqueuer struct {
	mu    sync.Mutex
	calls []enqueuedAlertCall
}

func (s *stubAlertEnqueuer) EnqueueAlertNotification(_ context.Context, alertID int64, deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, enqueuedAlertCall{alertID: alertID, deadline: deadline})
	return nil
}

func TestCalculateBurnRate(t *testing.T) {
	m := CalculateBurnRate(1, "SKU-BURN", 30, 10, 7, 150, 30)
	if math.Abs(m.DailyBurnRate-5.0) > 1e-9 {
		t.Fatalf("expected daily burn rate 5.0, got %f", m.DailyBurnRate)
	}
	if m.DaysUntilStockout == nil || math.Abs(*m.DaysUntilStockout-6.0) > 1e-9 {
		t.Fatalf("expected 6.0 days until stockout, got %v", m.DaysUntilStockout)
	}

	zero := CalculateBurnRate(2, "SKU-IDLE", 50, 10, 7, 0, 30)
	if zero.DailyBurnRate != 0 || zero.DaysUntilStockout != nil {
		t.Fatalf("expected zero burn rate and nil days until stockout, got %+v", zero)
	}
}

func TestForecastEvaluateAllProductsAndDeduplication(t *testing.T) {
	now := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	fq := newFakeForecastQuerier()
	fq.products = []store.ListProductsForForecastRow{
		// 1: LOW_STOCK (qty 4 <= reorder 10)
		{ID: 1, Sku: "SKU-LOW", Name: "Bolt M6", CurrentQty: 4, ReorderPoint: 10, LeadTimeDays: 7},
		// 2: PROJECTED_STOCKOUT (qty 25 > reorder 10, burn 5/day => 5 days <= lead time 7)
		{ID: 2, Sku: "SKU-FAST", Name: "Packing Tape", CurrentQty: 25, ReorderPoint: 10, LeadTimeDays: 7},
		// 3: DEAD_STOCK (qty 40 > reorder 5, first movement 120d ago, no OUT in 90d)
		{ID: 3, Sku: "SKU-DEAD", Name: "Legacy Cable", CurrentQty: 40, ReorderPoint: 5, LeadTimeDays: 7},
		// 4: HEALTHY (qty 100 > reorder 10, burn 2/day => 50 days > lead time 7, active OUT yesterday)
		{ID: 4, Sku: "SKU-OK", Name: "Cardboard Box", CurrentQty: 100, ReorderPoint: 10, LeadTimeDays: 7},
		// 5: NEW product with no movements yet (should NOT trigger DEAD_STOCK)
		{ID: 5, Sku: "SKU-NEW", Name: "New Sensor", CurrentQty: 20, ReorderPoint: 5, LeadTimeDays: 7},
	}
	fq.outSums = []store.SumOutMovementsSinceRow{
		{ProductID: 2, TotalOutQty: 150}, // 5/day over 30d
		{ProductID: 4, TotalOutQty: 60},  // 2/day over 30d
	}
	fq.firstMoves = []store.ListProductFirstMovementsRow{
		{ProductID: 3, FirstMovementAt: now.AddDate(0, 0, -120)},
		{ProductID: 4, FirstMovementAt: now.AddDate(0, 0, -120)},
	}
	fq.lastOutMoves = []store.ListProductLastOutMovementsRow{
		{ProductID: 3, LastOutAt: now.AddDate(0, 0, -100)},
		{ProductID: 4, LastOutAt: now.AddDate(0, 0, -1)},
	}

	enqueuer := &stubAlertEnqueuer{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := NewValkeyEventBus(nil, logger)
	_, sseCh, cancel := bus.Subscribe()
	defer cancel()

	svc := NewForecastService(fq, fq, enqueuer, ForecastConfig{
		WindowDays:          30,
		DeadStockWindowDays: 90,
		NotifyMaxAge:        12 * time.Hour,
	}, logger)
	svc.nowFn = func() time.Time { return now }
	svc.SetEventPublisher(bus)

	summary, err := svc.EvaluateAllProducts(context.Background())
	if err != nil {
		t.Fatalf("EvaluateAllProducts failed: %v", err)
	}
	if summary.EvaluatedProducts != 5 {
		t.Fatalf("expected 5 evaluated products, got %d", summary.EvaluatedProducts)
	}
	if summary.AlertsCreated != 3 {
		t.Fatalf("expected 3 alerts created (LOW_STOCK, PROJECTED_STOCKOUT, DEAD_STOCK), got %d", summary.AlertsCreated)
	}
	if summary.NotificationsEnqueued != 3 {
		t.Fatalf("expected 3 enqueued notifications, got %d", summary.NotificationsEnqueued)
	}

	expectedTypes := map[int64]store.AlertsAlertType{
		1: store.AlertsAlertTypeLOWSTOCK,
		2: store.AlertsAlertTypePROJECTEDSTOCKOUT,
		3: store.AlertsAlertTypeDEADSTOCK,
	}
	for _, a := range fq.alerts {
		want, ok := expectedTypes[a.ProductID]
		if !ok || a.AlertType != want {
			t.Fatalf("unexpected alert created: %+v", a)
		}
		delete(expectedTypes, a.ProductID)
	}
	if len(expectedTypes) != 0 {
		t.Fatalf("missing expected alerts: %+v", expectedTypes)
	}

	// Verify outage-safe deadline propagated to Asynq enqueuer.
	wantDeadline := now.Add(12 * time.Hour)
	for _, call := range enqueuer.calls {
		if !call.deadline.Equal(wantDeadline) {
			t.Fatalf("expected deadline %s, got %s", wantDeadline, call.deadline)
		}
	}

	// Verify SSE alert badge events were published.
	select {
	case evt := <-sseCh:
		if evt.Alert == nil || evt.Channel != ChannelInventoryAlerts {
			t.Fatalf("expected alert event on %s, got %+v", ChannelInventoryAlerts, evt)
		}
	default:
		t.Fatal("expected at least one SSE alert event published")
	}

	// Second pass must deduplicate all 3 OPEN alerts and enqueue 0 new notifications.
	summary2, err := svc.EvaluateAllProducts(context.Background())
	if err != nil {
		t.Fatalf("second EvaluateAllProducts failed: %v", err)
	}
	if summary2.AlertsCreated != 0 || summary2.AlertsDeduplicated != 3 || summary2.NotificationsEnqueued != 0 {
		t.Fatalf("expected full deduplication on second run, got %+v", summary2)
	}
	if len(enqueuer.calls) != 3 {
		t.Fatalf("expected no additional notifications enqueued, total=%d", len(enqueuer.calls))
	}
}
