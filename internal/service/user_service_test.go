package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type fakeResult struct {
	lastID int64
	rows   int64
}

func (r fakeResult) LastInsertId() (int64, error) { return r.lastID, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.rows, nil }

type fakeQuerier struct {
	store.Querier
	mu     sync.Mutex
	nextID int64
	users  map[int64]store.User
}

func newFakeQuerier() *fakeQuerier {
	return &fakeQuerier{
		nextID: 1,
		users:  make(map[int64]store.User),
	}
}

func (f *fakeQuerier) CreateUser(_ context.Context, arg store.CreateUserParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextID
	f.nextID++
	f.users[id] = store.User{
		ID:           id,
		Email:        arg.Email,
		PasswordHash: arg.PasswordHash,
		Role:         arg.Role,
		IsActive:     arg.IsActive,
		CreatedAt:    time.Now().UTC(),
	}
	return fakeResult{lastID: id, rows: 1}, nil
}

func (f *fakeQuerier) GetUserByID(_ context.Context, id int64) (store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return store.User{}, sql.ErrNoRows
	}
	return u, nil
}

func (f *fakeQuerier) GetUserByIDForUpdate(ctx context.Context, id int64) (store.User, error) {
	return f.GetUserByID(ctx, id)
}

func (f *fakeQuerier) LockActiveAdminIDs(_ context.Context) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []int64
	for _, u := range f.users {
		if u.Role == store.UsersRoleADMIN && u.IsActive {
			ids = append(ids, u.ID)
		}
	}
	return ids, nil
}

func (f *fakeQuerier) UpdateUserRoleAndStatus(_ context.Context, arg store.UpdateUserRoleAndStatusParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	u.Role = arg.Role
	u.IsActive = arg.IsActive
	f.users[arg.ID] = u
	return fakeResult{rows: 1}, nil
}

func (f *fakeQuerier) UpdateUserPasswordHash(_ context.Context, arg store.UpdateUserPasswordHashParams) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[arg.ID]
	if !ok {
		return fakeResult{}, sql.ErrNoRows
	}
	u.PasswordHash = arg.PasswordHash
	f.users[arg.ID] = u
	return fakeResult{rows: 1}, nil
}

type fakeTxRunner struct {
	q store.Querier
}

func (r fakeTxRunner) WithTx(_ context.Context, fn TxFunc) error {
	return fn(r.q)
}

type fakeSessions struct {
	mu      sync.Mutex
	revoked []int64
}

func (f *fakeSessions) Create(context.Context, int64, string, store.UsersRole) (string, error) {
	return "tok", nil
}
func (f *fakeSessions) Get(context.Context, string) (Session, error) {
	return Session{}, ErrUnauthorized
}
func (f *fakeSessions) GetAndTouch(context.Context, string) (Session, error) {
	return Session{}, ErrUnauthorized
}
func (f *fakeSessions) Delete(context.Context, string) error { return nil }
func (f *fakeSessions) RevokeUserSessions(_ context.Context, userID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, userID)
	return nil
}

func TestUserService_RBACAndInvariants(t *testing.T) {
	q := newFakeQuerier()
	sessions := &fakeSessions{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewUserService(q, fakeTxRunner{q: q}, sessions, validator.New(), logger)

	admin := Actor{UserID: 1, Email: "admin@warehouse.local", Role: store.UsersRoleADMIN}
	staff := Actor{UserID: 2, Email: "staff@warehouse.local", Role: store.UsersRoleSTAFF}

	// Seed admin #1 directly in fake store
	_, _ = q.CreateUser(context.Background(), store.CreateUserParams{
		Email:        "admin@warehouse.local",
		PasswordHash: "hash",
		Role:         store.UsersRoleADMIN,
		IsActive:     true,
	})

	// Layer 2 RBAC: non-admin cannot create users
	if _, err := svc.CreateUser(context.Background(), staff, CreateUserInput{
		Email:    "viewer@warehouse.local",
		Password: "VeryStrongPassword123!",
		Role:     store.UsersRoleVIEWER,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for staff creating user, got %v", err)
	}

	// Admin creates staff user
	created, err := svc.CreateUser(context.Background(), admin, CreateUserInput{
		Email:    "staff@warehouse.local",
		Password: "VeryStrongPassword123!",
		Role:     store.UsersRoleSTAFF,
	})
	if err != nil {
		t.Fatalf("CreateUser error: %v", err)
	}

	// Admin cannot deactivate self
	if _, err := svc.UpdateUserRoleAndStatus(context.Background(), admin, UpdateUserRoleStatusInput{
		UserID:   1,
		Role:     store.UsersRoleADMIN,
		IsActive: false,
	}); !errors.Is(err, ErrSelfDeactivate) {
		t.Fatalf("expected ErrSelfDeactivate, got %v", err)
	}

	// Admin cannot demote the last active admin
	if _, err := svc.UpdateUserRoleAndStatus(context.Background(), admin, UpdateUserRoleStatusInput{
		UserID:   1,
		Role:     store.UsersRoleSTAFF,
		IsActive: true,
	}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin, got %v", err)
	}

	// Updating staff role revokes their Valkey sessions
	if _, err := svc.UpdateUserRoleAndStatus(context.Background(), admin, UpdateUserRoleStatusInput{
		UserID:   created.ID,
		Role:     store.UsersRoleVIEWER,
		IsActive: true,
	}); err != nil {
		t.Fatalf("UpdateUserRoleAndStatus error: %v", err)
	}

	// Resetting password revokes sessions as well
	if err := svc.ResetUserPassword(context.Background(), admin, ResetUserPasswordInput{
		UserID:      created.ID,
		NewPassword: "BrandNewPassword1234!",
	}); err != nil {
		t.Fatalf("ResetUserPassword error: %v", err)
	}

	if len(sessions.revoked) != 2 {
		t.Fatalf("expected 2 session revocations (role update + password reset), got %d", len(sessions.revoked))
	}
}
