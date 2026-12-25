package handler

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubEventsQuerier struct {
	*stubStockQuerier
	alertMu    sync.Mutex
	openAlerts int64
}

func newStubEventsQuerier(openAlerts int64) *stubEventsQuerier {
	return &stubEventsQuerier{
		stubStockQuerier: newStubStockQuerier(),
		openAlerts:       openAlerts,
	}
}

func (q *stubEventsQuerier) CountOpenAlerts(_ context.Context) (int64, error) {
	q.alertMu.Lock()
	defer q.alertMu.Unlock()
	return q.openAlerts, nil
}

func (q *stubEventsQuerier) setOpenAlerts(n int64) {
	q.alertMu.Lock()
	defer q.alertMu.Unlock()
	q.openAlerts = n
}

type sseRecorder struct {
	mu      sync.Mutex
	header  http.Header
	code    int
	buf     bytes.Buffer
	flushed chan struct{}
}

func newSSERecorder() *sseRecorder {
	return &sseRecorder{
		header:  make(http.Header),
		code:    http.StatusOK,
		flushed: make(chan struct{}, 64),
	}
}

func (r *sseRecorder) Header() http.Header {
	return r.header
}

func (r *sseRecorder) WriteHeader(statusCode int) {
	r.mu.Lock()
	r.code = statusCode
	r.mu.Unlock()
}

func (r *sseRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	n, err := r.buf.Write(p)
	r.mu.Unlock()
	return n, err
}

func (r *sseRecorder) Flush() {
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

func (r *sseRecorder) BodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func (r *sseRecorder) WaitForSubstring(t *testing.T, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.After(timeout)
	for {
		body := r.BodyString()
		if strings.Contains(body, substr) {
			return body
		}
		select {
		case <-r.flushed:
		case <-deadline:
			t.Fatalf("timed out waiting for %q in SSE stream; got:\n%s", substr, r.BodyString())
		}
	}
}

type stubSessionChecker struct {
	mu  sync.Mutex
	err error
}

func (s *stubSessionChecker) VerifySessionActive(_ context.Context, _ string) (service.Actor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return service.Actor{}, s.err
	}
	return service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}, nil
}

func TestEventsEndpoint_RequiresAuth(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := service.NewValkeyEventBus(nil, logger)
	defer bus.Close()

	router := NewRouter(RouterConfig{
		Logger:       logger,
		StaticDir:    "../../static",
		CSRFAuthKey:  []byte("test-only-32-byte-csrf-auth-key!"),
		CookieSecure: false,
		AuthVerifier: stubFailingAuthVerifier{},
		Health:       NewHealthHandler(nil, nil, logger),
		Events:       NewEventsHandler(bus, nil, nil, nil, logger),
	})

	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 redirect to /login for unauthenticated /events, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

type stubFailingAuthVerifier struct{}

func (stubFailingAuthVerifier) AuthenticateSession(context.Context, string) (service.Actor, error) {
	return service.Actor{}, service.ErrUnauthorized
}

func TestEventsEndpoint_StreamsRoleScopedRowsAndAlertBadges(t *testing.T) {
	q := newStubEventsQuerier(3)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	bus := service.NewValkeyEventBus(nil, logger)
	defer bus.Close()

	prodSvc := service.NewProductService(q, validate, logger)
	prodSvc.SetEventPublisher(bus)
	stockSvc := service.NewStockService(q, q, validate, logger)
	stockSvc.SetEventPublisher(bus)

	eventsHandler := NewEventsHandler(bus, prodSvc, stockSvc, nil, logger)

	// Start STAFF SSE stream and VIEWER SSE stream concurrently
	staffCtx, cancelStaff := context.WithCancel(context.Background())
	defer cancelStaff()
	staffReq := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(
		service.ContextWithActor(staffCtx, service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}),
	)
	staffRec := newSSERecorder()

	viewerCtx, cancelViewer := context.WithCancel(context.Background())
	defer cancelViewer()
	viewerReq := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(
		service.ContextWithActor(viewerCtx, service.Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}),
	)
	viewerRec := newSSERecorder()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		eventsHandler.Stream(staffRec, staffReq)
	}()
	go func() {
		defer wg.Done()
		eventsHandler.Stream(viewerRec, viewerReq)
	}()

	// Both clients immediately receive the initial alert badge (3)
	staffRec.WaitForSubstring(t, "event: alert-badge", 2*time.Second)
	viewerRec.WaitForSubstring(t, "event: alert-badge", 2*time.Second)
	if !strings.Contains(staffRec.BodyString(), ">3<") && !strings.Contains(staffRec.BodyString(), "3") {
		t.Fatalf("expected initial alert count 3 in staff SSE stream, got:\n%s", staffRec.BodyString())
	}

	// Adjust stock on product #1 (+10 -> 15 total)
	_, err := stockSvc.AdjustStock(context.Background(), service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}, service.AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 10,
		Reason:        "Live SSE sync test",
	})
	if err != nil {
		t.Fatalf("AdjustStock failed: %v", err)
	}

	// Staff receives updated product-row-1 WITH Adjust Stock button + ledger-updated
	staffBody := staffRec.WaitForSubstring(t, "event: ledger-updated", 2*time.Second)
	if !strings.Contains(staffBody, "event: product-row-1") || !strings.Contains(staffBody, "Adjust Stock") || !strings.Contains(staffBody, ">15<") {
		t.Fatalf("expected staff SSE row with qty 15 and Adjust Stock button, got:\n%s", staffBody)
	}

	// Viewer receives updated product-row-1 WITHOUT Adjust Stock or Edit buttons
	viewerBody := viewerRec.WaitForSubstring(t, "event: ledger-updated", 2*time.Second)
	if !strings.Contains(viewerBody, "event: product-row-1") || !strings.Contains(viewerBody, ">15<") {
		t.Fatalf("expected viewer SSE row with qty 15, got:\n%s", viewerBody)
	}
	if strings.Contains(viewerBody, "Adjust Stock") {
		t.Fatalf("viewer SSE row must not expose Adjust Stock action")
	}

	// Alert update broadcasts new open count (7)
	q.setOpenAlerts(7)
	if err := bus.PublishAlertUpdate(context.Background(), service.AlertUpdateEvent{OpenCount: 7, SKU: "BOLT-M8"}); err != nil {
		t.Fatalf("PublishAlertUpdate failed: %v", err)
	}
	staffRec.WaitForSubstring(t, ">7<", 2*time.Second)

	cancelStaff()
	cancelViewer()
	wg.Wait()
}

func TestEventsEndpoint_DisconnectsOnRevokedSession(t *testing.T) {
	q := newStubEventsQuerier(0)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	bus := service.NewValkeyEventBus(nil, logger)
	defer bus.Close()

	stockSvc := service.NewStockService(q, q, validate, logger)
	checker := &stubSessionChecker{err: service.ErrUnauthorized}
	eventsHandler := NewEventsHandler(bus, nil, stockSvc, checker, logger)
	eventsHandler.heartbeatInterval = 15 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(
		service.ContextWithActor(ctx, service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}),
	)
	req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "revoked-token"})
	rec := newSSERecorder()

	done := make(chan struct{})
	go func() {
		eventsHandler.Stream(rec, req)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("expected SSE stream to disconnect on heartbeat after session revocation")
	}
}
