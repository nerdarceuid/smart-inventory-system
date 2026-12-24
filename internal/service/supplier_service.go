package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// SupplierListResult holds paginated supplier records and pagination metadata.
type SupplierListResult struct {
	Items      []store.Supplier
	Total      int64
	Page       int32
	PageSize   int32
	TotalPages int32
}

// CreateSupplierInput defines validated parameters for creating a supplier.
type CreateSupplierInput struct {
	Name                string `validate:"required,min=1,max=255"`
	ContactEmail        string `validate:"required,email,max=255"`
	DefaultLeadTimeDays int32  `validate:"gte=0,lte=3650"`
}

// UpdateSupplierInput defines validated parameters for updating a supplier.
type UpdateSupplierInput struct {
	ID                  int64  `validate:"required,gt=0"`
	Name                string `validate:"required,min=1,max=255"`
	ContactEmail        string `validate:"required,email,max=255"`
	DefaultLeadTimeDays int32  `validate:"gte=0,lte=3650"`
}

// SupplierService manages supplier master data with dual-layer RBAC.
type SupplierService struct {
	queries  store.Querier
	validate *validator.Validate
	logger   *slog.Logger
}

// NewSupplierService constructs a SupplierService.
func NewSupplierService(queries store.Querier, validate *validator.Validate, logger *slog.Logger) *SupplierService {
	return &SupplierService{
		queries:  queries,
		validate: validate,
		logger:   logger,
	}
}

// ListSuppliers returns paginated suppliers and total count for any authenticated role.
func (s *SupplierService) ListSuppliers(ctx context.Context, actor Actor, page, pageSize int32) (SupplierListResult, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return SupplierListResult{}, err
	}

	limit, offset, currentPage := normalizePagination(page, pageSize, 25, 100)
	items, err := s.queries.ListSuppliers(ctx, store.ListSuppliersParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return SupplierListResult{}, fmt.Errorf("list suppliers: %w", err)
	}
	total, err := s.queries.CountSuppliers(ctx)
	if err != nil {
		return SupplierListResult{}, fmt.Errorf("count suppliers: %w", err)
	}
	return SupplierListResult{
		Items:      items,
		Total:      total,
		Page:       currentPage,
		PageSize:   limit,
		TotalPages: calcTotalPages(total, limit),
	}, nil
}

// ListAllSuppliers returns all suppliers sorted by name for selector dropdowns.
func (s *SupplierService) ListAllSuppliers(ctx context.Context, actor Actor) ([]store.Supplier, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return nil, err
	}

	items, err := s.queries.ListAllSuppliers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list all suppliers: %w", err)
	}
	return items, nil
}

// CreateSupplier validates and persists a new supplier (Admin or Staff only).
func (s *SupplierService) CreateSupplier(ctx context.Context, actor Actor, input CreateSupplierInput) (store.Supplier, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.Supplier{}, err
	}

	input.Name = strings.TrimSpace(input.Name)
	input.ContactEmail = strings.ToLower(strings.TrimSpace(input.ContactEmail))
	if err := s.validate.Struct(input); err != nil {
		return store.Supplier{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	res, err := s.queries.CreateSupplier(ctx, store.CreateSupplierParams{
		Name:                input.Name,
		ContactEmail:        input.ContactEmail,
		DefaultLeadTimeDays: input.DefaultLeadTimeDays,
	})
	if err != nil {
		return store.Supplier{}, fmt.Errorf("create supplier: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return store.Supplier{}, fmt.Errorf("get created supplier id: %w", err)
	}

	created, err := s.queries.GetSupplierByID(ctx, id)
	if err != nil {
		return store.Supplier{}, fmt.Errorf("fetch created supplier %d: %w", id, err)
	}

	s.logger.Info("supplier created",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("supplier_id", created.ID),
		slog.String("name", created.Name),
	)
	return created, nil
}

// UpdateSupplier validates and updates an existing supplier (Admin or Staff only).
func (s *SupplierService) UpdateSupplier(ctx context.Context, actor Actor, input UpdateSupplierInput) (store.Supplier, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.Supplier{}, err
	}

	input.Name = strings.TrimSpace(input.Name)
	input.ContactEmail = strings.ToLower(strings.TrimSpace(input.ContactEmail))
	if err := s.validate.Struct(input); err != nil {
		return store.Supplier{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	if _, err := s.queries.GetSupplierByID(ctx, input.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Supplier{}, ErrNotFound
		}
		return store.Supplier{}, fmt.Errorf("lookup supplier %d: %w", input.ID, err)
	}

	if _, err := s.queries.UpdateSupplier(ctx, store.UpdateSupplierParams{
		Name:                input.Name,
		ContactEmail:        input.ContactEmail,
		DefaultLeadTimeDays: input.DefaultLeadTimeDays,
		ID:                  input.ID,
	}); err != nil {
		return store.Supplier{}, fmt.Errorf("update supplier %d: %w", input.ID, err)
	}

	updated, err := s.queries.GetSupplierByID(ctx, input.ID)
	if err != nil {
		return store.Supplier{}, fmt.Errorf("reload supplier %d: %w", input.ID, err)
	}

	s.logger.Info("supplier updated",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("supplier_id", updated.ID),
		slog.String("name", updated.Name),
	)
	return updated, nil
}
