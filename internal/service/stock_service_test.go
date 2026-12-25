package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// lockingStockStore simulates InnoDB row-level transactional isolation + rollback for concurrency tests.
type lockingStockStore struct {
	store.Querier
	txMu       sync.Mutex
	mu         sync.Mutex
	nextMoveID int64
	products   map[int64]store.Product
	movements  map[int64]store.StockMovement
	users      map[int64]string
	lastFilter store.ListStockMovementsParams
}

func newLockingStockStore() *lockingStockStore {
	return &lockingStockStore{
		nextMoveID: 1,
		products: map[int64]store.Product{
			1: {
				ID:           1,
				Sku:          "BOLT-M8",
				Name:         "M8 Stainless Bolt",
				Category:     "Fasteners",
				SupplierID:   1,
				LocationID:   1,
				CurrentQty:   0,
				ReorderPoint: 5,
				LeadTimeDays: 7,
				UnitCost:     "0.50",
				SellingPrice: "1.25",
				UpdatedAt:    time.Now().UTC(),
			},
		},
		movements: make(map[int64]store.StockMovement),
		users: map[int64]string{
			1: "admin@warehouse.local",
			2: "staff@warehouse.local",
			3: "viewer@warehouse.local",
		},
	}
}

func (s *lockingStockStore) WithTx(_ context.Context, fn TxFunc) error {
	s.txMu.Lock()
	defer s.txMu.Unlock()

	s.mu.Lock()
	prodSnap := make(map[int64]store.Product, len(s.products))
	maps.Copy(prodSnap, s.products)
	moveSnap := make(map[int64]store.StockMovement, len(s.movements))
	maps.Copy(moveSnap, s.movements)
	nextIDSnap := s.nextMoveID
	s.mu.Unlock()

	if err := fn(s); err != nil {
		s.mu.Lock()
		s.products = prodSnap
		s.movements = moveSnap
		s.nextMoveID = nextIDSnap
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *lockingStockStore) GetProductForUpdate(_ context.Context, id int64) (store.GetProductForUpdateRow, error) {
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

func (s *lockingStockStore) UpdateProductQty(_ context.Context, arg store.UpdateProductQtyParams) (sql.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.products[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	p.CurrentQty = arg.CurrentQty
	p.UpdatedAt = time.Now().UTC()
	s.products[arg.ID] = p
	return fakeResult{rows: 1}, nil
}

func (s *lockingStockStore) InsertStockMovement(_ context.Context, arg store.InsertStockMovementParams) (sql.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	return fakeResult{lastID: id, rows: 1}, nil
}

func (s *lockingStockStore) GetStockMovementByID(_ context.Context, id int64) (store.GetStockMovementByIDRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.movements[id]
	if !ok {
		return store.GetStockMovementByIDRow{}, sql.ErrNoRows
	}
	p := s.products[m.ProductID]
	return store.GetStockMovementByIDRow{
		ID:               m.ID,
		ProductID:        m.ProductID,
		ProductSku:       p.Sku,
		ProductName:      p.Name,
		CreatedBy:        m.CreatedBy,
		CreatedByEmail:   s.users[m.CreatedBy],
		MovementType:     m.MovementType,
		QuantityDelta:    m.QuantityDelta,
		BalanceAfter:     m.BalanceAfter,
		Reason:           m.Reason,
		IsVoided:         m.IsVoided,
		VoidedMovementID: m.VoidedMovementID,
		CreatedAt:        m.CreatedAt,
	}, nil
}

func (s *lockingStockStore) GetStockMovementForUpdate(_ context.Context, id int64) (store.StockMovement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.movements[id]
	if !ok {
		return store.StockMovement{}, sql.ErrNoRows
	}
	return m, nil
}

func (s *lockingStockStore) MarkStockMovementVoided(_ context.Context, id int64) (sql.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.movements[id]
	if !ok || m.IsVoided || m.MovementType == store.StockMovementsMovementTypeVOID {
		return fakeResult{rows: 0}, nil
	}
	m.IsVoided = true
	s.movements[id] = m
	return fakeResult{rows: 1}, nil
}

func (s *lockingStockStore) ListStockMovements(_ context.Context, arg store.ListStockMovementsParams) ([]store.ListStockMovementsRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastFilter = arg
	out := make([]store.ListStockMovementsRow, 0, len(s.movements))
	for _, m := range s.movements {
		if arg.ProductID.Valid && m.ProductID != arg.ProductID.Int64 {
			continue
		}
		if arg.MovementType.Valid && m.MovementType != arg.MovementType.StockMovementsMovementType {
			continue
		}
		p := s.products[m.ProductID]
		out = append(out, store.ListStockMovementsRow{
			ID:               m.ID,
			ProductID:        m.ProductID,
			ProductSku:       p.Sku,
			ProductName:      p.Name,
			CreatedBy:        m.CreatedBy,
			CreatedByEmail:   s.users[m.CreatedBy],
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

func (s *lockingStockStore) CountStockMovements(_ context.Context, arg store.CountStockMovementsParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, m := range s.movements {
		if arg.ProductID.Valid && m.ProductID != arg.ProductID.Int64 {
			continue
		}
		if arg.MovementType.Valid && m.MovementType != arg.MovementType.StockMovementsMovementType {
			continue
		}
		n++
	}
	return n, nil
}

func TestStockService_RBACValidationAndAdjustments(t *testing.T) {
	st := newLockingStockStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewStockService(st, st, validator.New(), logger)

	admin := Actor{UserID: 1, Email: "admin@warehouse.local", Role: store.UsersRoleADMIN}
	staff := Actor{UserID: 2, Email: "staff@warehouse.local", Role: store.UsersRoleSTAFF}
	viewer := Actor{UserID: 3, Email: "viewer@warehouse.local", Role: store.UsersRoleVIEWER}
	ctx := context.Background()

	// Viewer cannot mutate stock
	if _, err := svc.AdjustStock(ctx, viewer, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 10,
		Reason:        "Unauthorized receive",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer AdjustStock, got %v", err)
	}

	// VOID cannot be created via AdjustStock
	if _, err := svc.AdjustStock(ctx, admin, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeVOID,
		QuantityDelta: -5,
		Reason:        "Bypass attempt",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for VOID via AdjustStock, got %v", err)
	}

	// OUT from 0 stock -> ErrInsufficientStock
	if _, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeOUT,
		QuantityDelta: -1,
		Reason:        "Order #1",
	}); !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("expected ErrInsufficientStock, got %v", err)
	}

	// Receive 20 units
	inRow, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 20,
		Reason:        "PO-100 received",
	})
	if err != nil {
		t.Fatalf("IN movement failed: %v", err)
	}
	if inRow.BalanceAfter != 20 || st.products[1].CurrentQty != 20 {
		t.Fatalf("expected balance 20, got row=%d prod=%d", inRow.BalanceAfter, st.products[1].CurrentQty)
	}

	// Overflow guard: 20 + MaxInt32 must fail with ErrValidation, not wrap to negative
	if _, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: math.MaxInt32,
		Reason:        "Overflow attempt",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation on int32 overflow, got %v", err)
	}
	if st.products[1].CurrentQty != 20 {
		t.Fatalf("product qty changed after overflow rejection: %d", st.products[1].CurrentQty)
	}

	// Staff cannot void movements
	if _, err := svc.VoidMovement(ctx, staff, VoidMovementInput{
		MovementID: inRow.ID,
		Reason:     "Staff void attempt",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for staff VoidMovement, got %v", err)
	}

	// Deduct 15 units -> balance 5
	outRow, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeOUT,
		QuantityDelta: -15,
		Reason:        "Order #2 shipped",
	})
	if err != nil || outRow.BalanceAfter != 5 {
		t.Fatalf("OUT movement failed: err=%v row=%+v", err, outRow)
	}

	// Admin cannot void the original +20 IN while balance is 5 (would result in -15)
	if _, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
		MovementID: inRow.ID,
		Reason:     "Too late to void",
	}); !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("expected ErrInsufficientStock when voiding IN drives balance negative, got %v", err)
	}
	if st.movements[inRow.ID].IsVoided {
		t.Fatalf("original movement must remain unvoided after rollback")
	}

	// Admin voids the -15 OUT -> balance restores to 20
	voidRow, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
		MovementID: outRow.ID,
		Reason:     "Duplicate shipment scan",
	})
	if err != nil {
		t.Fatalf("VoidMovement failed: %v", err)
	}
	if voidRow.MovementType != store.StockMovementsMovementTypeVOID ||
		voidRow.QuantityDelta != 15 ||
		voidRow.BalanceAfter != 20 ||
		!voidRow.VoidedMovementID.Valid ||
		voidRow.VoidedMovementID.Int64 != outRow.ID {
		t.Fatalf("unexpected compensating void row: %+v", voidRow)
	}
	if !st.movements[outRow.ID].IsVoided || st.movements[outRow.ID].QuantityDelta != -15 {
		t.Fatalf("original row must stay intact with IsVoided=true: %+v", st.movements[outRow.ID])
	}

	// Double-voiding -> ErrAlreadyVoided
	if _, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
		MovementID: outRow.ID,
		Reason:     "Second void",
	}); !errors.Is(err, ErrAlreadyVoided) {
		t.Fatalf("expected ErrAlreadyVoided, got %v", err)
	}

	// Voiding a VOID -> ErrCannotVoid
	if _, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
		MovementID: voidRow.ID,
		Reason:     "Void of void",
	}); !errors.Is(err, ErrCannotVoid) {
		t.Fatalf("expected ErrCannotVoid, got %v", err)
	}
}

func TestStockService_ConcurrentDeductionsAndDoubleVoid_Race(t *testing.T) {
	st := newLockingStockStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewStockService(st, st, validator.New(), logger)

	admin := Actor{UserID: 1, Email: "admin@warehouse.local", Role: store.UsersRoleADMIN}
	staff := Actor{UserID: 2, Email: "staff@warehouse.local", Role: store.UsersRoleSTAFF}
	ctx := context.Background()

	// Seed 10 units
	if _, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 10,
		Reason:        "Initial receipt",
	}); err != nil {
		t.Fatalf("seed IN: %v", err)
	}

	// 25 concurrent deductions of 1 unit -> exactly 10 succeed, 15 fail with ErrInsufficientStock
	const workers = 25
	var succeeded atomic.Int32
	var insufficient atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			_, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
				ProductID:     1,
				MovementType:  store.StockMovementsMovementTypeOUT,
				QuantityDelta: -1,
				Reason:        "Concurrent pick",
			})
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ErrInsufficientStock):
				insufficient.Add(1)
			default:
				t.Errorf("unexpected error during concurrent deduction: %v", err)
			}
		}()
	}
	wg.Wait()

	if succeeded.Load() != 10 || insufficient.Load() != 15 {
		t.Fatalf("expected 10 succeeded / 15 insufficient, got %d / %d", succeeded.Load(), insufficient.Load())
	}
	if st.products[1].CurrentQty != 0 {
		t.Fatalf("expected final qty 0, got %d", st.products[1].CurrentQty)
	}

	// Receive 10 units again, then race 10 Admins trying to void the same IN movement
	inRow, err := svc.AdjustStock(ctx, staff, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 10,
		Reason:        "Receipt to void concurrently",
	})
	if err != nil {
		t.Fatalf("second IN failed: %v", err)
	}

	const voidWorkers = 10
	var voidOK atomic.Int32
	var voidDup atomic.Int32
	wg.Add(voidWorkers)
	for range voidWorkers {
		go func() {
			defer wg.Done()
			_, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
				MovementID: inRow.ID,
				Reason:     "Concurrent void",
			})
			switch {
			case err == nil:
				voidOK.Add(1)
			case errors.Is(err, ErrAlreadyVoided):
				voidDup.Add(1)
			default:
				t.Errorf("unexpected error during concurrent void: %v", err)
			}
		}()
	}
	wg.Wait()

	if voidOK.Load() != 1 || voidDup.Load() != 9 {
		t.Fatalf("expected 1 void success / 9 ErrAlreadyVoided, got %d / %d", voidOK.Load(), voidDup.Load())
	}
	if st.products[1].CurrentQty != 0 {
		t.Fatalf("expected final qty 0 after void, got %d", st.products[1].CurrentQty)
	}
}

func TestStockService_ListMovementsDateFilters(t *testing.T) {
	st := newLockingStockStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewStockService(st, st, validator.New(), logger)
	viewer := Actor{UserID: 3, Email: "viewer@warehouse.local", Role: store.UsersRoleVIEWER}
	ctx := context.Background()

	if _, err := svc.ListMovements(ctx, viewer, StockMovementFilter{
		FromDate: "2026-12-26",
		ToDate:   "2026-12-25",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation when from > to, got %v", err)
	}

	if _, err := svc.ListMovements(ctx, viewer, StockMovementFilter{
		FromDate: "2026-12-25",
		ToDate:   "2026-12-25",
	}); err != nil {
		t.Fatalf("valid single-day range failed: %v", err)
	}
	if st.lastFilter.FromCreatedAt.Time.Format(time.RFC3339) != "2026-12-25T00:00:00Z" ||
		st.lastFilter.ToCreatedAt.Time.Format(time.RFC3339) != "2026-12-25T23:59:59Z" {
		t.Fatalf("unexpected UTC day bounds: from=%v to=%v", st.lastFilter.FromCreatedAt.Time, st.lastFilter.ToCreatedAt.Time)
	}
}
