package config

import (
	"fmt"
	"net/url"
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

	AppBaseURL          string        `env:"APP_BASE_URL" envDefault:"http://127.0.0.1:8080"`
	WorkerConcurrency   int           `env:"WORKER_CONCURRENCY" envDefault:"10"`
	ForecastCronSpec    string        `env:"FORECAST_CRON_SPEC" envDefault:"0 2 * * *"`
	ForecastWindowDays  int           `env:"FORECAST_WINDOW_DAYS" envDefault:"30"`
	DeadStockWindowDays int           `env:"DEAD_STOCK_WINDOW_DAYS" envDefault:"90"`
	AlertNotifyMaxAge   time.Duration `env:"ALERT_NOTIFY_MAX_AGE" envDefault:"12h"`
	ExportRetentionTTL  time.Duration `env:"EXPORT_RETENTION_TTL" envDefault:"1h"`

	AlertSMTPHost      string `env:"ALERT_SMTP_HOST" envDefault:""`
	AlertSMTPPort      int    `env:"ALERT_SMTP_PORT" envDefault:"587"`
	AlertSMTPUsername  string `env:"ALERT_SMTP_USERNAME" envDefault:""`
	AlertSMTPPassword  string `env:"ALERT_SMTP_PASSWORD" envDefault:""`
	AlertEmailFrom     string `env:"ALERT_EMAIL_FROM" envDefault:""`
	AlertEmailTo       string `env:"ALERT_EMAIL_TO" envDefault:""`
	AlertWebhookURL    string `env:"ALERT_WEBHOOK_URL" envDefault:""`
	AlertWebhookSecret string `env:"ALERT_WEBHOOK_SECRET" envDefault:""`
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
	if err := validateHTTPURL("APP_BASE_URL", c.AppBaseURL, false); err != nil {
		return err
	}
	if c.WorkerConcurrency <= 0 {
		return fmt.Errorf("WORKER_CONCURRENCY must be positive")
	}
	if strings.TrimSpace(c.ForecastCronSpec) == "" {
		return fmt.Errorf("FORECAST_CRON_SPEC must not be empty")
	}
	if c.ForecastWindowDays <= 0 || c.DeadStockWindowDays <= 0 {
		return fmt.Errorf("forecast and dead-stock windows must be positive")
	}
	if c.AlertNotifyMaxAge <= 0 || c.ExportRetentionTTL <= 0 {
		return fmt.Errorf("worker deadlines and retention TTLs must be positive")
	}
	if strings.TrimSpace(c.AlertSMTPHost) != "" && (c.AlertSMTPPort <= 0 || c.AlertSMTPPort > 65535) {
		return fmt.Errorf("ALERT_SMTP_PORT must be between 1 and 65535 when ALERT_SMTP_HOST is set")
	}
	if err := validateHTTPURL("ALERT_WEBHOOK_URL", c.AlertWebhookURL, true); err != nil {
		return err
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

// AlertEmailRecipients returns parsed non-empty email recipients from ALERT_EMAIL_TO.
func (c Config) AlertEmailRecipients() []string {
	if strings.TrimSpace(c.AlertEmailTo) == "" {
		return nil
	}
	parts := strings.Split(c.AlertEmailTo, ",")
	recipients := make([]string, 0, len(parts))
	for _, part := range parts {
		if addr := strings.TrimSpace(part); addr != "" {
			recipients = append(recipients, addr)
		}
	}
	return recipients
}

func validateHTTPURL(name, raw string, optional bool) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if optional {
			return nil
		}
		return fmt.Errorf("%s must not be empty", name)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s must be a valid http or https URL", name)
	}
	return nil
}
