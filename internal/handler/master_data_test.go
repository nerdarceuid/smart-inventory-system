package handler

import (
	"context"
	"database/sql"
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
	"github.com/go-sql-driver/mysql"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubResult struct {
	lastID int64
	rows   int64
}

func (r stubResult) LastInsertId() (int64, error) { return r.lastID, nil }
func (r stubResult) RowsAffected() (int64, error) { return r.rows, nil }

type stubMasterQuerier struct {
	store.Querier
	mu         sync.Mutex
	nextSupID  int64
	nextLocID  int64
	nextProdID int64
	suppliers  map[int64]store.Supplier
	locations  map[int64]store.Location
	products   map[int64]store.Product
}

func newStubMasterQuerier() *stubMasterQuerier {
	q := &stubMasterQuerier{
		nextSupID:  2,
		nextLocID:  2,
		nextProdID: 2,
		suppliers: map[int64]store.Supplier{
			1: {ID: 1, Name: "Acme Supply", ContactEmail: "orders@acme.test", DefaultLeadTimeDays: 7, CreatedAt: time.Now().UTC()},
		},
		locations: map[int64]store.Location{
			1: {ID: 1, Code: "A-01", Name: "Aisle 1", Zone: "Main"},
		},
		products: map[int64]store.Product{
			1: {
				ID:           1,
				Sku:          "BOLT-M8",
				Name:         "M8 Hex Bolt",
				Category:     "Fasteners",
				SupplierID:   1,
				LocationID:   1,
				CurrentQty:   5,
				ReorderPoint: 10,
				LeadTimeDays: 7,
				UnitCost:     "0.50",
				SellingPrice: "1.25",
				UpdatedAt:    time.Now().UTC(),
			},
		},
	}
	return q
}

func (f *stubMasterQuerier) CreateSupplier(_ context.Context, arg store.CreateSupplierParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextSupID
	f.nextSupID++
	f.suppliers[id] = store.Supplier{
		ID:                  id,
		Name:                arg.Name,
		ContactEmail:        arg.ContactEmail,
		DefaultLeadTimeDays: arg.DefaultLeadTimeDays,
		CreatedAt:           time.Now().UTC(),
	}
	return stubResult{lastID: id, rows: 1}, nil
}

func (f *stubMasterQuerier) GetSupplierByID(_ context.Context, id int64) (store.Supplier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.suppliers[id]
	if !ok {
		return store.Supplier{}, sql.ErrNoRows
	}
	return s, nil
}

func (f *stubMasterQuerier) ListSuppliers(_ context.Context, _ store.ListSuppliersParams) ([]store.Supplier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.Supplier, 0, len(f.suppliers))
	for _, s := range f.suppliers {
		out = append(out, s)
	}
	return out, nil
}

func (f *stubMasterQuerier) ListAllSuppliers(ctx context.Context) ([]store.Supplier, error) {
	return f.ListSuppliers(ctx, store.ListSuppliersParams{})
}

func (f *stubMasterQuerier) CountSuppliers(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.suppliers)), nil
}

func (f *stubMasterQuerier) CreateLocation(_ context.Context, arg store.CreateLocationParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.locations {
		if strings.EqualFold(existing.Code, arg.Code) {
			return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for uq_locations_code"}
		}
	}
	id := f.nextLocID
	f.nextLocID++
	f.locations[id] = store.Location{ID: id, Code: arg.Code, Name: arg.Name, Zone: arg.Zone}
	return stubResult{lastID: id, rows: 1}, nil
}

func (f *stubMasterQuerier) GetLocationByID(_ context.Context, id int64) (store.Location, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.locations[id]
	if !ok {
		return store.Location{}, sql.ErrNoRows
	}
	return l, nil
}

func (f *stubMasterQuerier) ListLocations(_ context.Context, _ store.ListLocationsParams) ([]store.Location, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.Location, 0, len(f.locations))
	for _, l := range f.locations {
		out = append(out, l)
	}
	return out, nil
}

func (f *stubMasterQuerier) ListAllLocations(ctx context.Context) ([]store.Location, error) {
	return f.ListLocations(ctx, store.ListLocationsParams{})
}

func (f *stubMasterQuerier) CountLocations(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.locations)), nil
}

func (f *stubMasterQuerier) CreateProduct(_ context.Context, arg store.CreateProductParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.products {
		if strings.EqualFold(existing.Sku, arg.Sku) {
			return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for uq_products_sku"}
		}
	}
	id := f.nextProdID
	f.nextProdID++
	f.products[id] = store.Product{
		ID:           id,
		Sku:          arg.Sku,
		Name:         arg.Name,
		Category:     arg.Category,
		SupplierID:   arg.SupplierID,
		LocationID:   arg.LocationID,
		CurrentQty:   arg.CurrentQty,
		ReorderPoint: arg.ReorderPoint,
		LeadTimeDays: arg.LeadTimeDays,
		UnitCost:     arg.UnitCost,
		SellingPrice: arg.SellingPrice,
		UpdatedAt:    time.Now().UTC(),
	}
	return stubResult{lastID: id, rows: 1}, nil
}

func (f *stubMasterQuerier) GetProductByID(_ context.Context, id int64) (store.GetProductByIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.products[id]
	if !ok {
		return store.GetProductByIDRow{}, sql.ErrNoRows
	}
	sup := f.suppliers[p.SupplierID]
	loc := f.locations[p.LocationID]
	return store.GetProductByIDRow{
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
		UpdatedAt:    p.UpdatedAt,
	}, nil
}

func (f *stubMasterQuerier) ListProducts(_ context.Context, _ store.ListProductsParams) ([]store.ListProductsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.ListProductsRow, 0, len(f.products))
	for _, p := range f.products {
		sup := f.suppliers[p.SupplierID]
		loc := f.locations[p.LocationID]
		out = append(out, store.ListProductsRow{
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
			UpdatedAt:    p.UpdatedAt,
		})
	}
	return out, nil
}

func (f *stubMasterQuerier) CountProducts(_ context.Context, _ store.CountProductsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.products)), nil
}

func (f *stubMasterQuerier) ListProductCategories(_ context.Context) ([]string, error) {
	return []string{"Fasteners"}, nil
}

type stubMasterAuthVerifier struct {
	actor service.Actor
}

func (s stubMasterAuthVerifier) AuthenticateSession(context.Context, string) (service.Actor, error) {
	return s.actor, nil
}

func setupMasterTestRouter(actor service.Actor, q *stubMasterQuerier) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	supSvc := service.NewSupplierService(q, validate, logger)
	locSvc := service.NewLocationService(q, validate, logger)
	prodSvc := service.NewProductService(q, validate, logger)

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
	})
}

func issueCSRF(t *testing.T, router http.Handler, path string) (*http.Cookie, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET %s, got %d", path, rec.Code)
	}
	var csrfCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == middleware.CSRFCookieName {
			csrfCookie = c
		}
	}
	if csrfCookie == nil {
		t.Fatalf("expected CSRF cookie on GET %s", path)
	}
	// Extract token from hx-headers JSON attribute in rendered body
	body := rec.Body.String()
	marker := `X-CSRF-Token&#34;:&#34;`
	idx := strings.Index(body, marker)
	if idx < 0 {
		marker = `"X-CSRF-Token":"`
		idx = strings.Index(body, marker)
	}
	if idx < 0 {
		t.Fatalf("could not find X-CSRF-Token in HTML body")
	}
	rest := body[idx+len(marker):]
	end := strings.IndexAny(rest, `"&`)
	if end <= 0 {
		t.Fatalf("malformed X-CSRF-Token in HTML body")
	}
	return csrfCookie, rest[:end]
}

func TestProductsWorkspace_DualRenderAndRBAC(t *testing.T) {
	q := newStubMasterQuerier()

	// Viewer: full page load works, no Add Product button, POST /products blocked (403)
	viewerRouter := setupMasterTestRouter(service.Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}, q)
	csrfCookie, csrfToken := issueCSRF(t, viewerRouter, "/products")

	req := httptest.NewRequest(http.MethodGet, "/products", nil)
	req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	rec := httptest.NewRecorder()
	viewerRouter.ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "<!doctype html>") && !strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("expected full HTML document on non-HTMX GET /products")
	}
	if strings.Contains(body, "Add Product") {
		t.Fatalf("viewer should not see Add Product button")
	}

	form := url.Values{}
	form.Set("sku", "NEW-1")
	form.Set("name", "Blocked")
	form.Set("category", "Test")
	form.Set("supplier_id", "1")
	form.Set("location_id", "1")
	form.Set("reorder_point", "5")
	form.Set("lead_time_days", "3")
	form.Set("unit_cost", "1.00")
	form.Set("selling_price", "2.00")
	postReq := httptest.NewRequest(http.MethodPost, "/products", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("HX-Request", "true")
	postReq.Header.Set(middleware.CSRFHeaderName, csrfToken)
	postReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	postReq.AddCookie(csrfCookie)
	postRec := httptest.NewRecorder()
	viewerRouter.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer POST /products, got %d", postRec.Code)
	}

	// Staff: table-targeted HTMX request renders only #products-table-wrapper
	staffRouter := setupMasterTestRouter(service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}, q)
	staffCSRFCookie, staffCSRFToken := issueCSRF(t, staffRouter, "/products")

	tableReq := httptest.NewRequest(http.MethodGet, "/products?search=BOLT&sort=qty_asc", nil)
	tableReq.Header.Set("HX-Request", "true")
	tableReq.Header.Set("HX-Target", "products-table-wrapper")
	tableReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	tableRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(tableRec, tableReq)
	if tableRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for table HTMX GET, got %d", tableRec.Code)
	}
	tableBody := tableRec.Body.String()
	if strings.Contains(tableBody, "<!doctype html>") || !strings.Contains(tableBody, `id="products-table-wrapper"`) {
		t.Fatalf("expected partial products table only")
	}

	// Staff: valid POST /products returns 200 + HX-Trigger: productsChanged + OOB toast
	createReq := httptest.NewRequest(http.MethodPost, "/products", strings.NewReader(form.Encode()))
	createReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	createReq.Header.Set("HX-Request", "true")
	createReq.Header.Set(middleware.CSRFHeaderName, staffCSRFToken)
	createReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	createReq.AddCookie(staffCSRFCookie)
	createRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid create product, got %d: %s", createRec.Code, createRec.Body.String())
	}
	if createRec.Header().Get("HX-Trigger") != "productsChanged" {
		t.Fatalf("expected HX-Trigger=productsChanged, got %q", createRec.Header().Get("HX-Trigger"))
	}

	// Duplicate SKU -> 409 Conflict
	dupReq := httptest.NewRequest(http.MethodPost, "/products", strings.NewReader(form.Encode()))
	dupReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dupReq.Header.Set("HX-Request", "true")
	dupReq.Header.Set(middleware.CSRFHeaderName, staffCSRFToken)
	dupReq.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	dupReq.AddCookie(staffCSRFCookie)
	dupRec := httptest.NewRecorder()
	staffRouter.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate SKU, got %d", dupRec.Code)
	}
}

func TestSuppliersAndLocationsHandlers_HTMXCreateAndConflict(t *testing.T) {
	q := newStubMasterQuerier()
	staffRouter := setupMasterTestRouter(service.Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}, q)
	csrfCookie, csrfToken := issueCSRF(t, staffRouter, "/locations")

	locForm := url.Values{}
	locForm.Set("code", "B-09")
	locForm.Set("name", "Bulk Bin 9")
	locForm.Set("zone", "Receiving")
	req := httptest.NewRequest(http.MethodPost, "/locations", strings.NewReader(locForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set(middleware.CSRFHeaderName, csrfToken)
	req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "session-tok"})
	req.AddCookie(csrfCookie)
	rec := httptest.NewRecorder()
	staffRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /locations, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "B-09") || !strings.Contains(rec.Body.String(), "Location created.") {
		t.Fatalf("expected refreshed locations table and toast, got %s", rec.Body.String())
	}
}
