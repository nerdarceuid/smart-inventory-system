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

// AuthService handles login, logout, session authentication, and admin bootstrap seeding.
type AuthService struct {
	queries  store.Querier
	sessions SessionManager
	validate *validator.Validate
	logger   *slog.Logger
}

// NewAuthService constructs an AuthService.
func NewAuthService(queries store.Querier, sessions SessionManager, validate *validator.Validate, logger *slog.Logger) *AuthService {
	return &AuthService{
		queries:  queries,
		sessions: sessions,
		validate: validate,
		logger:   logger,
	}
}

// Login authenticates credentials, rotates any existing session, and returns a new opaque token.
func (s *AuthService) Login(ctx context.Context, email, password, previousToken string) (Actor, string, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" || len(normEmail) > 255 || password == "" {
		return Actor{}, "", ErrUnauthorized
	}
	if len(password) > maxPasswordBytes {
		DummyVerify("oversized-password-guard")
		return Actor{}, "", ErrUnauthorized
	}

	user, err := s.queries.GetUserByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			DummyVerify(password)
			return Actor{}, "", ErrUnauthorized
		}
		return Actor{}, "", fmt.Errorf("lookup user by email: %w", err)
	}

	ok, err := VerifyPassword(password, user.PasswordHash)
	if err != nil {
		s.logger.Warn("password hash verification error", slog.Int64("user_id", user.ID), slog.Any("error", err))
		return Actor{}, "", ErrUnauthorized
	}
	if !ok {
		return Actor{}, "", ErrUnauthorized
	}
	if !user.IsActive {
		s.logger.Warn("inactive user login attempt", slog.Int64("user_id", user.ID))
		return Actor{}, "", ErrUnauthorized
	}

	// Always invalidate any pre-existing session before issuing a fresh token (session fixation protection).
	if previousToken != "" {
		if delErr := s.sessions.Delete(ctx, previousToken); delErr != nil {
			s.logger.Warn("delete previous session during rotation", slog.Any("error", delErr))
		}
	}

	token, err := s.sessions.Create(ctx, user.ID, user.Email, user.Role)
	if err != nil {
		return Actor{}, "", fmt.Errorf("create session: %w", err)
	}

	actor := Actor{
		UserID: user.ID,
		Email:  user.Email,
		Role:   user.Role,
	}
	return actor, token, nil
}

// Logout terminates the current session in Valkey.
func (s *AuthService) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	if err := s.sessions.Delete(ctx, rawToken); err != nil {
		return fmt.Errorf("delete session on logout: %w", err)
	}
	return nil
}

// AuthenticateSession validates the session token in Valkey, touches the sliding TTL,
// and confirms the user remains active in MySQL.
func (s *AuthService) AuthenticateSession(ctx context.Context, rawToken string) (Actor, error) {
	sess, err := s.sessions.GetAndTouch(ctx, rawToken)
	if err != nil {
		return Actor{}, err
	}
	return s.verifyActiveUser(ctx, rawToken, sess)
}

// VerifySessionActive checks whether a session is still valid without refreshing its idle TTL.
// Used by long-lived SSE streams so idle tabs still expire after SessionIdleTTL while revoked users disconnect promptly.
func (s *AuthService) VerifySessionActive(ctx context.Context, rawToken string) (Actor, error) {
	sess, err := s.sessions.Get(ctx, rawToken)
	if err != nil {
		return Actor{}, err
	}
	return s.verifyActiveUser(ctx, rawToken, sess)
}

func (s *AuthService) verifyActiveUser(ctx context.Context, rawToken string, sess Session) (Actor, error) {
	user, err := s.queries.GetUserByID(ctx, sess.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = s.sessions.Delete(ctx, rawToken)
			return Actor{}, ErrUnauthorized
		}
		return Actor{}, fmt.Errorf("verify session user %d: %w", sess.UserID, err)
	}

	if !user.IsActive || user.Role != sess.Role {
		if revErr := s.sessions.RevokeUserSessions(ctx, user.ID); revErr != nil {
			s.logger.Warn("revoke stale sessions", slog.Int64("user_id", user.ID), slog.Any("error", revErr))
		}
		return Actor{}, ErrUnauthorized
	}

	return Actor{
		UserID: user.ID,
		Email:  user.Email,
		Role:   user.Role,
	}, nil
}

type seedAdminInput struct {
	Email    string `validate:"required,email,max=255"`
	Password string `validate:"required,min=12,max=128"`
}

// SeedAdmin idempotently creates an initial ADMIN account when no user with that email exists.
func (s *AuthService) SeedAdmin(ctx context.Context, email, password string) (bool, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if err := s.validate.Struct(seedAdminInput{Email: normEmail, Password: password}); err != nil {
		return false, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	_, err := s.queries.GetUserByEmail(ctx, normEmail)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check existing admin user: %w", err)
	}

	hash, err := HashPassword(password)
	if err != nil {
		return false, fmt.Errorf("hash seed admin password: %w", err)
	}

	if _, err := s.queries.CreateUser(ctx, store.CreateUserParams{
		Email:        normEmail,
		PasswordHash: hash,
		Role:         store.UsersRoleADMIN,
		IsActive:     true,
	}); err != nil {
		return false, fmt.Errorf("insert seed admin user: %w", err)
	}

	return true, nil
}
