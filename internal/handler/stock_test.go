package handler

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubStockQuerier struct {
	*stubMasterQuerier
	txMu       sync.Mutex
	moveMu     sync.Mutex
	nextMoveID int64
	movements  map[int64]store.StockMovement
}

func newStubStockQuerier() *stubStockQuerier {
	return &stubStockQuerier{
		stubMasterQuerier: newStubMasterQuerier(),
		nextMoveID:        1,
		movements:         make(map[int64]store.StockMovement),
	}
}

func (s *stubStockQuerier) WithTx(_ context.Context, fn service.TxFunc) error {
	s.txMu.Lock()
	defer s.txMu.Unlock()
	return fn(s)
}

func (s *stubStockQuerier) ListAllProductsSummary(_ context.Context) ([]store.ListAllProductsSummaryRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ListAllProductsSummaryRow, 0, len(s.products))
	for _, p := range s.products {
		out = append(out, store.ListAllProductsSummaryRow{ID: p.ID, Sku: p.Sku, Name: p.Name})
	}
	return out, nil
}

func (s *stubStockQuerier) GetProductForUpdate(_ context.Context, id int64) (store.GetProductForUpdateRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.products[id]
	if !ok {
		return store.GetProductForUpdateRow{}, sql.ErrNoRows
	}
	return store.GetProductForUpdateRow{
		ID:           p.ID,
		Sku:          p.Sku,
		Name:         p.Name,
		CurrentQty:   p.CurrentQty,
		ReorderPoint: p.ReorderPoint,
		LeadTimeDays: p.LeadTimeDays,
	}, nil
}

func (s *stubStockQuerier) UpdateProductQty(_ context.Context, arg store.UpdateProductQtyParams) (sql.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.products[arg.ID]
	if !ok {
		return stubResult{}, sql.ErrNoRows
	}
	p.CurrentQty = arg.CurrentQty
	s.products[arg.ID] = p
	return stubResult{rows: 1}, nil
}

func (s *stubStockQuerier) InsertStockMovement(_ context.Context, arg store.InsertStockMovementParams) (sql.Result, error) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	id := s.nextMoveID
	s.nextMoveID++
	s.movements[id] = store.StockMovement{
		ID:               id,
		ProductID:        arg.ProductID,
		CreatedBy:        arg.CreatedBy,
		MovementType:     arg.MovementType,
		QuantityDelta:    arg.QuantityDelta,
		BalanceAfter:     arg.BalanceAfter,
		Reason:           arg.Reason,
		IsVoided:         false,
		VoidedMovementID: arg.VoidedMovementID,
		CreatedAt:        time.Now().UTC(),
	}
	return stubResult{lastID: id, rows: 1}, nil
}

func (s *stubStockQuerier) GetStockMovementByID(_ context.Context, id int64) (store.GetStockMovementByIDRow, error) {
	s.moveMu.Lock()
	m, ok := s.movements[id]
	s.moveMu.Unlock()
	if !ok {
		return store.GetStockMovementByIDRow{}, sql.ErrNoRows
	}
	s.mu.Lock()
	p := s.products[m.ProductID]
	s.mu.Unlock()
	return store.GetStockMovementByIDRow{
		ID:               m.ID,
		ProductID:        m.ProductID,
		ProductSku:       p.Sku,
		ProductName:      p.Name,
		CreatedBy:        m.CreatedBy,
		CreatedByEmail:   fmt.Sprintf("user%d@local", m.CreatedBy),
		MovementType:     m.MovementType,
		QuantityDelta:    m.QuantityDelta,
		BalanceAfter:     m.BalanceAfter,
		Reason:           m.Reason,
		IsVoided:         m.IsVoided,
		VoidedMovementID: m.VoidedMovementID,
		CreatedAt:        m.CreatedAt,
	}, nil
}

func (s *stubStockQuerier) GetStockMovementForUpdate(_ context.Context, id int64) (store.StockMovement, error) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	m, ok := s.movements[id]
	if !ok {
		return store.StockMovement{}, sql.ErrNoRows
	}
	return m, nil
}

func (s *stubStockQuerier) MarkStockMovementVoided(_ context.Context, id int64) (sql.Result, error) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	m, ok := s.movements[id]
	if !ok || m.IsVoided || m.MovementType == store.StockMovementsMovementTypeVOID {
		return stubResult{rows: 0}, nil
	}
	m.IsVoided = true
	s.movements[id] = m
	return stubResult{rows: 1}, nil
}

func (s *stubStockQuerier) ListStockMovements(_ context.Context, _ store.ListStockMovementsParams) ([]store.ListStockMovementsRow, error) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ListStockMovementsRow, 0, len(s.movements))
	for _, m := range s.movements {
		p := s.products[m.ProductID]
		out = append(out, store.ListStockMovementsRow{
			ID:               m.ID,
			ProductID:        m.ProductID,
			ProductSku:       p.Sku,
			ProductName:      p.Name,
			CreatedBy:        m.CreatedBy,
			CreatedByEmail:   fmt.Sprintf("user%d@local", m.CreatedBy),
			MovementType:     m.MovementType,
			QuantityDelta:    m.QuantityDelta,
			BalanceAfter:     m.BalanceAfter,
			Reason:           m.Reason,
			IsVoided:         m.IsVoided,
			VoidedMovementID: m.VoidedMovementID,
			CreatedAt:        m.CreatedAt,
		})
	}
	return out, nil
}

func (s *stubStockQuerier) CountStockMovements(_ context.Context, _ store.CountStockMovementsParams) (int64, error) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	return int64(len(s.movements)), nil
}

func setupStockTestRouter(actor service.Actor, q *stubStockQuerier) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	supSvc := service.NewSupplierService(q, validate, logger)
	locSvc := service.NewLocationService(q, validate, logger)
	prodSvc := service.NewProductService(q, validate, logger)
	stockSvc := service.NewStockService(q, q, validate, logger)

	return NewRouter(RouterConfig{
		Logger:       logger,
		StaticDir:    "../../static",
		CSRFAuthKey:  []byte("test-only-32-byte-csrf-auth-key!"),
		CookieSecure: false,
		AuthVerifier: stubMasterAuthVerifier{actor: actor},
		Health:       NewHealthHandler(nil, nil, logger),
		Products:     NewProductHandler(prodSvc, supSvc, locSvc, logger),
		Suppliers:    NewSupplierHandler(supSvc, logger),
		Locations:    NewLocationHandler(locSvc, logger),
		Stock:        NewStockHandler(stockSvc, prodSvc, logger),
	})
}

func TestStockLedgerAndMutations_HTTPFlowAndRBAC(t *testing.T) {
	q := newStubStockQuerier()

	// 1. Viewer can view /ledger (no-store header set, no Void button) but cannot adjust stock (403)
	viewerRouter := setupStockTestRouter(service.Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}, q)
	vCookie, vCSRF := issueCSRF(t, viewerRouter, "/ledger")

	getReq := httptest.NewRequest(http.MethodGet, "/ledger", nil)
	getReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	getRec := httptest.NewRecorder()
	viewerRouter.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /ledger for viewer, got %d", getRec.Code)
	}
	if getRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on authenticated route, got %q", getRec.Header().Get("Cache-Control"))
	}
	if strings.Contains(getRec.Body.String(), "Confirm Void") {
		t.Fatalf("viewer should not render Admin void modal")
	}

	adjForm := url.Values{}
	adjForm.Set("movement_type", "OUT")
	adjForm.Set("quantity", "100")
	adjForm.Set("reason", "Oversell attempt")

	vPost := httptest.NewRequest(http.MethodPost, "/products/1/stock", strings.NewReader(adjForm.Encode()))
	vPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	vPost.Header.Set("HX-Request", "true")
	vPost.Header.Set(middleware.CSRFHeaderName, vCSRF)
	vPost.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	vPost.AddCookie(vCookie)
	vPostRec := httptest.NewRecorder()
	viewerRouter.ServeHTTP(vPostRec, vPost)
	if vPostRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer POST /products/1/stock, got %d", vPostRec.Code)
	}

	// 2. Staff: insufficient stock OUT returns 422 + HX-Reswap: none + OOB error toast
	staffRouter := setupStockTestRouter(service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}, q)
	sCookie, sCSRF := issueCSRF(t, staffRouter, "/products")

	insuffReq := httptest.NewRequest(http.MethodPost, "/products/1/stock", strings.NewReader(adjForm.Encode()))
	insuffReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	insuffReq.Header.Set("HX-Request", "true")
	insuffReq.Header.Set(middleware.CSRFHeaderName, sCSRF)
	insuffReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	insuffReq.AddCookie(sCookie)
	insuffRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(insuffRec, insuffReq)
	if insuffRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on insufficient stock, got %d", insuffRec.Code)
	}
	if insuffRec.Header().Get("HX-Reswap") != "none" || !strings.Contains(insuffRec.Body.String(), "Insufficient stock") {
		t.Fatalf("expected OOB insufficient stock toast, got header=%q body=%s", insuffRec.Header().Get("HX-Reswap"), insuffRec.Body.String())
	}

	// 3. Staff: valid IN (+15) returns 200 + HX-Trigger: productsChanged
	inForm := url.Values{}
	inForm.Set("movement_type", "IN")
	inForm.Set("quantity", "15")
	inForm.Set("reason", "PO-400 received")

	inReq := httptest.NewRequest(http.MethodPost, "/products/1/stock", strings.NewReader(inForm.Encode()))
	inReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	inReq.Header.Set("HX-Request", "true")
	inReq.Header.Set(middleware.CSRFHeaderName, sCSRF)
	inReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	inReq.AddCookie(sCookie)
	inRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(inRec, inReq)
	if inRec.Code != http.StatusOK || inRec.Header().Get("HX-Trigger") != "productsChanged" {
		t.Fatalf("expected 200 + HX-Trigger=productsChanged, got %d %q", inRec.Code, inRec.Header().Get("HX-Trigger"))
	}

	// 4. Staff cannot void movement #1 -> 403 Forbidden
	voidForm := url.Values{}
	voidForm.Set("reason", "Wrong PO")
	sVoidReq := httptest.NewRequest(http.MethodPost, "/ledger/1/void", strings.NewReader(voidForm.Encode()))
	sVoidReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sVoidReq.Header.Set("HX-Request", "true")
	sVoidReq.Header.Set(middleware.CSRFHeaderName, sCSRF)
	sVoidReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	sVoidReq.AddCookie(sCookie)
	sVoidRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(sVoidRec, sVoidReq)
	if sVoidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for staff voiding movement, got %d", sVoidRec.Code)
	}

	// 5. Admin voids movement #1 -> 200 + HX-Trigger: ledgerChanged, then table highlights voided row in red
	adminRouter := setupStockTestRouter(service.Actor{UserID: 1, Email: "admin@local", Role: store.UsersRoleADMIN}, q)
	aCookie, aCSRF := issueCSRF(t, adminRouter, "/ledger")

	aVoidReq := httptest.NewRequest(http.MethodPost, "/ledger/1/void", strings.NewReader(voidForm.Encode()))
	aVoidReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	aVoidReq.Header.Set("HX-Request", "true")
	aVoidReq.Header.Set(middleware.CSRFHeaderName, aCSRF)
	aVoidReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	aVoidReq.AddCookie(aCookie)
	aVoidRec := httptest.NewRecorder()
	adminRouter.ServeHTTP(aVoidRec, aVoidReq)
	if aVoidRec.Code != http.StatusOK || aVoidRec.Header().Get("HX-Trigger") != "ledgerChanged" {
		t.Fatalf("expected 200 + HX-Trigger=ledgerChanged, got %d %q", aVoidRec.Code, aVoidRec.Header().Get("HX-Trigger"))
	}

	// Table-targeted HTMX reload shows red voided row + linked Reverses #1
	tblReq := httptest.NewRequest(http.MethodGet, "/ledger", nil)
	tblReq.Header.Set("HX-Request", "true")
	tblReq.Header.Set("HX-Target", "ledger-table-wrapper")
	tblReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	tblRec := httptest.NewRecorder()
	adminRouter.ServeHTTP(tblRec, tblReq)
	tblBody := tblRec.Body.String()
	if !strings.Contains(tblBody, "bg-rose-50/80") || !strings.Contains(tblBody, "Reverses #1") {
		t.Fatalf("expected red voided row and Reverses #1 in ledger partial, got:\n%s", tblBody)
	}

	// Second void on #1 -> 409 Conflict
	dupVoidReq := httptest.NewRequest(http.MethodPost, "/ledger/1/void", strings.NewReader(voidForm.Encode()))
	dupVoidReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dupVoidReq.Header.Set("HX-Request", "true")
	dupVoidReq.Header.Set(middleware.CSRFHeaderName, aCSRF)
	dupVoidReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	dupVoidReq.AddCookie(aCookie)
	dupVoidRec := httptest.NewRecorder()
	adminRouter.ServeHTTP(dupVoidRec, dupVoidReq)
	if dupVoidRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate void, got %d", dupVoidRec.Code)
	}
}
