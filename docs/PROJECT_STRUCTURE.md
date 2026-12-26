# Project Structure — Smart Inventory System

This document explains the purpose of every directory and tracked file in the repository.

---

## Root Directory

| File | Purpose |
|---|---|
| [AGENT.md](../AGENT.md) | Architectural guardrails, domain/security rules, coding workflow, and phase completion tracker. |
| [Caddyfile](../Caddyfile) | Production LAN reverse proxy configuration (`tls internal` local HTTPS, unbuffered `/events` SSE, HSTS, compression). |
| [docker-compose.yml](../docker-compose.yml) | Local/LAN container orchestration for MySQL 8.4 and Valkey 8 bound to `127.0.0.1` on an internal network. |
| [go.mod](../go.mod) / [go.sum](../go.sum) | Go module manifest and cryptographic checksum lockfile. |
| [sqlc.yaml](../sqlc.yaml) | `sqlc` configuration mapping `sql/migrations/` + `sql/queries/` to `internal/store/`. |
| [.air.toml](../.air.toml) | `air` hot-reload configuration for local `cmd/server` development. |
| [.env.example](../.env.example) | Template environment variables for database, Valkey, sessions, CSRF, worker, and optional alert channels. |
| [.gitignore](../.gitignore) | Excludes `.env` secrets, build binaries, logs, generated `*_templ.go`, and compiled `static/css/app.css`. |
| [.golangci.yml](../.golangci.yml) | `golangci-lint` v2 linter and formatter rules (enforcing `slog`, error checks, and import grouping). |
| [.vscode/](../.vscode/) | Recommended editor extensions (`extensions.json`) and Go/templ workspace settings (`settings.json`). |

---

## `cmd/` — Application Entrypoints

| File | Purpose |
|---|---|
| [cmd/server/main.go](../cmd/server/main.go) | Main HTTP server entrypoint: loads config, opens MySQL/Valkey pools, runs Valkey Pub/Sub event bus, wires services/handlers/router, handles `--seed-admin`, and shuts down gracefully. |
| [cmd/worker/main.go](../cmd/worker/main.go) | Asynq background worker & cron scheduler entrypoint: runs nightly burn-rate forecasting, alert notifications, and CSV/PDF export jobs, plus `--run-forecast-now` one-shot CLI flag. |

---

## `internal/` — Private Application Packages

### `internal/config/`
| File | Purpose |
|---|---|
| [config.go](../internal/config/config.go) | Typed environment configuration (`caarlos0/env/v11`), UTC MySQL DSN builder, and production safety validation. |
| [config_test.go](../internal/config/config_test.go) | Unit tests for config defaults, DSN formatting, production guards, and alert recipient parsing. |

### `internal/platform/`
| File | Purpose |
|---|---|
| [logger.go](../internal/platform/logger.go) | Structured `log/slog` setup (text in development, JSON in production). |
| [mysql.go](../internal/platform/mysql.go) | MySQL 8 `database/sql` pool initialization and startup ping. |
| [valkey.go](../internal/platform/valkey.go) | Valkey (`go-redis/v9`) client initialization and startup ping. |

### `internal/middleware/`
| File | Purpose |
|---|---|
| [auth.go](../internal/middleware/auth.go) | Session cookie management (`inv_session`), `RequireAuth` session verification, and `RequireRole` Chi RBAC guard. |
| [csrf.go](../internal/middleware/csrf.go) | HMAC-SHA256 signed double-submit CSRF protection (`inv_csrf` cookie + `X-CSRF-Token` / `_csrf`) and 1 MiB body limit. |
| [logging.go](../internal/middleware/logging.go) | `RequestID` (`UUID`), panic `Recoverer`, and structured HTTP `RequestLogger`. |
| [ratelimit.go](../internal/middleware/ratelimit.go) | Valkey sliding-window rate limiters for `/login` (`LoginRateLimiter`) and report exports (`ExportRateLimiter`). |
| [security_headers.go](../internal/middleware/security_headers.go) | Enforces strict `Content-Security-Policy` (`default-src 'self'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy`, and `Permissions-Policy`. |
| [logging_test.go](../internal/middleware/logging_test.go) | Unit tests for request IDs and panic recovery middleware. |
| [security_test.go](../internal/middleware/security_test.go) | Unit tests for auth, RBAC, CSRF, and proxy-header IP extraction. |

### `internal/handler/`
HTTP parsing, `HX-Request` dual-rendering, and `.templ` response rendering (zero SQL or business logic):

| File | Purpose |
|---|---|
| [router.go](../internal/handler/router.go) | Central Chi router wiring middleware, `/health`, `/static/*`, auth routes, RBAC route groups, SSE, and exports. |
| [render.go](../internal/handler/render.go) | `IsHTMX`, `RenderPage` (full layout vs. partial), `RenderPartial`, and `RenderOOBToast` helpers. |
| [helpers.go](../internal/handler/helpers.go) | Shared form/query integer parsers, RBAC edit check, and service-error-to-HTTP/toast mapping. |
| [health.go](../internal/handler/health.go) | `/health` JSON probe checking MySQL and Valkey connectivity (`200` / `503`). |
| [home.go](../internal/handler/home.go) | `/` Warehouse Overview KPI dashboard and `/status` infrastructure card partial. |
| [auth.go](../internal/handler/auth.go) | `/login` and `/logout` handlers with login rate limiting and session cookie rotation. |
| [users.go](../internal/handler/users.go) | Admin-only `/users` CRUD, role/status updates, and password reset handlers. |
| [products.go](../internal/handler/products.go) | `/products` workspace, SKU create/update handlers, and `/scanner/lookup` barcode lookup endpoint. |
| [suppliers.go](../internal/handler/suppliers.go) | `/suppliers` catalog listing, create, and update handlers. |
| [locations.go](../internal/handler/locations.go) | `/locations` warehouse bin/zone listing, create, and update handlers. |
| [stock.go](../internal/handler/stock.go) | `/ledger` audit trail, `/products/{id}/stock` atomic adjustments, and Admin-only `/ledger/{id}/void`. |
| [alerts.go](../internal/handler/alerts.go) | `/alerts` workspace and `/alerts/{id}/acknowledge`, `/alerts/{id}/resolve` transitions. |
| [events.go](../internal/handler/events.go) | Authenticated `/events` SSE stream pushing `alert-badge`, `product-row-<id>`, `ledger-updated`, and `alerts-updated`. |
| [exports.go](../internal/handler/exports.go) | `/ledger/export`, `/exports/{id}`, and `/exports/{id}/download` background CSV/PDF export endpoints. |
| `*_test.go` | Handler tests ([health_test.go](../internal/handler/health_test.go), [master_data_test.go](../internal/handler/master_data_test.go), [stock_test.go](../internal/handler/stock_test.go), [events_test.go](../internal/handler/events_test.go), [exports_test.go](../internal/handler/exports_test.go), [phase8_handler_test.go](../internal/handler/phase8_handler_test.go)). |

### `internal/service/`
Business logic, MySQL transaction boundaries, RBAC enforcement, forecasting math, and async orchestration:

| File | Purpose |
|---|---|
| [errors.go](../internal/service/errors.go) | Domain sentinel errors (`ErrUnauthorized`, `ErrForbidden`, `ErrNotFound`, `ErrInsufficientStock`, etc.) and MySQL error helpers. |
| [rbac.go](../internal/service/rbac.go) | `Actor` context helpers and Layer 2 `RequireRole` enforcement. |
| [tx.go](../internal/service/tx.go) | `TxRunner` / `SQLTxRunner` abstraction for `database/sql` transactions with `sqlc`. |
| [password.go](../internal/service/password.go) | Argon2id password hashing, constant-time verification, `DummyVerify`, and PHC/length DoS bounds. |
| [session.go](../internal/service/session.go) | Valkey opaque session store (`SHA-256` token keys, idle/max TTL, per-user revocation index). |
| [auth_service.go](../internal/service/auth_service.go) | Login, logout, session verification, and `--seed-admin` bootstrap logic. |
| [user_service.go](../internal/service/user_service.go) | Admin user management with `FOR UPDATE` last-admin and self-deactivation guards. |
| [supplier_service.go](../internal/service/supplier_service.go) | Supplier validation, RBAC, and CRUD service. |
| [location_service.go](../internal/service/location_service.go) | Warehouse location validation, RBAC, and CRUD service. |
| [product_service.go](../internal/service/product_service.go) | Product catalog CRUD, safe `switch` sorting, `LIKE` escaping, exact SKU lookup, and SSE publishing. |
| [stock_service.go](../internal/service/stock_service.go) | Row-locked (`FOR UPDATE`) atomic `IN`/`OUT`/`ADJUSTMENT` mutations and Admin-only compensating `VOID` reversals. |
| [event_bus.go](../internal/service/event_bus.go) | Valkey Pub/Sub (`inventory:updates`, `inventory:alerts`) fan-out broker for SSE subscribers. |
| [forecast_service.go](../internal/service/forecast_service.go) | 30-day burn-rate math, `LOW_STOCK`/`PROJECTED_STOCKOUT`/`DEAD_STOCK` evaluation, `OPEN` alert deduplication, and deadline-bounded notification enqueueing. |
| [notification_service.go](../internal/service/notification_service.go) | Minimal alert delivery over optional SMTP (`STARTTLS`/TLS) and HMAC-signed webhooks (with redirect protection). |
| [export_service.go](../internal/service/export_service.go) | Background CSV/PDF audit ledger export orchestration, ownership RBAC, and CSV formula sanitization. |
| [pdf_report.go](../internal/service/pdf_report.go) | Zero-dependency pure-Go multi-page PDF 1.4 tabular report generator. |
| [alert_service.go](../internal/service/alert_service.go) | Alert listing, status counts, and `AcknowledgeAlert` / `ResolveAlert` transitions with SSE updates. |
| [dashboard_service.go](../internal/service/dashboard_service.go) | Aggregates KPIs, burn-rate watchlist, open alerts, and recent movements for the Overview dashboard. |
| `*_test.go` | Service unit and `-race` concurrency tests ([auth_test.go](../internal/service/auth_test.go), [user_service_test.go](../internal/service/user_service_test.go), [master_data_test.go](../internal/service/master_data_test.go), [stock_service_test.go](../internal/service/stock_service_test.go), [event_bus_test.go](../internal/service/event_bus_test.go), [forecast_service_test.go](../internal/service/forecast_service_test.go), [notification_service_test.go](../internal/service/notification_service_test.go), [export_service_test.go](../internal/service/export_service_test.go), [phase8_service_test.go](../internal/service/phase8_service_test.go)). |

### `internal/store/`
Auto-generated by `sqlc generate` (do not edit manually):

| File | Purpose |
|---|---|
| [db.go](../internal/store/db.go), [models.go](../internal/store/models.go), [querier.go](../internal/store/querier.go) | Generated `DBTX`, `Queries`, `WithTx`, table structs, enums, and `Querier` interface. |
| `*.sql.go` | Type-safe Go query methods for `alerts`, `locations`, `products`, `stock_movements`, `suppliers`, and `users`. |

### `internal/worker/`
| File | Purpose |
|---|---|
| [tasks.go](../internal/worker/tasks.go) | Asynq task type constants, queue priorities, `AsynqClient` enqueueing, and task inspection. |
| [handlers.go](../internal/worker/handlers.go) | Asynq `ServeMux` task handlers, `slog` adapter, worker server config, and nightly UTC cron scheduler. |
| [worker_test.go](../internal/worker/worker_test.go) | Unit tests for task routing, payload decoding, and `asynq.SkipRetry` poison-pill handling. |

### `internal/view/`
`templ` HTML components (compiled to `*_templ.go` via `templ generate`):

| Folder / File | Purpose |
|---|---|
| `layouts/` ([base.templ](../internal/view/layouts/base.templ)) | Shared authenticated HTML shell, navbar, SSE connection, toast container, and global confirmation modal. |
| `pages/` ([login.templ](../internal/view/pages/login.templ), [home.templ](../internal/view/pages/home.templ), [products.templ](../internal/view/pages/products.templ), [suppliers.templ](../internal/view/pages/suppliers.templ), [locations.templ](../internal/view/pages/locations.templ), [ledger.templ](../internal/view/pages/ledger.templ), [alerts.templ](../internal/view/pages/alerts.templ), [users.templ](../internal/view/pages/users.templ)) | Full page components and Alpine.js modal views. |
| `partials/` ([alert_badge.templ](../internal/view/partials/alert_badge.templ), [alerts_table.templ](../internal/view/partials/alerts_table.templ), [export_status.templ](../internal/view/partials/export_status.templ), [ledger_table.templ](../internal/view/partials/ledger_table.templ), [locations_table.templ](../internal/view/partials/locations_table.templ), [products_table.templ](../internal/view/partials/products_table.templ), [scanner_result.templ](../internal/view/partials/scanner_result.templ), [status.templ](../internal/view/partials/status.templ), [suppliers_table.templ](../internal/view/partials/suppliers_table.templ), [toast.templ](../internal/view/partials/toast.templ), [users_table.templ](../internal/view/partials/users_table.templ)) | Reusable HTMX/SSE partial fragments swapped into pages without full reloads. |

---

## `sql/` — Database Migrations, Queries & Least-Privilege Setup

| Path | Purpose |
|---|---|
| `sql/migrations/` (`00001`–`00006`) | Reversible Goose `.sql` migrations for `users`, `suppliers`, `locations`, `products`, `stock_movements`, and `alerts`. |
| `sql/queries/` (`*.sql`) | Parameterized MySQL queries consumed by `sqlc`. |
| [sql/setup/01_bootstrap_roles.sql](../sql/setup/01_bootstrap_roles.sql) | Creates least-privilege `inv_migrator` (migrations) and `inv_app` (runtime) MySQL accounts. |
| [sql/setup/02_app_privileges.sql](../sql/setup/02_app_privileges.sql) | Restricts `inv_app` to `SELECT, INSERT, UPDATE` and denies `DELETE` / historical column `UPDATE`s on `stock_movements`. |
| [sql/setup/README.md](../sql/setup/README.md) | Instructions for applying MySQL role bootstrap and privilege hardening scripts. |

---

## `static/` — Self-Hosted Frontend Assets (Level 1 LAN-Ready)

| File | Purpose |
|---|---|
| [static/css/input.css](../static/css/input.css) | Tailwind CSS v4 entrypoint, `[x-cloak]`, `.htmx-indicator`, and login animation utility classes (compiled to `app.css`). |
| [static/js/confirm.js](../static/js/confirm.js) | Global confirmation modal controller intercepting `htmx:confirm`, `data-confirm-submit`, and `window.smartConfirm`. |
| [static/js/ui.js](../static/js/ui.js) | Strict-CSP `Alpine.data` controllers for all modals, scanner shortcuts, quick-stock terminal, and SSE status badge. |
| [static/vendor/htmx.min.js](../static/vendor/htmx.min.js) | Vendored HTMX v2 library (zero external CDNs). |
| [static/vendor/sse.js](../static/vendor/sse.js) | Vendored `htmx-ext-sse` extension for Server-Sent Events. |
| [static/vendor/alpine.min.js](../static/vendor/alpine.min.js) | Vendored Alpine.js v3 CSP build (`@alpinejs/csp`, zero `eval`/`new Function`). |

---

## `docs/` — Documentation & Architecture Diagrams

| File | Purpose |
|---|---|
| [docs/CODING_STANDARDS.md](../docs/CODING_STANDARDS.md) | Go, `templ`, SQL, HTMX, formatting, and Git conventions. |
| [docs/SECURITY_PLAN.md](../docs/SECURITY_PLAN.md) | Security architecture, RBAC matrix, CSP, rate limiting, and LAN deployment guidance. |
| [docs/LIBRARIES.md](../docs/LIBRARIES.md) | Status tracker for approved backend dependencies, frontend assets, and ops tools. |
| [docs/DIAGRAMS.md](../docs/DIAGRAMS.md) & `docs/assets/*.jpg` | System architecture, ERD, stock deduction SSE sequence, forecasting pipeline, and ledger state diagrams. |
| [docs/handout.md](../docs/handout.md) | Phase-by-phase build summary, local quickstart, and verification commands. |
| [docs/PROJECT_STRUCTURE.md](./PROJECT_STRUCTURE.md) | This directory and file reference guide. |
