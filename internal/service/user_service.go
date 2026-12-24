package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/go-sql-driver/mysql"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// CreateUserInput defines validated parameters for creating a new user.
type CreateUserInput struct {
	Email    string          `validate:"required,email,max=255"`
	Password string          `validate:"required,min=12,max=128"`
	Role     store.UsersRole `validate:"required,oneof=ADMIN STAFF VIEWER"`
}

// UpdateUserRoleStatusInput defines validated parameters for updating a user's role or active state.
type UpdateUserRoleStatusInput struct {
	UserID   int64           `validate:"required,gt=0"`
	Role     store.UsersRole `validate:"required,oneof=ADMIN STAFF VIEWER"`
	IsActive bool
}

// ResetUserPasswordInput defines validated parameters for an Admin password reset.
type ResetUserPasswordInput struct {
	UserID      int64  `validate:"required,gt=0"`
	NewPassword string `validate:"required,min=12,max=128"`
}

// UserService implements Admin-only user management with RBAC and last-admin invariants.
type UserService struct {
	queries  store.Querier
	tx       TxRunner
	sessions SessionManager
	validate *validator.Validate
	logger   *slog.Logger
}

// NewUserService constructs a UserService.
func NewUserService(queries store.Querier, tx TxRunner, sessions SessionManager, validate *validator.Validate, logger *slog.Logger) *UserService {
	return &UserService{
		queries:  queries,
		tx:       tx,
		sessions: sessions,
		validate: validate,
		logger:   logger,
	}
}

// ListUsers returns paginated user summaries (excluding password hashes).
func (s *UserService) ListUsers(ctx context.Context, actor Actor, limit, offset int32) ([]store.ListUsersRow, int64, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN); err != nil {
		return nil, 0, err
	}

	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	users, err := s.queries.ListUsers(ctx, store.ListUsersParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	total, err := s.queries.CountUsers(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}
	return users, total, nil
}

// CreateUser validates input, hashes the password with Argon2id, and creates a new account.
func (s *UserService) CreateUser(ctx context.Context, actor Actor, input CreateUserInput) (store.ListUsersRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN); err != nil {
		return store.ListUsersRow{}, err
	}

	input.Email = strings.ToLower(strings.TrimSpace(input.Email))
	if err := s.validate.Struct(input); err != nil {
		return store.ListUsersRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	hash, err := HashPassword(input.Password)
	if err != nil {
		return store.ListUsersRow{}, fmt.Errorf("hash user password: %w", err)
	}

	res, err := s.queries.CreateUser(ctx, store.CreateUserParams{
		Email:        input.Email,
		PasswordHash: hash,
		Role:         input.Role,
		IsActive:     true,
	})
	if err != nil {
		if isDuplicateKeyError(err) {
			return store.ListUsersRow{}, fmt.Errorf("email already exists: %w", ErrConflict)
		}
		return store.ListUsersRow{}, fmt.Errorf("create user: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return store.ListUsersRow{}, fmt.Errorf("get created user id: %w", err)
	}

	created, err := s.queries.GetUserByID(ctx, id)
	if err != nil {
		return store.ListUsersRow{}, fmt.Errorf("fetch created user %d: %w", id, err)
	}

	s.logger.Info("admin created user",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("target_user_id", created.ID),
		slog.String("role", string(created.Role)),
	)

	return toUserSummary(created), nil
}

// UpdateUserRoleAndStatus updates a user's RBAC role and active state inside a transaction,
// guarding against self-deactivation and removing the last active Admin, and revokes sessions if changed.
func (s *UserService) UpdateUserRoleAndStatus(ctx context.Context, actor Actor, input UpdateUserRoleStatusInput) (store.ListUsersRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN); err != nil {
		return store.ListUsersRow{}, err
	}
	if err := s.validate.Struct(input); err != nil {
		return store.ListUsersRow{}, fmt.Errorf("%w: %w", ErrValidation, err)
	}
	if input.UserID == actor.UserID && !input.IsActive {
		return store.ListUsersRow{}, ErrSelfDeactivate
	}

	var updated store.User
	var shouldRevoke bool

	err := s.tx.WithTx(ctx, func(q store.Querier) error {
		target, err := q.GetUserByIDForUpdate(ctx, input.UserID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock target user %d: %w", input.UserID, err)
		}

		removingAdmin := target.Role == store.UsersRoleADMIN && target.IsActive &&
			(input.Role != store.UsersRoleADMIN || !input.IsActive)
		if removingAdmin {
			adminIDs, err := q.LockActiveAdminIDs(ctx)
			if err != nil {
				return fmt.Errorf("lock active admins: %w", err)
			}
			if len(adminIDs) <= 1 {
				return ErrLastAdmin
			}
		}

		if _, err := q.UpdateUserRoleAndStatus(ctx, store.UpdateUserRoleAndStatusParams{
			Role:     input.Role,
			IsActive: input.IsActive,
			ID:       input.UserID,
		}); err != nil {
			return fmt.Errorf("update user %d role and status: %w", input.UserID, err)
		}

		shouldRevoke = target.Role != input.Role || target.IsActive != input.IsActive
		updated, err = q.GetUserByID(ctx, input.UserID)
		if err != nil {
			return fmt.Errorf("reload updated user %d: %w", input.UserID, err)
		}
		return nil
	})
	if err != nil {
		return store.ListUsersRow{}, err
	}

	if shouldRevoke {
		if revErr := s.sessions.RevokeUserSessions(ctx, input.UserID); revErr != nil {
			s.logger.Warn("revoke sessions after role/status update", slog.Int64("user_id", input.UserID), slog.Any("error", revErr))
		}
	}

	s.logger.Info("admin updated user role/status",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("target_user_id", updated.ID),
		slog.String("role", string(updated.Role)),
		slog.Bool("is_active", updated.IsActive),
	)

	return toUserSummary(updated), nil
}

// ResetUserPassword sets a new Argon2id password hash for targetUserID and revokes existing sessions.
func (s *UserService) ResetUserPassword(ctx context.Context, actor Actor, input ResetUserPasswordInput) error {
	if err := RequireRole(actor, store.UsersRoleADMIN); err != nil {
		return err
	}
	if err := s.validate.Struct(input); err != nil {
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}

	if _, err := s.queries.GetUserByID(ctx, input.UserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("lookup user %d: %w", input.UserID, err)
	}

	hash, err := HashPassword(input.NewPassword)
	if err != nil {
		return fmt.Errorf("hash replacement password: %w", err)
	}

	if _, err := s.queries.UpdateUserPasswordHash(ctx, store.UpdateUserPasswordHashParams{
		PasswordHash: hash,
		ID:           input.UserID,
	}); err != nil {
		return fmt.Errorf("update user %d password hash: %w", input.UserID, err)
	}

	if revErr := s.sessions.RevokeUserSessions(ctx, input.UserID); revErr != nil {
		s.logger.Warn("revoke sessions after password reset", slog.Int64("user_id", input.UserID), slog.Any("error", revErr))
	}

	s.logger.Info("admin reset user password",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("target_user_id", input.UserID),
	)
	return nil
}

func toUserSummary(u store.User) store.ListUsersRow {
	return store.ListUsersRow{
		ID:        u.ID,
		Email:     u.Email,
		Role:      u.Role,
		IsActive:  u.IsActive,
		CreatedAt: u.CreatedAt,
	}
}

func isDuplicateKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}
