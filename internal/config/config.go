package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-sql-driver/mysql"
)

// Config holds typed application settings loaded from environment variables.
type Config struct {
	AppEnv            string `env:"APP_ENV" envDefault:"development"`
	HTTPAddr          string `env:"HTTP_ADDR" envDefault:"127.0.0.1:8080"`
	LogLevel          string `env:"LOG_LEVEL" envDefault:"info"`
	CookieSecure      bool   `env:"COOKIE_SECURE" envDefault:"false"`
	TrustProxyHeaders bool   `env:"TRUST_PROXY_HEADERS" envDefault:"false"`

	MySQLHost     string `env:"MYSQL_HOST" envDefault:"127.0.0.1"`
	MySQLPort     int    `env:"MYSQL_PORT" envDefault:"3306"`
	MySQLDatabase string `env:"MYSQL_DATABASE" envDefault:"smart_inventory"`
	MySQLUser     string `env:"MYSQL_USER" envDefault:"inv_app"`
	MySQLPassword string `env:"MYSQL_PASSWORD" envDefault:"devpass"`

	ValkeyAddr     string `env:"VALKEY_ADDR" envDefault:"127.0.0.1:6379"`
	ValkeyPassword string `env:"VALKEY_PASSWORD" envDefault:"valkeydevpass"`
	ValkeyDB       int    `env:"VALKEY_DB" envDefault:"0"`

	SessionIdleTTL time.Duration `env:"SESSION_IDLE_TTL" envDefault:"45m"`
	SessionMaxTTL  time.Duration `env:"SESSION_MAX_TTL" envDefault:"168h"`
	CSRFAuthKey    string        `env:"CSRF_AUTH_KEY" envDefault:"dev-only-32-byte-csrf-key-change-me"`
}

// Load parses configuration from environment variables and validates invariants.
func Load() (Config, error) {
	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("parse environment config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate config: %w", err)
	}
	return cfg, nil
}

// Validate checks configuration invariants across environments.
func (c Config) Validate() error {
	if strings.TrimSpace(c.HTTPAddr) == "" {
		return fmt.Errorf("HTTP_ADDR must not be empty")
	}
	if strings.TrimSpace(c.MySQLHost) == "" || c.MySQLPort <= 0 || strings.TrimSpace(c.MySQLDatabase) == "" || strings.TrimSpace(c.MySQLUser) == "" {
		return fmt.Errorf("mysql connection settings must be configured")
	}
	if strings.TrimSpace(c.ValkeyAddr) == "" {
		return fmt.Errorf("VALKEY_ADDR must not be empty")
	}
	if c.SessionIdleTTL <= 0 || c.SessionMaxTTL <= 0 {
		return fmt.Errorf("session TTLs must be positive")
	}
	if c.SessionIdleTTL > c.SessionMaxTTL {
		return fmt.Errorf("SESSION_IDLE_TTL (%s) must not exceed SESSION_MAX_TTL (%s)", c.SessionIdleTTL, c.SessionMaxTTL)
	}
	if len(c.CSRFAuthKey) < 32 {
		return fmt.Errorf("CSRF_AUTH_KEY must be at least 32 bytes")
	}
	if !c.IsDev() {
		if !c.CookieSecure {
			return fmt.Errorf("COOKIE_SECURE must be true outside development")
		}
		if c.CSRFAuthKey == "dev-only-32-byte-csrf-key-change-me" {
			return fmt.Errorf("CSRF_AUTH_KEY must be changed from the development default")
		}
	}
	return nil
}

// IsDev reports whether the application is running in development mode.
func (c Config) IsDev() bool {
	return strings.EqualFold(strings.TrimSpace(c.AppEnv), "development")
}

// MySQLDSN builds a formatted DSN for go-sql-driver/mysql with UTC timestamps and strict timeouts.
func (c Config) MySQLDSN() string {
	mc := mysql.NewConfig()
	mc.User = c.MySQLUser
	mc.Passwd = c.MySQLPassword
	mc.Net = "tcp"
	mc.Addr = fmt.Sprintf("%s:%d", c.MySQLHost, c.MySQLPort)
	mc.DBName = c.MySQLDatabase
	mc.Collation = "utf8mb4_unicode_ci"
	mc.Loc = time.UTC
	mc.ParseTime = true
	mc.AllowNativePasswords = true
	mc.Timeout = 5 * time.Second
	mc.ReadTimeout = 10 * time.Second
	mc.WriteTimeout = 10 * time.Second
	return mc.FormatDSN()
}
