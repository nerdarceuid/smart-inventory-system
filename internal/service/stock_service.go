package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// AdjustStockInput defines validated parameters for an atomic IN, OUT, or ADJUSTMENT stock mutation.
type AdjustStockInput struct {
	ProductID     int64                            `validate:"required,gt=0"`
	MovementType  store.StockMovementsMovementType `validate:"required,oneof=IN OUT ADJUSTMENT"`
	QuantityDelta int32                            `validate:"required"`
	Reason        string                           `validate:"required,min=1,max=255"`
}

// VoidMovementInput defines validated parameters for an Admin-only compensating VOID operation.
type VoidMovementInput struct {
	MovementID int64  `validate:"required,gt=0"`
	Reason     string `validate:"required,min=1,max=255"`
}

// StockMovementFilter defines query filters and pagination for the audit ledger.
type StockMovementFilter struct {
	ProductID    int64
	MovementType store.StockMovementsMovementType
	FromDate     string
	ToDate       string
	Page         int32
	PageSize     int32
}

// StockMovementListResult holds paginated audit ledger rows and pagination metadata.
type StockMovementListResult struct {
	Items      []store.ListStockMovementsRow
	Total      int64
	Page       int32
	PageSize   int32
	TotalPages int32
}

// StockService enforces atomic row-locked stock mutations and the tamper-evident append-only ledger.
type StockService struct {
	queries   store.Querier
	tx        TxRunner
	validate  *validator.Validate
	logger    *slog.Logger
	publisher EventPublisher
}

// NewStockService constructs a StockService.
func NewStockService(queries store.Querier, tx TxRunner, validate *validator.Validate, logger *slog.Logger) *StockService {
	return &StockService{
		queries:  queries,
		tx:       tx,
		validate: validate,
		logger:   logger,
	}
}

// SetEventPublisher attaches a best-effort post-commit realtime event publisher.
func (s *StockService) SetEventPublisher(pub EventPublisher) {
	s.publisher = pub
}

// CountOpenAlerts returns the current count of OPEN alerts for the live navbar badge.
func (s *StockService) CountOpenAlerts(ctx context.Context, actor Actor) (int64, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return 0, err
	}
	count, err := s.queries.CountOpenAlerts(ctx)
	if err != nil {
		return 0, fmt.Errorf("count open alerts: %w", err)
	}
	return count, nil
}

// ListMovements returns paginated stock movements filtered by product, movement type, and UTC date range.
func (s *StockService) ListMovements(ctx context.Context, actor Actor, filter StockMovementFilter) (StockMovementListResult, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return StockMovementListResult{}, err
	}

	limit, offset, currentPage := normalizePagination(filter.Page, filter.PageSize, 25, 100)

	var productParam sql.NullInt64
	if filter.ProductID > 0 {
		productParam = sql.NullInt64{Int64: filter.ProductID, Valid: true}
	}

	var typeParam store.NullStockMovementsMovementType
	if normalizedType, ok := normalizeMovementTypeFilter(filter.MovementType); ok {
		typeParam = store.NullStockMovementsMovementType{
			StockMovementsMovementType: normalizedType,
			Valid:                      true,
		}
	} else if strings.TrimSpace(string(filter.MovementType)) != "" {
		return StockMovementListResult{}, fmt.Errorf("invalid movement_type filter: %w", ErrValidation)
	}

	var fromParam sql.NullTime
	if raw := strings.TrimSpace(filter.FromDate); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return StockMovementListResult{}, fmt.Errorf("invalid from date: %w", ErrValidation)
		}
		fromParam = sql.NullTime{Time: parsed.UTC(), Valid: true}
	}

	var toParam sql.NullTime
	if raw := strings.TrimSpace(filter.ToDate); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return StockMovementListResult{}, fmt.Errorf("invalid to date: %w", ErrValidation)
		}
		endOfDay := parsed.UTC().Add(23*time.Hour + 59*time.Minute + 59*time.Second)
		toParam = sql.NullTime{Time: endOfDay, Valid: true}
	}

	if fromParam.Valid && toParam.Valid && fromParam.Time.After(toParam.Time) {
		return StockMovementListResult{}, fmt.Errorf("from date cannot be after to date: %w", ErrValidation)
	}

	items, err := s.queries.ListStockMovements(ctx, store.ListStockMovementsParams{
		ProductID:     productParam,
		MovementType:  typeParam,
		FromCreatedAt: fromParam,
		ToCreatedAt:   toParam,
		Limit:         limit,
		Offset:        offset,
	})
	if err != nil {
		return StockMovementListResult{}, fmt.Errorf("list stock movements: %w", err)
	}

	total, err := s.queries.CountStockMovements(ctx, store.CountStockMovementsParams{
		ProductID:     productParam,
		MovementType:  typeParam,
		FromCreatedAt: fromParam,
		ToCreatedAt:   toParam,
	})
	if err != nil {
		return StockMovementListResult{}, fmt.Errorf("count stock movements: %w", err)
	}

	return StockMovementListResult{
		Items:      items,
		Total:      total,
		Page:       currentPage,
		PageSize:   limit,
		TotalPages: calcTotalPages(total, limit),
	}, nil
}

// AdjustStock executes an atomic IN, OUT, or ADJUSTMENT mutation under a FOR UPDATE product lock.
func (s *StockService) AdjustStock(ctx context.Context, actor Actor, input AdjustStockInput) (store.GetStockMovementByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.GetStockMovementByIDRow{}, err
	}

	input.Reason = strings.TrimSpace(input.Reason)
	if err := s.validate.Struct(input); err != nil {
		return store.GetStockMovementByIDRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}
	if err := validateMovementDirection(input.MovementType, input.QuantityDelta); err != nil {
		return store.GetStockMovementByIDRow{}, err
	}

	var created store.GetStockMovementByIDRow
	var reorderPoint int32
	err := s.tx.WithTx(ctx, func(q store.Querier) error {
		prod, err := q.GetProductForUpdate(ctx, input.ProductID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock product %d: %w", input.ProductID, err)
		}
		reorderPoint = prod.ReorderPoint

		newQty64 := int64(prod.CurrentQty) + int64(input.QuantityDelta)
		if newQty64 < 0 {
			return fmt.Errorf("product %s has %d units available: %w", prod.Sku, prod.CurrentQty, ErrInsufficientStock)
		}
		if newQty64 > math.MaxInt32 {
			return fmt.Errorf("resulting quantity exceeds limit: %w", ErrValidation)
		}
		newQty := int32(newQty64)

		res, err := q.InsertStockMovement(ctx, store.InsertStockMovementParams{
			ProductID:        prod.ID,
			CreatedBy:        actor.UserID,
			MovementType:     input.MovementType,
			QuantityDelta:    input.QuantityDelta,
			BalanceAfter:     newQty,
			Reason:           input.Reason,
			VoidedMovementID: sql.NullInt64{Valid: false},
		})
		if err != nil {
			return fmt.Errorf("insert stock movement for product %d: %w", prod.ID, err)
		}

		movementID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("get created movement id: %w", err)
		}

		if _, err := q.UpdateProductQty(ctx, store.UpdateProductQtyParams{
			CurrentQty: newQty,
			ID:         prod.ID,
		}); err != nil {
			return fmt.Errorf("update product %d qty: %w", prod.ID, err)
		}

		created, err = q.GetStockMovementByID(ctx, movementID)
		if err != nil {
			return fmt.Errorf("load created stock movement %d: %w", movementID, err)
		}
		return nil
	})
	if err != nil {
		return store.GetStockMovementByIDRow{}, err
	}

	s.logger.Info("stock movement recorded",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("product_id", created.ProductID),
		slog.Int64("movement_id", created.ID),
		slog.String("movement_type", string(created.MovementType)),
		slog.Int("quantity_delta", int(created.QuantityDelta)),
		slog.Int("balance_after", int(created.BalanceAfter)),
	)
	s.publishStockEvent(ctx, InventoryEventStockAdjusted, created, reorderPoint)
	return created, nil
}

// VoidMovement is Admin-only: it marks the original movement as voided and appends a compensating VOID row
// inside a single transaction while locking the product row first to prevent cross-transaction deadlocks.
func (s *StockService) VoidMovement(ctx context.Context, actor Actor, input VoidMovementInput) (store.GetStockMovementByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN); err != nil {
		return store.GetStockMovementByIDRow{}, err
	}

	input.Reason = strings.TrimSpace(input.Reason)
	if err := s.validate.Struct(input); err != nil {
		return store.GetStockMovementByIDRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	// Read immutable product_id outside the lock so the transaction always locks products -> stock_movements.
	snapshot, err := s.queries.GetStockMovementByID(ctx, input.MovementID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetStockMovementByIDRow{}, ErrNotFound
		}
		return store.GetStockMovementByIDRow{}, fmt.Errorf("lookup stock movement %d: %w", input.MovementID, err)
	}

	var compensating store.GetStockMovementByIDRow
	var reorderPoint int32
	err = s.tx.WithTx(ctx, func(q store.Querier) error {
		prod, err := q.GetProductForUpdate(ctx, snapshot.ProductID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock product %d for void: %w", snapshot.ProductID, err)
		}
		reorderPoint = prod.ReorderPoint

		orig, err := q.GetStockMovementForUpdate(ctx, input.MovementID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock stock movement %d: %w", input.MovementID, err)
		}

		if orig.MovementType == store.StockMovementsMovementTypeVOID {
			return ErrCannotVoid
		}
		if orig.IsVoided {
			return ErrAlreadyVoided
		}

		compDelta64 := -int64(orig.QuantityDelta)
		if compDelta64 == 0 || compDelta64 < math.MinInt32 || compDelta64 > math.MaxInt32 {
			return fmt.Errorf("invalid compensating delta: %w", ErrValidation)
		}

		newQty64 := int64(prod.CurrentQty) + compDelta64
		if newQty64 < 0 {
			return fmt.Errorf("voiding movement %d would result in negative stock: %w", orig.ID, ErrInsufficientStock)
		}
		if newQty64 > math.MaxInt32 {
			return fmt.Errorf("resulting quantity exceeds limit: %w", ErrValidation)
		}
		newQty := int32(newQty64)

		markRes, err := q.MarkStockMovementVoided(ctx, orig.ID)
		if err != nil {
			return fmt.Errorf("mark movement %d voided: %w", orig.ID, err)
		}
		affected, err := markRes.RowsAffected()
		if err != nil {
			return fmt.Errorf("check void update rows affected: %w", err)
		}
		if affected != 1 {
			return ErrAlreadyVoided
		}

		insRes, err := q.InsertStockMovement(ctx, store.InsertStockMovementParams{
			ProductID:        prod.ID,
			CreatedBy:        actor.UserID,
			MovementType:     store.StockMovementsMovementTypeVOID,
			QuantityDelta:    int32(compDelta64),
			BalanceAfter:     newQty,
			Reason:           input.Reason,
			VoidedMovementID: sql.NullInt64{Int64: orig.ID, Valid: true},
		})
		if err != nil {
			if isDuplicateKeyError(err) {
				return ErrAlreadyVoided
			}
			return fmt.Errorf("insert compensating void movement for %d: %w", orig.ID, err)
		}

		voidID, err := insRes.LastInsertId()
		if err != nil {
			return fmt.Errorf("get compensating void id: %w", err)
		}

		if _, err := q.UpdateProductQty(ctx, store.UpdateProductQtyParams{
			CurrentQty: newQty,
			ID:         prod.ID,
		}); err != nil {
			return fmt.Errorf("update product %d qty after void: %w", prod.ID, err)
		}

		compensating, err = q.GetStockMovementByID(ctx, voidID)
		if err != nil {
			return fmt.Errorf("load compensating void movement %d: %w", voidID, err)
		}
		return nil
	})
	if err != nil {
		return store.GetStockMovementByIDRow{}, err
	}

	s.logger.Info("admin voided stock movement",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("original_movement_id", input.MovementID),
		slog.Int64("void_movement_id", compensating.ID),
		slog.Int64("product_id", compensating.ProductID),
		slog.Int("quantity_delta", int(compensating.QuantityDelta)),
		slog.Int("balance_after", int(compensating.BalanceAfter)),
	)
	s.publishStockEvent(ctx, InventoryEventMovementVoided, compensating, reorderPoint)
	return compensating, nil
}

func (s *StockService) publishStockEvent(ctx context.Context, kind InventoryEventKind, row store.GetStockMovementByIDRow, reorderPoint int32) {
	if s.publisher == nil {
		return
	}
	if err := s.publisher.PublishInventoryUpdate(ctx, InventoryUpdateEvent{
		Kind:         kind,
		ProductID:    row.ProductID,
		SKU:          row.ProductSku,
		CurrentQty:   row.BalanceAfter,
		ReorderPoint: reorderPoint,
		MovementID:   row.ID,
	}); err != nil {
		s.logger.Warn("publish stock event", slog.Int64("product_id", row.ProductID), slog.Any("error", err))
	}
}

func validateMovementDirection(mType store.StockMovementsMovementType, delta int32) error {
	if delta == math.MinInt32 {
		return fmt.Errorf("quantity delta out of safe range: %w", ErrValidation)
	}
	switch mType {
	case store.StockMovementsMovementTypeIN:
		if delta <= 0 {
			return fmt.Errorf("IN movement requires positive quantity: %w", ErrValidation)
		}
	case store.StockMovementsMovementTypeOUT:
		if delta >= 0 {
			return fmt.Errorf("OUT movement requires negative quantity delta: %w", ErrValidation)
		}
	case store.StockMovementsMovementTypeADJUSTMENT:
		if delta == 0 {
			return fmt.Errorf("ADJUSTMENT requires non-zero quantity delta: %w", ErrValidation)
		}
	default:
		return fmt.Errorf("unsupported movement type %q: %w", mType, ErrValidation)
	}
	return nil
}

func normalizeMovementTypeFilter(raw store.StockMovementsMovementType) (store.StockMovementsMovementType, bool) {
	switch store.StockMovementsMovementType(strings.ToUpper(strings.TrimSpace(string(raw)))) {
	case store.StockMovementsMovementTypeIN:
		return store.StockMovementsMovementTypeIN, true
	case store.StockMovementsMovementTypeOUT:
		return store.StockMovementsMovementTypeOUT, true
	case store.StockMovementsMovementTypeADJUSTMENT:
		return store.StockMovementsMovementTypeADJUSTMENT, true
	case store.StockMovementsMovementTypeVOID:
		return store.StockMovementsMovementTypeVOID, true
	default:
		return "", false
	}
}
