package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type actorCtxKey struct{}

// Actor represents the authenticated user performing a request or service call.
type Actor struct {
	UserID int64
	Email  string
	Role   store.UsersRole
}

// ContextWithActor returns a copy of ctx carrying the authenticated Actor.
func ContextWithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorCtxKey{}, actor)
}

// ActorFromContext extracts the authenticated Actor from ctx if present.
func ActorFromContext(ctx context.Context) (Actor, bool) {
	actor, ok := ctx.Value(actorCtxKey{}).(Actor)
	return actor, ok && actor.UserID > 0
}

// RequireRole verifies that actor holds one of the allowed RBAC roles.
func RequireRole(actor Actor, allowed ...store.UsersRole) error {
	if actor.UserID <= 0 {
		return ErrUnauthorized
	}
	if !slices.Contains(allowed, actor.Role) {
		return fmt.Errorf("role %s not permitted: %w", actor.Role, ErrForbidden)
	}
	return nil
}

// IsValidRole reports whether role is a supported RBAC role.
func IsValidRole(role store.UsersRole) bool {
	switch role {
	case store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER:
		return true
	default:
		return false
	}
}
