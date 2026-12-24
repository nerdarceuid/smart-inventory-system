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

// LocationListResult holds paginated warehouse location records and pagination metadata.
type LocationListResult struct {
	Items      []store.Location
	Total      int64
	Page       int32
	PageSize   int32
	TotalPages int32
}

// CreateLocationInput defines validated parameters for creating a warehouse location.
type CreateLocationInput struct {
	Code string `validate:"required,min=1,max=50"`
	Name string `validate:"required,min=1,max=255"`
	Zone string `validate:"required,min=1,max=100"`
}

// UpdateLocationInput defines validated parameters for updating a warehouse location.
type UpdateLocationInput struct {
	ID   int64  `validate:"required,gt=0"`
	Code string `validate:"required,min=1,max=50"`
	Name string `validate:"required,min=1,max=255"`
	Zone string `validate:"required,min=1,max=100"`
}

// LocationService manages warehouse location master data with dual-layer RBAC.
type LocationService struct {
	queries  store.Querier
	validate *validator.Validate
	logger   *slog.Logger
}

// NewLocationService constructs a LocationService.
func NewLocationService(queries store.Querier, validate *validator.Validate, logger *slog.Logger) *LocationService {
	return &LocationService{
		queries:  queries,
		validate: validate,
		logger:   logger,
	}
}

// ListLocations returns paginated locations and total count for any authenticated role.
func (s *LocationService) ListLocations(ctx context.Context, actor Actor, page, pageSize int32) (LocationListResult, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return LocationListResult{}, err
	}

	limit, offset, currentPage := normalizePagination(page, pageSize, 25, 100)
	items, err := s.queries.ListLocations(ctx, store.ListLocationsParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return LocationListResult{}, fmt.Errorf("list locations: %w", err)
	}
	total, err := s.queries.CountLocations(ctx)
	if err != nil {
		return LocationListResult{}, fmt.Errorf("count locations: %w", err)
	}
	return LocationListResult{
		Items:      items,
		Total:      total,
		Page:       currentPage,
		PageSize:   limit,
		TotalPages: calcTotalPages(total, limit),
	}, nil
}

// ListAllLocations returns all locations sorted by code for selector dropdowns.
func (s *LocationService) ListAllLocations(ctx context.Context, actor Actor) ([]store.Location, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return nil, err
	}

	items, err := s.queries.ListAllLocations(ctx)
	if err != nil {
		return nil, fmt.Errorf("list all locations: %w", err)
	}
	return items, nil
}

// CreateLocation validates and creates a new warehouse location (Admin or Staff only).
func (s *LocationService) CreateLocation(ctx context.Context, actor Actor, input CreateLocationInput) (store.Location, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.Location{}, err
	}

	input.Code = strings.ToUpper(strings.TrimSpace(input.Code))
	input.Name = strings.TrimSpace(input.Name)
	input.Zone = strings.TrimSpace(input.Zone)
	if err := s.validate.Struct(input); err != nil {
		return store.Location{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	res, err := s.queries.CreateLocation(ctx, store.CreateLocationParams{
		Code: input.Code,
		Name: input.Name,
		Zone: input.Zone,
	})
	if err != nil {
		if isDuplicateKeyError(err) {
			return store.Location{}, fmt.Errorf("location code already exists: %w", ErrConflict)
		}
		return store.Location{}, fmt.Errorf("create location: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return store.Location{}, fmt.Errorf("get created location id: %w", err)
	}

	created, err := s.queries.GetLocationByID(ctx, id)
	if err != nil {
		return store.Location{}, fmt.Errorf("fetch created location %d: %w", id, err)
	}

	s.logger.Info("location created",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("location_id", created.ID),
		slog.String("code", created.Code),
	)
	return created, nil
}

// UpdateLocation validates and updates an existing location (Admin or Staff only).
func (s *LocationService) UpdateLocation(ctx context.Context, actor Actor, input UpdateLocationInput) (store.Location, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.Location{}, err
	}

	input.Code = strings.ToUpper(strings.TrimSpace(input.Code))
	input.Name = strings.TrimSpace(input.Name)
	input.Zone = strings.TrimSpace(input.Zone)
	if err := s.validate.Struct(input); err != nil {
		return store.Location{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	if _, err := s.queries.GetLocationByID(ctx, input.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Location{}, ErrNotFound
		}
		return store.Location{}, fmt.Errorf("lookup location %d: %w", input.ID, err)
	}

	if _, err := s.queries.UpdateLocation(ctx, store.UpdateLocationParams{
		Code: input.Code,
		Name: input.Name,
		Zone: input.Zone,
		ID:   input.ID,
	}); err != nil {
		if isDuplicateKeyError(err) {
			return store.Location{}, fmt.Errorf("location code already exists: %w", ErrConflict)
		}
		return store.Location{}, fmt.Errorf("update location %d: %w", input.ID, err)
	}

	updated, err := s.queries.GetLocationByID(ctx, input.ID)
	if err != nil {
		return store.Location{}, fmt.Errorf("reload location %d: %w", input.ID, err)
	}

	s.logger.Info("location updated",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("location_id", updated.ID),
		slog.String("code", updated.Code),
	)
	return updated, nil
}
