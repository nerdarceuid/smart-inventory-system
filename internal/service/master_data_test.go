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
	"github.com/go-sql-driver/mysql"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type masterFakeQuerier struct {
	store.Querier
	mu         sync.Mutex
	nextSupID  int64
	nextLocID  int64
	nextProdID int64
	suppliers  map[int64]store.Supplier
	locations  map[int64]store.Location
	products   map[int64]store.Product
	lastList   store.ListProductsParams
}

func newMasterFakeQuerier() *masterFakeQuerier {
	return &masterFakeQuerier{
		nextSupID:  1,
		nextLocID:  1,
		nextProdID: 1,
		suppliers:  make(map[int64]store.Supplier),
		locations:  make(map[int64]store.Location),
		products:   make(map[int64]store.Product),
	}
}

func (f *masterFakeQuerier) CreateSupplier(_ context.Context, arg store.CreateSupplierParams) (sql.Result, error) {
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
	return fakeResult{lastID: id, rows: 1}, nil
}

func (f *masterFakeQuerier) GetSupplierByID(_ context.Context, id int64) (store.Supplier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.suppliers[id]
	if !ok {
		return store.Supplier{}, sql.ErrNoRows
	}
	return s, nil
}

func (f *masterFakeQuerier) ListSuppliers(_ context.Context, _ store.ListSuppliersParams) ([]store.Supplier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.Supplier, 0, len(f.suppliers))
	for _, s := range f.suppliers {
		out = append(out, s)
	}
	return out, nil
}

func (f *masterFakeQuerier) ListAllSuppliers(ctx context.Context) ([]store.Supplier, error) {
	return f.ListSuppliers(ctx, store.ListSuppliersParams{})
}

func (f *masterFakeQuerier) CountSuppliers(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.suppliers)), nil
}

func (f *masterFakeQuerier) UpdateSupplier(_ context.Context, arg store.UpdateSupplierParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.suppliers[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	s.Name = arg.Name
	s.ContactEmail = arg.ContactEmail
	s.DefaultLeadTimeDays = arg.DefaultLeadTimeDays
	f.suppliers[arg.ID] = s
	return fakeResult{rows: 1}, nil
}

func (f *masterFakeQuerier) CreateLocation(_ context.Context, arg store.CreateLocationParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.locations {
		if strings.EqualFold(existing.Code, arg.Code) {
			return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for uq_locations_code"}
		}
	}
	id := f.nextLocID
	f.nextLocID++
	f.locations[id] = store.Location{
		ID:   id,
		Code: arg.Code,
		Name: arg.Name,
		Zone: arg.Zone,
	}
	return fakeResult{lastID: id, rows: 1}, nil
}

func (f *masterFakeQuerier) GetLocationByID(_ context.Context, id int64) (store.Location, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.locations[id]
	if !ok {
		return store.Location{}, sql.ErrNoRows
	}
	return l, nil
}

func (f *masterFakeQuerier) ListLocations(_ context.Context, _ store.ListLocationsParams) ([]store.Location, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.Location, 0, len(f.locations))
	for _, l := range f.locations {
		out = append(out, l)
	}
	return out, nil
}

func (f *masterFakeQuerier) ListAllLocations(ctx context.Context) ([]store.Location, error) {
	return f.ListLocations(ctx, store.ListLocationsParams{})
}

func (f *masterFakeQuerier) CountLocations(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.locations)), nil
}

func (f *masterFakeQuerier) UpdateLocation(_ context.Context, arg store.UpdateLocationParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.locations[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	for id, existing := range f.locations {
		if id != arg.ID && strings.EqualFold(existing.Code, arg.Code) {
			return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for uq_locations_code"}
		}
	}
	l.Code = arg.Code
	l.Name = arg.Name
	l.Zone = arg.Zone
	f.locations[arg.ID] = l
	return fakeResult{rows: 1}, nil
}

func (f *masterFakeQuerier) CreateProduct(_ context.Context, arg store.CreateProductParams) (sql.Result, error) {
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
	return fakeResult{lastID: id, rows: 1}, nil
}

func (f *masterFakeQuerier) GetProductByID(_ context.Context, id int64) (store.GetProductByIDRow, error) {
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

func (f *masterFakeQuerier) UpdateProduct(_ context.Context, arg store.UpdateProductParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.products[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	for id, existing := range f.products {
		if id != arg.ID && strings.EqualFold(existing.Sku, arg.Sku) {
			return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for uq_products_sku"}
		}
	}
	p.Sku = arg.Sku
	p.Name = arg.Name
	p.Category = arg.Category
	p.SupplierID = arg.SupplierID
	p.LocationID = arg.LocationID
	p.ReorderPoint = arg.ReorderPoint
	p.LeadTimeDays = arg.LeadTimeDays
	p.UnitCost = arg.UnitCost
	p.SellingPrice = arg.SellingPrice
	p.UpdatedAt = time.Now().UTC()
	f.products[arg.ID] = p
	return fakeResult{rows: 1}, nil
}

func (f *masterFakeQuerier) ListProducts(_ context.Context, arg store.ListProductsParams) ([]store.ListProductsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastList = arg
	out := make([]store.ListProductsRow, 0, len(f.products))
	for _, p := range f.products {
		if arg.Category.Valid && p.Category != arg.Category.String {
			continue
		}
		if arg.LocationID.Valid && p.LocationID != arg.LocationID.Int64 {
			continue
		}
		if arg.SupplierID.Valid && p.SupplierID != arg.SupplierID.Int64 {
			continue
		}
		if lowOnly, ok := arg.LowStockOnly.(bool); ok && lowOnly && p.CurrentQty > p.ReorderPoint {
			continue
		}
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

func (f *masterFakeQuerier) CountProducts(_ context.Context, arg store.CountProductsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int64
	for _, p := range f.products {
		if arg.Category.Valid && p.Category != arg.Category.String {
			continue
		}
		if arg.LocationID.Valid && p.LocationID != arg.LocationID.Int64 {
			continue
		}
		if arg.SupplierID.Valid && p.SupplierID != arg.SupplierID.Int64 {
			continue
		}
		if lowOnly, ok := arg.LowStockOnly.(bool); ok && lowOnly && p.CurrentQty > p.ReorderPoint {
			continue
		}
		count++
	}
	return count, nil
}

func (f *masterFakeQuerier) ListProductCategories(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := make(map[string]struct{})
	var cats []string
	for _, p := range f.products {
		if _, ok := seen[p.Category]; !ok {
			seen[p.Category] = struct{}{}
			cats = append(cats, p.Category)
		}
	}
	return cats, nil
}

func TestSupplierAndLocationServices_RBACAndValidation(t *testing.T) {
	q := newMasterFakeQuerier()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	supSvc := NewSupplierService(q, validate, logger)
	locSvc := NewLocationService(q, validate, logger)

	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}
	staff := Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}
	ctx := context.Background()

	// Viewer cannot mutate suppliers or locations
	if _, err := supSvc.CreateSupplier(ctx, viewer, CreateSupplierInput{
		Name:                "Acme",
		ContactEmail:        "sales@acme.test",
		DefaultLeadTimeDays: 5,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer creating supplier, got %v", err)
	}

	if _, err := locSvc.CreateLocation(ctx, viewer, CreateLocationInput{
		Code: "A-01",
		Name: "Aisle 1",
		Zone: "Dry",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer creating location, got %v", err)
	}

	// Staff creates supplier (email lowercased)
	sup, err := supSvc.CreateSupplier(ctx, staff, CreateSupplierInput{
		Name:                "  Acme Supply  ",
		ContactEmail:        "ORDERS@ACME.TEST",
		DefaultLeadTimeDays: 5,
	})
	if err != nil {
		t.Fatalf("CreateSupplier failed: %v", err)
	}
	if sup.ContactEmail != "orders@acme.test" || sup.Name != "Acme Supply" {
		t.Fatalf("unexpected normalized supplier: %+v", sup)
	}

	// Updating missing supplier -> ErrNotFound
	if _, err := supSvc.UpdateSupplier(ctx, staff, UpdateSupplierInput{
		ID:                  999,
		Name:                "Missing",
		ContactEmail:        "missing@acme.test",
		DefaultLeadTimeDays: 3,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Staff creates location (code uppercased), duplicate code -> ErrConflict
	loc, err := locSvc.CreateLocation(ctx, staff, CreateLocationInput{
		Code: "a-01-r1",
		Name: "Aisle 1 Rack 1",
		Zone: "Main",
	})
	if err != nil {
		t.Fatalf("CreateLocation failed: %v", err)
	}
	if loc.Code != "A-01-R1" {
		t.Fatalf("expected uppercase location code A-01-R1, got %q", loc.Code)
	}

	if _, err := locSvc.CreateLocation(ctx, staff, CreateLocationInput{
		Code: "a-01-r1",
		Name: "Duplicate",
		Zone: "Main",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate location code, got %v", err)
	}

	// Viewer can list both
	supList, err := supSvc.ListSuppliers(ctx, viewer, 1, 25)
	if err != nil || supList.Total != 1 {
		t.Fatalf("expected 1 supplier for viewer, got total=%d err=%v", supList.Total, err)
	}
	locList, err := locSvc.ListLocations(ctx, viewer, 1, 25)
	if err != nil || locList.Total != 1 {
		t.Fatalf("expected 1 location for viewer, got total=%d err=%v", locList.Total, err)
	}
}

func TestProductService_CRUDMoneySortAndEscaping(t *testing.T) {
	q := newMasterFakeQuerier()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	validate := validator.New()
	supSvc := NewSupplierService(q, validate, logger)
	locSvc := NewLocationService(q, validate, logger)
	prodSvc := NewProductService(q, validate, logger)

	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}
	staff := Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}
	ctx := context.Background()

	sup, err := supSvc.CreateSupplier(ctx, staff, CreateSupplierInput{
		Name:                "Bolt Co",
		ContactEmail:        "orders@bolt.test",
		DefaultLeadTimeDays: 7,
	})
	if err != nil {
		t.Fatalf("seed supplier: %v", err)
	}
	loc, err := locSvc.CreateLocation(ctx, staff, CreateLocationInput{
		Code: "B-02",
		Name: "Bin 2",
		Zone: "Hardware",
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}

	// Viewer cannot create
	if _, err := prodSvc.CreateProduct(ctx, viewer, CreateProductInput{
		SKU:          "SKU-01",
		Name:         "Bolt",
		Category:     "Fasteners",
		SupplierID:   sup.ID,
		LocationID:   loc.ID,
		ReorderPoint: 10,
		LeadTimeDays: 7,
		UnitCost:     "1.50",
		SellingPrice: "3.00",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer creating product, got %v", err)
	}

	// Invalid money -> ErrValidation
	if _, err := prodSvc.CreateProduct(ctx, staff, CreateProductInput{
		SKU:          "SKU-01",
		Name:         "Bolt",
		Category:     "Fasteners",
		SupplierID:   sup.ID,
		LocationID:   loc.ID,
		ReorderPoint: 10,
		LeadTimeDays: 7,
		UnitCost:     "-1.50",
		SellingPrice: "3.00",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for negative unit_cost, got %v", err)
	}

	// Missing FK -> ErrValidation
	if _, err := prodSvc.CreateProduct(ctx, staff, CreateProductInput{
		SKU:          "SKU-01",
		Name:         "Bolt",
		Category:     "Fasteners",
		SupplierID:   999,
		LocationID:   loc.ID,
		ReorderPoint: 10,
		LeadTimeDays: 7,
		UnitCost:     "1.5",
		SellingPrice: "3",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for missing supplier FK, got %v", err)
	}

	// Valid create normalizes money and initializes CurrentQty to 0
	created, err := prodSvc.CreateProduct(ctx, staff, CreateProductInput{
		SKU:          "SKU_01",
		Name:         "Hex Bolt",
		Category:     "Fasteners",
		SupplierID:   sup.ID,
		LocationID:   loc.ID,
		ReorderPoint: 10,
		LeadTimeDays: 7,
		UnitCost:     "1.5",
		SellingPrice: "3",
	})
	if err != nil {
		t.Fatalf("CreateProduct failed: %v", err)
	}
	if created.CurrentQty != 0 || created.UnitCost != "1.50" || created.SellingPrice != "3.00" {
		t.Fatalf("unexpected created product: %+v", created)
	}

	// Duplicate SKU -> ErrConflict
	if _, err := prodSvc.CreateProduct(ctx, staff, CreateProductInput{
		SKU:          "sku_01",
		Name:         "Duplicate",
		Category:     "Fasteners",
		SupplierID:   sup.ID,
		LocationID:   loc.ID,
		ReorderPoint: 5,
		LeadTimeDays: 3,
		UnitCost:     "1.00",
		SellingPrice: "2.00",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate SKU, got %v", err)
	}

	// Simulate stock added via ledger; UpdateProduct must preserve CurrentQty
	q.mu.Lock()
	p := q.products[created.ID]
	p.CurrentQty = 42
	q.products[created.ID] = p
	q.mu.Unlock()

	updated, err := prodSvc.UpdateProduct(ctx, staff, UpdateProductInput{
		ID:           created.ID,
		SKU:          "SKU_01",
		Name:         "Stainless Hex Bolt",
		Category:     "Fasteners",
		SupplierID:   sup.ID,
		LocationID:   loc.ID,
		ReorderPoint: 15,
		LeadTimeDays: 5,
		UnitCost:     "1.75",
		SellingPrice: "3.50",
	})
	if err != nil {
		t.Fatalf("UpdateProduct failed: %v", err)
	}
	if updated.CurrentQty != 42 || updated.Name != "Stainless Hex Bolt" {
		t.Fatalf("expected CurrentQty=42 preserved, got %+v", updated)
	}

	// Sort allowlist rejects arbitrary strings and LIKE wildcards are escaped
	if got := NormalizeProductSort("qty_desc; DROP TABLE products"); got != "" {
		t.Fatalf("expected unsafe sort rejected to empty string, got %q", got)
	}
	res, err := prodSvc.ListProducts(ctx, viewer, ProductFilter{
		Search:   "SKU_01%",
		SortBy:   "qty_desc",
		Page:     1,
		PageSize: 25,
	})
	if err != nil {
		t.Fatalf("ListProducts failed: %v", err)
	}
	if res.SortBy != "qty_desc" {
		t.Fatalf("expected SortBy=qty_desc, got %q", res.SortBy)
	}
	if q.lastList.Search.String != `%SKU\_01\%%` {
		t.Fatalf("expected escaped LIKE pattern, got %q", q.lastList.Search.String)
	}
}
