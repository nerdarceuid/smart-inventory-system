package handler

import (
	"context"
	"database/sql"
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

type stubPhase8Querier struct {
	*stubStockQuerier
	alertMu sync.Mutex
	alerts  map[int64]store.Alert
}

func newStubPhase8Querier() *stubPhase8Querier {
	return &stubPhase8Querier{
		stubStockQuerier: newStubStockQuerier(),
		alerts:           make(map[int64]store.Alert),
	}
}

func (s *stubPhase8Querier) GetProductBySKU(_ context.Context, sku string) (store.GetProductBySKURow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.products {
		if p.Sku == sku {
			sup := s.suppliers[p.SupplierID]
			loc := s.locations[p.LocationID]
			return store.GetProductBySKURow{
				ID:           p.ID,
				Sku:          p.Sku,
				Name:         p.Name,
				Category:     p.Category,
				SupplierID:   p.SupplierID,
				SupplierName: sup.Name,
				LocationID:   p.LocationID,
				LocationCode: loc.Code,
				LocationName: loc.Name,
				CurrentQty:   p.CurrentQty,
				ReorderPoint: p.ReorderPoint,
				LeadTimeDays: p.LeadTimeDays,
				UnitCost:     p.UnitCost,
				SellingPrice: p.SellingPrice,
			}, nil
		}
	}
	return store.GetProductBySKURow{}, sql.ErrNoRows
}

func (s *stubPhase8Querier) ListAlerts(_ context.Context, arg store.ListAlertsParams) ([]store.ListAlertsRow, error) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	rows := make([]store.ListAlertsRow, 0)
	for _, a := range s.alerts {
		if arg.Status.Valid && a.Status != arg.Status.AlertsStatus {
			continue
		}
		s.mu.Lock()
		p := s.products[a.ProductID]
		s.mu.Unlock()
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
	return rows, nil
}

func (s *stubPhase8Querier) CountAlerts(_ context.Context, arg store.CountAlertsParams) (int64, error) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	var c int64
	for _, a := range s.alerts {
		if !arg.Status.Valid || a.Status == arg.Status.AlertsStatus {
			c++
		}
	}
	return c, nil
}

func (s *stubPhase8Querier) CountOpenAlerts(_ context.Context) (int64, error) {
	return s.CountAlerts(context.Background(), store.CountAlertsParams{
		Status: store.NullAlertsStatus{AlertsStatus: store.AlertsStatusOPEN, Valid: true},
	})
}

func (s *stubPhase8Querier) GetAlertCountsByStatus(_ context.Context) (store.GetAlertCountsByStatusRow, error) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	var row store.GetAlertCountsByStatusRow
	for _, a := range s.alerts {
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

func (s *stubPhase8Querier) GetAlertByID(_ context.Context, id int64) (store.GetAlertByIDRow, error) {
	s.alertMu.Lock()
	a, ok := s.alerts[id]
	s.alertMu.Unlock()
	if !ok {
		return store.GetAlertByIDRow{}, sql.ErrNoRows
	}
	s.mu.Lock()
	p := s.products[a.ProductID]
	s.mu.Unlock()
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

func (s *stubPhase8Querier) AcknowledgeAlert(_ context.Context, id int64) (sql.Result, error) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	a, ok := s.alerts[id]
	if !ok || a.Status != store.AlertsStatusOPEN {
		return stubResult{rows: 0}, nil
	}
	a.Status = store.AlertsStatusACKNOWLEDGED
	s.alerts[id] = a
	return stubResult{rows: 1}, nil
}

func (s *stubPhase8Querier) ResolveAlert(_ context.Context, id int64) (sql.Result, error) {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	a, ok := s.alerts[id]
	if !ok || a.Status == store.AlertsStatusRESOLVED {
		return stubResult{rows: 0}, nil
	}
	a.Status = store.AlertsStatusRESOLVED
	a.ResolvedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	s.alerts[id] = a
	return stubResult{rows: 1}, nil
}

func (s *stubPhase8Querier) GetInventoryValuation(_ context.Context) (store.GetInventoryValuationRow, error) {
	return store.GetInventoryValuationRow{TotalSkus: 1, TotalUnits: 12, TotalCostValue: "120.00"}, nil
}

func (s *stubPhase8Querier) SumOutMovementsSince(_ context.Context, _ time.Time) ([]store.SumOutMovementsSinceRow, error) {
	return nil, nil
}

func (s *stubPhase8Querier) ListProductsForForecast(_ context.Context) ([]store.ListProductsForForecastRow, error) {
	return nil, nil
}

func TestSecurityHeadersStrictCSPAndAlertsScannerRoutes(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	q := newStubPhase8Querier()

	staff := service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}
	supSvc := service.NewSupplierService(q, validate, logger)
	locSvc := service.NewLocationService(q, validate, logger)
	prodSvc := service.NewProductService(q, validate, logger)
	stockSvc := service.NewStockService(q, q, validate, logger)
	alertSvc := service.NewAlertService(q, logger)
	dashSvc := service.NewDashboardService(q, 30)
	authSvc := service.NewAuthService(q, nil, validate, logger)

	sup, _ := supSvc.CreateSupplier(context.Background(), staff, service.CreateSupplierInput{
		Name: "Bolt Vendor", ContactEmail: "v@example.com", DefaultLeadTimeDays: 5,
	})
	loc, _ := locSvc.CreateLocation(context.Background(), staff, service.CreateLocationInput{
		Code: "BIN-A1", Name: "Aisle 1", Zone: "North",
	})
	prod, _ := prodSvc.CreateProduct(context.Background(), staff, service.CreateProductInput{
		SKU: "SCAN-900", Name: "Scanner Widget", Category: "Parts",
		SupplierID: sup.ID, LocationID: loc.ID, ReorderPoint: 5, LeadTimeDays: 7,
		UnitCost: "10.00", SellingPrice: "15.00",
	})
	q.alerts[50] = store.Alert{
		ID: 50, ProductID: prod.ID, AlertType: store.AlertsAlertTypeLOWSTOCK,
		Status: store.AlertsStatusOPEN, Message: "SKU SCAN-900 low stock", CreatedAt: time.Now().UTC(),
	}

	health := NewHealthHandler(phase8OKPinger{}, phase8OKPinger{}, logger)
	verifier := &dynamicTestAuth{actor: staff}

	router := NewRouter(RouterConfig{
		Logger:       logger,
		StaticDir:    t.TempDir(),
		CSRFAuthKey:  []byte("0123456789abcdef0123456789abcdef"),
		CookieSecure: false,
		AuthVerifier: verifier,
		Health:       health,
		Home:         NewHomeHandler("development", health, dashSvc, logger),
		Auth:         NewAuthHandler(authSvc, nil, time.Hour, false, false, logger),
		Users:        NewUserHandler(nil, logger),
		Products:     NewProductHandler(prodSvc, supSvc, locSvc, logger),
		Suppliers:    NewSupplierHandler(supSvc, logger),
		Locations:    NewLocationHandler(locSvc, logger),
		Stock:        NewStockHandler(stockSvc, prodSvc, logger),
		Alerts:       NewAlertHandler(alertSvc, logger),
		Events:       NewEventsHandler(service.NewValkeyEventBus(nil, logger), prodSvc, stockSvc, nil, logger),
	})

	// 1. Verify strict CSP (no unsafe-inline / unsafe-eval) and no-store on /login.
	loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /login, got %d", loginRec.Code)
	}
	csp := loginRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("expected strict CSP without unsafe-* directives, got %q", csp)
	}
	if loginRec.Header().Get("X-Frame-Options") != "DENY" || loginRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing clickjacking or nosniff headers: %+v", loginRec.Header())
	}
	if loginRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on /login, got %q", loginRec.Header().Get("Cache-Control"))
	}
	var csrfCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == middleware.CSRFCookieName {
			csrfCookie = c
		}
	}
	if csrfCookie == nil {
		t.Fatal("expected CSRF cookie on GET /login")
	}

	// 2. Dashboard KPIs render on GET /.
	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	homeRec := httptest.NewRecorder()
	router.ServeHTTP(homeRec, homeReq)
	if homeRec.Code != http.StatusOK || !strings.Contains(homeRec.Body.String(), "$120.00") {
		t.Fatalf("expected KPI valuation $120.00 on dashboard, status=%d", homeRec.Code)
	}

	// 3. Barcode scanner lookup hits exact SKU & bin location, and handles unknown SKUs gracefully.
	scanReq := httptest.NewRequest(http.MethodGet, "/scanner/lookup?sku=SCAN-900", nil)
	scanReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	scanRec := httptest.NewRecorder()
	router.ServeHTTP(scanRec, scanReq)
	if scanRec.Code != http.StatusOK || !strings.Contains(scanRec.Body.String(), "BIN-A1") || !strings.Contains(scanRec.Body.String(), "Scanner Widget") {
		t.Fatalf("expected scanned SKU card with bin BIN-A1, got %d: %s", scanRec.Code, scanRec.Body.String())
	}

	missReq := httptest.NewRequest(http.MethodGet, "/scanner/lookup?sku=UNKNOWN-99", nil)
	missReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	missRec := httptest.NewRecorder()
	router.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusOK || !strings.Contains(missRec.Body.String(), "SKU Not Found") {
		t.Fatalf("expected SKU Not Found card, got %d: %s", missRec.Code, missRec.Body.String())
	}

	// 4. Alerts page and Acknowledge / Resolve actions (with RBAC enforcement for VIEWER).
	alertsReq := httptest.NewRequest(http.MethodGet, "/alerts", nil)
	alertsReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	alertsRec := httptest.NewRecorder()
	router.ServeHTTP(alertsRec, alertsReq)
	if alertsRec.Code != http.StatusOK || !strings.Contains(alertsRec.Body.String(), "SCAN-900") {
		t.Fatalf("expected alert for SCAN-900 on /alerts, got %d", alertsRec.Code)
	}

	ackReq := httptest.NewRequest(http.MethodPost, "/alerts/50/acknowledge", nil)
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set(middleware.CSRFHeaderName, csrfCookie.Value)
	ackReq.AddCookie(csrfCookie)
	ackReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	ackRec := httptest.NewRecorder()
	router.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK || ackRec.Header().Get("HX-Trigger") != "alertsChanged" {
		t.Fatalf("expected 200 + HX-Trigger=alertsChanged on acknowledge, got %d (%s)", ackRec.Code, ackRec.Body.String())
	}

	// Viewer cannot resolve alerts (403 Forbidden at Chi route guard).
	verifier.actor = service.Actor{UserID: 9, Email: "viewer@local", Role: store.UsersRoleVIEWER}
	viewerResolve := httptest.NewRequest(http.MethodPost, "/alerts/50/resolve", nil)
	viewerResolve.Header.Set(middleware.CSRFHeaderName, csrfCookie.Value)
	viewerResolve.AddCookie(csrfCookie)
	viewerResolve.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "tok"})
	viewerRec := httptest.NewRecorder()
	router.ServeHTTP(viewerRec, viewerResolve)
	if viewerRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer resolving alert, got %d", viewerRec.Code)
	}
}

type dynamicTestAuth struct {
	actor service.Actor
}

func (d *dynamicTestAuth) AuthenticateSession(context.Context, string) (service.Actor, error) {
	return d.actor, nil
}

type phase8OKPinger struct{}

func (phase8OKPinger) PingContext(context.Context) error { return nil }
func (phase8OKPinger) PingErr(context.Context) error     { return nil }
