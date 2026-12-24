package service

import (
	"context"
	"errors"
	"testing"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash1, err := HashPassword("CorrectHorseBatteryStaple!")
	if err != nil {
		t.Fatalf("HashPassword error: %v", err)
	}
	hash2, err := HashPassword("CorrectHorseBatteryStaple!")
	if err != nil {
		t.Fatalf("HashPassword second call error: %v", err)
	}
	if hash1 == hash2 {
		t.Fatal("expected unique per-user 16-byte random salt producing distinct hashes")
	}

	ok, err := VerifyPassword("CorrectHorseBatteryStaple!", hash1)
	if err != nil || !ok {
		t.Fatalf("expected valid password to verify, got ok=%v err=%v", ok, err)
	}

	ok, err = VerifyPassword("WrongPassword!", hash1)
	if err != nil {
		t.Fatalf("unexpected error on mismatch: %v", err)
	}
	if ok {
		t.Fatal("expected wrong password not to verify")
	}

	if _, err := VerifyPassword("pw", "$bcrypt$invalid"); err == nil {
		t.Fatal("expected error for malformed hash format")
	}

	DummyVerify("nobody")
}

func TestRequireRole(t *testing.T) {
	admin := Actor{UserID: 1, Email: "admin@local", Role: store.UsersRoleADMIN}
	staff := Actor{UserID: 2, Email: "staff@local", Role: store.UsersRoleSTAFF}
	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}

	if err := RequireRole(admin, store.UsersRoleADMIN); err != nil {
		t.Fatalf("admin should be permitted: %v", err)
	}
	if err := RequireRole(staff, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		t.Fatalf("staff should be permitted: %v", err)
	}
	if err := RequireRole(viewer, store.UsersRoleADMIN, store.UsersRoleSTAFF); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer, got %v", err)
	}
	if err := RequireRole(Actor{}, store.UsersRoleVIEWER); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for zero actor, got %v", err)
	}

	ctx := ContextWithActor(context.Background(), staff)
	got, ok := ActorFromContext(ctx)
	if !ok || got.UserID != staff.UserID || got.Role != store.UsersRoleSTAFF {
		t.Fatalf("unexpected actor from context: %+v ok=%v", got, ok)
	}
}
