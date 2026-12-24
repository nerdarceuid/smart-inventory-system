package config

import (
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if !cfg.IsDev() {
		t.Fatalf("expected IsDev()=true for default APP_ENV=%q", cfg.AppEnv)
	}
	if cfg.HTTPAddr != "127.0.0.1:8080" {
		t.Fatalf("unexpected HTTPAddr: %q", cfg.HTTPAddr)
	}
	if cfg.SessionIdleTTL != 45*time.Minute {
		t.Fatalf("unexpected SessionIdleTTL: %s", cfg.SessionIdleTTL)
	}

	parsed, err := mysql.ParseDSN(cfg.MySQLDSN())
	if err != nil {
		t.Fatalf("mysql.ParseDSN() unexpected error: %v", err)
	}
	if !parsed.ParseTime {
		t.Fatalf("expected ParseTime=true in DSN")
	}
	if parsed.Loc != time.UTC {
		t.Fatalf("expected Loc=UTC in DSN, got %v", parsed.Loc)
	}
	if parsed.Collation != "utf8mb4_unicode_ci" {
		t.Fatalf("expected collation utf8mb4_unicode_ci, got %q", parsed.Collation)
	}
}

func TestValidateProductionGuards(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("COOKIE_SECURE", "false")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when COOKIE_SECURE=false in production")
	}

	t.Setenv("COOKIE_SECURE", "true")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when default CSRF_AUTH_KEY is used in production")
	}

	t.Setenv("CSRF_AUTH_KEY", "prod-secret-key-at-least-32-bytes-long!")
	if _, err := Load(); err != nil {
		t.Fatalf("expected valid production config, got error: %v", err)
	}
}
