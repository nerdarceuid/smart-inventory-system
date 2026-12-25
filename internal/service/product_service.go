package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// ProductFilter defines search, filter, sort, and pagination parameters for listing products.
type ProductFilter struct {
	Search       string
	Category     string
	LocationID   int64
	SupplierID   int64
	LowStockOnly bool
	SortBy       string
	Page         int32
	PageSize     int32
}

// ProductListResult holds paginated products and filter metadata for the inventory workspace.
type ProductListResult struct {
	Items      []store.ListProductsRow
	Total      int64
	Page       int32
	PageSize   int32
	TotalPages int32
	Categories []string
	SortBy     string
}

// CreateProductInput defines validated parameters for creating a product SKU.
// CurrentQty always starts at 0; stock additions go through the atomic stock ledger.
type CreateProductInput struct {
	SKU          string `validate:"required,min=1,max=100"`
	Name         string `validate:"required,min=1,max=255"`
	Category     string `validate:"required,min=1,max=100"`
	SupplierID   int64  `validate:"required,gt=0"`
	LocationID   int64  `validate:"required,gt=0"`
	ReorderPoint int32  `validate:"gte=0"`
	LeadTimeDays int32  `validate:"gte=0,lte=3650"`
	UnitCost     string `validate:"required"`
	SellingPrice string `validate:"required"`
}

// UpdateProductInput defines validated parameters for updating product metadata.
// Stock quantity is intentionally excluded so all quantity changes flow through the ledger.
type UpdateProductInput struct {
	ID           int64  `validate:"required,gt=0"`
	SKU          string `validate:"required,min=1,max=100"`
	Name         string `validate:"required,min=1,max=255"`
	Category     string `validate:"required,min=1,max=100"`
	SupplierID   int64  `validate:"required,gt=0"`
	LocationID   int64  `validate:"required,gt=0"`
	ReorderPoint int32  `validate:"gte=0"`
	LeadTimeDays int32  `validate:"gte=0,lte=3650"`
	UnitCost     string `validate:"required"`
	SellingPrice string `validate:"required"`
}

// ProductService manages product catalog CRUD and filtered inventory queries.
type ProductService struct {
	queries   store.Querier
	validate  *validator.Validate
	logger    *slog.Logger
	publisher EventPublisher
}

// NewProductService constructs a ProductService.
func NewProductService(queries store.Querier, validate *validator.Validate, logger *slog.Logger) *ProductService {
	return &ProductService{
		queries:  queries,
		validate: validate,
		logger:   logger,
	}
}

// SetEventPublisher attaches a best-effort post-commit realtime event publisher.
func (s *ProductService) SetEventPublisher(pub EventPublisher) {
	s.publisher = pub
}

// GetProduct returns a single product row by ID for any authenticated role.
func (s *ProductService) GetProduct(ctx context.Context, actor Actor, id int64) (store.GetProductByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return store.GetProductByIDRow{}, err
	}
	if id <= 0 {
		return store.GetProductByIDRow{}, ErrNotFound
	}
	prod, err := s.queries.GetProductByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetProductByIDRow{}, ErrNotFound
		}
		return store.GetProductByIDRow{}, fmt.Errorf("get product %d: %w", id, err)
	}
	return prod, nil
}

// GetProductBySKU performs an exact SKU lookup for barcode/QR scanner workflows across all authenticated roles.
func (s *ProductService) GetProductBySKU(ctx context.Context, actor Actor, rawSKU string) (store.GetProductBySKURow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return store.GetProductBySKURow{}, err
	}
	sku := strings.TrimSpace(rawSKU)
	if sku == "" || len(sku) > 100 {
		return store.GetProductBySKURow{}, fmt.Errorf("sku must be between 1 and 100 characters: %w", ErrValidation)
	}
	prod, err := s.queries.GetProductBySKU(ctx, sku)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetProductBySKURow{}, ErrNotFound
		}
		return store.GetProductBySKURow{}, fmt.Errorf("get product by sku %q: %w", sku, err)
	}
	return prod, nil
}

// NormalizeProductSort maps incoming sort query values through a strict allowlist.
func NormalizeProductSort(raw string) string {
	switch strings.TrimSpace(raw) {
	case "qty_asc", "qty_desc", "name_asc", "name_desc", "updated_desc":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

// ListProducts returns filtered, sorted, and paginated products along with distinct categories.
func (s *ProductService) ListProducts(ctx context.Context, actor Actor, filter ProductFilter) (ProductListResult, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return ProductListResult{}, err
	}

	limit, offset, currentPage := normalizePagination(filter.Page, filter.PageSize, 25, 100)
	sortBy := NormalizeProductSort(filter.SortBy)

	search := strings.TrimSpace(filter.Search)
	if len(search) > 100 {
		search = search[:100]
	}
	var searchParam sql.NullString
	if search != "" {
		searchParam = sql.NullString{String: "%" + escapeLikePattern(search) + "%", Valid: true}
	}

	category := strings.TrimSpace(filter.Category)
	var categoryParam sql.NullString
	if category != "" {
		categoryParam = sql.NullString{String: category, Valid: true}
	}

	var locationParam sql.NullInt64
	if filter.LocationID > 0 {
		locationParam = sql.NullInt64{Int64: filter.LocationID, Valid: true}
	}

	var supplierParam sql.NullInt64
	if filter.SupplierID > 0 {
		supplierParam = sql.NullInt64{Int64: filter.SupplierID, Valid: true}
	}

	items, err := s.queries.ListProducts(ctx, store.ListProductsParams{
		Search:       searchParam,
		Category:     categoryParam,
		LocationID:   locationParam,
		SupplierID:   supplierParam,
		LowStockOnly: filter.LowStockOnly,
		SortBy:       sortBy,
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		return ProductListResult{}, fmt.Errorf("list products: %w", err)
	}

	total, err := s.queries.CountProducts(ctx, store.CountProductsParams{
		Search:       searchParam,
		Category:     categoryParam,
		LocationID:   locationParam,
		SupplierID:   supplierParam,
		LowStockOnly: filter.LowStockOnly,
	})
	if err != nil {
		return ProductListResult{}, fmt.Errorf("count products: %w", err)
	}

	categories, err := s.queries.ListProductCategories(ctx)
	if err != nil {
		return ProductListResult{}, fmt.Errorf("list product categories: %w", err)
	}

	totalPages := calcTotalPages(total, limit)
	return ProductListResult{
		Items:      items,
		Total:      total,
		Page:       currentPage,
		PageSize:   limit,
		TotalPages: totalPages,
		Categories: categories,
		SortBy:     sortBy,
	}, nil
}

// ListAllProductsSummary returns lightweight SKU/name records for dropdown filters.
func (s *ProductService) ListAllProductsSummary(ctx context.Context, actor Actor) ([]store.ListAllProductsSummaryRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return nil, err
	}
	items, err := s.queries.ListAllProductsSummary(ctx)
	if err != nil {
		return nil, fmt.Errorf("list all products summary: %w", err)
	}
	return items, nil
}

// CreateProduct validates input, checks supplier/location FKs, and creates a product with 0 stock.
func (s *ProductService) CreateProduct(ctx context.Context, actor Actor, input CreateProductInput) (store.GetProductByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.GetProductByIDRow{}, err
	}

	input.SKU = strings.TrimSpace(input.SKU)
	input.Name = strings.TrimSpace(input.Name)
	input.Category = strings.TrimSpace(input.Category)

	if err := s.validate.Struct(input); err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	unitCost, err := normalizeDecimalMoney(input.UnitCost)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: unit_cost: %w", ErrValidation, err)
	}
	sellingPrice, err := normalizeDecimalMoney(input.SellingPrice)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: selling_price: %w", ErrValidation, err)
	}

	if err := s.ensureRelationsExist(ctx, input.SupplierID, input.LocationID); err != nil {
		return store.GetProductByIDRow{}, err
	}

	res, err := s.queries.CreateProduct(ctx, store.CreateProductParams{
		Sku:          input.SKU,
		Name:         input.Name,
		Category:     input.Category,
		SupplierID:   input.SupplierID,
		LocationID:   input.LocationID,
		CurrentQty:   0,
		ReorderPoint: input.ReorderPoint,
		LeadTimeDays: input.LeadTimeDays,
		UnitCost:     unitCost,
		SellingPrice: sellingPrice,
	})
	if err != nil {
		if isDuplicateKeyError(err) {
			return store.GetProductByIDRow{}, fmt.Errorf("sku already exists: %w", ErrConflict)
		}
		if isForeignKeyError(err) {
			return store.GetProductByIDRow{}, fmt.Errorf("invalid supplier or location: %w", ErrValidation)
		}
		return store.GetProductByIDRow{}, fmt.Errorf("create product: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("get created product id: %w", err)
	}

	created, err := s.queries.GetProductByID(ctx, id)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("fetch created product %d: %w", id, err)
	}

	s.logger.Info("product created",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("product_id", created.ID),
		slog.String("sku", created.Sku),
	)
	s.publishInventoryUpdate(ctx, InventoryEventProductCreated, created)
	return created, nil
}

// UpdateProduct validates input and updates product metadata without altering current_qty.
func (s *ProductService) UpdateProduct(ctx context.Context, actor Actor, input UpdateProductInput) (store.GetProductByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.GetProductByIDRow{}, err
	}

	input.SKU = strings.TrimSpace(input.SKU)
	input.Name = strings.TrimSpace(input.Name)
	input.Category = strings.TrimSpace(input.Category)

	if err := s.validate.Struct(input); err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	unitCost, err := normalizeDecimalMoney(input.UnitCost)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: unit_cost: %w", ErrValidation, err)
	}
	sellingPrice, err := normalizeDecimalMoney(input.SellingPrice)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("%w: selling_price: %w", ErrValidation, err)
	}

	if _, err := s.queries.GetProductByID(ctx, input.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetProductByIDRow{}, ErrNotFound
		}
		return store.GetProductByIDRow{}, fmt.Errorf("lookup product %d: %w", input.ID, err)
	}

	if err := s.ensureRelationsExist(ctx, input.SupplierID, input.LocationID); err != nil {
		return store.GetProductByIDRow{}, err
	}

	if _, err := s.queries.UpdateProduct(ctx, store.UpdateProductParams{
		Sku:          input.SKU,
		Name:         input.Name,
		Category:     input.Category,
		SupplierID:   input.SupplierID,
		LocationID:   input.LocationID,
		ReorderPoint: input.ReorderPoint,
		LeadTimeDays: input.LeadTimeDays,
		UnitCost:     unitCost,
		SellingPrice: sellingPrice,
		ID:           input.ID,
	}); err != nil {
		if isDuplicateKeyError(err) {
			return store.GetProductByIDRow{}, fmt.Errorf("sku already exists: %w", ErrConflict)
		}
		if isForeignKeyError(err) {
			return store.GetProductByIDRow{}, fmt.Errorf("invalid supplier or location: %w", ErrValidation)
		}
		return store.GetProductByIDRow{}, fmt.Errorf("update product %d: %w", input.ID, err)
	}

	updated, err := s.queries.GetProductByID(ctx, input.ID)
	if err != nil {
		return store.GetProductByIDRow{}, fmt.Errorf("reload product %d: %w", input.ID, err)
	}

	s.logger.Info("product updated",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("product_id", updated.ID),
		slog.String("sku", updated.Sku),
	)
	s.publishInventoryUpdate(ctx, InventoryEventProductUpdated, updated)
	return updated, nil
}

func (s *ProductService) publishInventoryUpdate(ctx context.Context, kind InventoryEventKind, p store.GetProductByIDRow) {
	if s.publisher == nil {
		return
	}
	if err := s.publisher.PublishInventoryUpdate(ctx, InventoryUpdateEvent{
		Kind:         kind,
		ProductID:    p.ID,
		SKU:          p.Sku,
		CurrentQty:   p.CurrentQty,
		ReorderPoint: p.ReorderPoint,
	}); err != nil {
		s.logger.Warn("publish inventory update", slog.Int64("product_id", p.ID), slog.Any("error", err))
	}
}

func (s *ProductService) ensureRelationsExist(ctx context.Context, supplierID, locationID int64) error {
	if _, err := s.queries.GetSupplierByID(ctx, supplierID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("supplier %d does not exist: %w", supplierID, ErrValidation)
		}
		return fmt.Errorf("lookup supplier %d: %w", supplierID, err)
	}
	if _, err := s.queries.GetLocationByID(ctx, locationID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("location %d does not exist: %w", locationID, ErrValidation)
		}
		return fmt.Errorf("lookup location %d: %w", locationID, err)
	}
	return nil
}

func normalizePagination(page, pageSize, defaultSize, maxSize int32) (limit, offset, currentPage int32) {
	if pageSize <= 0 || pageSize > maxSize {
		pageSize = defaultSize
	}
	if page <= 0 {
		page = 1
	}
	maxPage := int32(math.MaxInt32 / pageSize)
	if page > maxPage {
		page = maxPage
	}
	offset = (page - 1) * pageSize
	return pageSize, offset, page
}

func calcTotalPages(total int64, pageSize int32) int32 {
	if total <= 0 || pageSize <= 0 {
		return 1
	}
	pages := (total + int64(pageSize) - 1) / int64(pageSize)
	if pages > int64(^uint32(0)>>1) {
		return int32(^uint32(0) >> 1)
	}
	return int32(pages)
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLikePattern(s string) string {
	return likeEscaper.Replace(s)
}

// normalizeDecimalMoney parses a non-negative decimal string up to DECIMAL(12,2) (max 9999999999.99).
func normalizeDecimalMoney(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("money value is required")
	}

	wholePart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		if strings.IndexByte(s[dot+1:], '.') >= 0 {
			return "", fmt.Errorf("invalid decimal format")
		}
		wholePart = s[:dot]
		fracPart = s[dot+1:]
		if len(fracPart) == 0 || len(fracPart) > 2 {
			return "", fmt.Errorf("decimal places must be 1 or 2 digits")
		}
	}

	if wholePart == "" || len(wholePart) > 10 || !isAllASCIIUintDigits(wholePart) {
		return "", fmt.Errorf("invalid whole number amount")
	}
	if fracPart != "" && !isAllASCIIUintDigits(fracPart) {
		return "", fmt.Errorf("invalid fractional amount")
	}

	whole, err := strconv.ParseUint(wholePart, 10, 64)
	if err != nil || whole > 9999999999 {
		return "", fmt.Errorf("amount out of range")
	}

	var frac uint64
	if fracPart != "" {
		if len(fracPart) == 1 {
			fracPart += "0"
		}
		frac, err = strconv.ParseUint(fracPart, 10, 64)
		if err != nil || frac > 99 {
			return "", fmt.Errorf("fractional amount out of range")
		}
	}

	return fmt.Sprintf("%d.%02d", whole, frac), nil
}

func isAllASCIIUintDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
