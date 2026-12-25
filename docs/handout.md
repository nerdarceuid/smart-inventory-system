# Project Handout — Smart Inventory System

**Last Updated:** 2026-12-25  
**Current Branch:** `main` (Phases 1–8 implemented — v1 Complete)  
**Status:** **All 8 Phases Completed**

---

## 1. What Has Been Built So Far

### Phase 1: Core Infrastructure, Config & Base UI Shell (`Completed`)
* **Typed Configuration & Platform Clients:**
  * [internal/config/config.go](../internal/config/config.go): Typed env config (`caarlos0/env/v11`), UTC `parseTime=true` MySQL DSN builder, and production guards (`COOKIE_SECURE=true`, non-default 32+ byte `CSRF_AUTH_KEY`).
  * [internal/platform/](../internal/platform/): Structured `log/slog` logger (`logger.go`), MySQL 8 connection pool (`mysql.go`), and Valkey client (`valkey.go`).
* **HTTP Server & Observability:**
  * [internal/middleware/logging.go](../internal/middleware/logging.go): `RequestID` (`google/uuid`), `Recoverer` (panic recovery via `slog`), and `RequestLogger`.
  * [internal/handler/health.go](../internal/handler/health.go) & [internal/handler/router.go](../internal/handler/router.go): `/health` probing MySQL & Valkey (`200 OK` / `503 Service Unavailable`), `/static/*` with directory listing disabled (`noDirFS`), and graceful `SIGINT`/`SIGTERM` shutdown in [cmd/server/main.go](../cmd/server/main.go).
* **Self-Hosted Level 1 UI Shell:**
  * [internal/view/layouts/base.templ](../internal/view/layouts/base.templ), [home.templ](../internal/view/pages/home.templ), [status.templ](../internal/view/partials/status.templ): Self-hosted `htmx.min.js` (2.0.11), `sse.js`, `alpine.min.js`, inline Lucide SVGs, and standalone Tailwind CSS (`v4.3.5`) compiled from [static/css/input.css](../static/css/input.css).
  * Dual-render (`HX-Request`) handler helpers in [internal/handler/render.go](../internal/handler/render.go).

### Phase 2: Database Schema, Goose Migrations & `sqlc` Layer (`Completed`)
* **Goose Migrations ([sql/migrations/](../sql/migrations/)):**
  * `00001_create_users.sql` — `users` (`uq_users_email`, `ENUM('ADMIN','STAFF','VIEWER')`, `is_active`).
  * `00002_create_suppliers.sql` — `suppliers` (`CHECK (default_lead_time_days >= 0)`).
  * `00003_create_locations.sql` — `locations` (`uq_locations_code`).
  * `00004_create_products.sql` — `products` (`uq_products_sku`, `ON DELETE RESTRICT` FKs, `idx_products_location_supplier`, `DECIMAL(12,2)` pricing, `CHECK (current_qty >= 0)`).
  * `00005_create_stock_movements.sql` — `stock_movements` (`idx_stock_movements_product_created`, `uq_stock_movements_voided`, `CHECK` constraints for movement direction, non-negative `balance_after`, mandatory `voided_movement_id` on `VOID`, and no void-of-void chains).
  * `00006_create_alerts.sql` — `alerts` (`idx_alerts_status_created`, `idx_alerts_product_status`, `RESOLVED` timestamp check).
* **Least-Privilege MySQL Accounts ([sql/setup/](../sql/setup/)):**
  * `inv_migrator`: DDL + DML for Goose migrations only (never loaded by app runtime).
  * `inv_app`: Restricted to `SELECT, INSERT, UPDATE` on app tables and **`SELECT, INSERT, UPDATE (is_voided)` on `stock_movements`**—`DELETE` and historical column `UPDATE`s are denied by MySQL.
* **Type-Safe `sqlc` Store ([sql/queries/](../sql/queries/) -> [internal/store/](../internal/store/)):**
  * Generated `Querier` interface (`emit_interface: true`), `Queries`, `WithTx`, and typed models for `users`, `suppliers`, `locations`, `products`, `stock_movements`, and `alerts`.

### Phase 3: Authentication, Valkey Sessions, CSRF & RBAC (`Completed`)
* **Argon2id & Timing Protection ([internal/service/password.go](../internal/service/password.go)):** Per-user 16-byte random salt (`m=65536, t=3, p=4, keyLen=32`), constant-time `subtle.ConstantTimeCompare`, and `DummyVerify` for unknown emails.
* **Opaque Valkey Sessions ([internal/service/session.go](../internal/service/session.go)):** 32-byte `crypto/rand` tokens stored in Valkey keyed by `SHA-256(token)` with `user_sessions:<id>` revocation index, 45m sliding idle TTL, 7-day absolute max lifetime, session rotation on login, and hardened cookies (`HttpOnly`, `SameSite=Lax`, config-driven `Secure`).
* **CSRF & Login Rate Limiting ([internal/middleware/csrf.go](../internal/middleware/csrf.go), [ratelimit.go](../internal/middleware/ratelimit.go)):**
  * HMAC-SHA256 double-submit CSRF tokens wired globally via `<body hx-headers='{"X-CSRF-Token":...}'>` and `_csrf` hidden inputs.
  * Valkey sliding-window limiter blocking after 5 failed logins per 15 minutes per IP and email (`429` + `Retry-After`), with `TRUST_PROXY_HEADERS` defaulting to `false`.
* **Dual-Layer RBAC & Admin User Management:**
  * Enforced in Chi middleware ([internal/middleware/auth.go](../internal/middleware/auth.go)) and [internal/service/user_service.go](../internal/service/user_service.go) (including `FOR UPDATE` last-admin protection and self-deactivation guard).
  * Login page ([login.templ](../internal/view/pages/login.templ)), Admin `/users` CRUD UI ([users.templ](../internal/view/pages/users.templ), [users_table.templ](../internal/view/partials/users_table.templ)), OOB toasts ([toast.templ](../internal/view/partials/toast.templ)), and `--seed-admin` CLI flag.

### Phase 4: Master Data CRUD & Live Inventory Workspace (`Completed`)
* **Master Data Services ([internal/service/](../internal/service/)):**
  * [supplier_service.go](../internal/service/supplier_service.go), [location_service.go](../internal/service/location_service.go), and [product_service.go](../internal/service/product_service.go) enforcing dual-layer RBAC (`ADMIN`/`STAFF` mutations, `VIEWER` read-only), `go-playground/validator` rules, `DECIMAL(12,2)` price validation, safe `switch` sort allowlist (`NormalizeProductSort`), `LIKE` pattern escaping, and metadata-only `UpdateProduct` (leaving `current_qty` to the Phase 5 stock ledger).
* **Dual-Render Handlers & Routes ([internal/handler/](../internal/handler/)):**
  * [products.go](../internal/handler/products.go), [suppliers.go](../internal/handler/suppliers.go), and [locations.go](../internal/handler/locations.go) wired in [router.go](../internal/handler/router.go) and [cmd/server/main.go](../cmd/server/main.go) with `HX-Request`/`HX-Target` dual-rendering, `RequireRole(ADMIN, STAFF)` route guards, and OOB toast feedback.
* **Live Inventory Workspace & Modals ([internal/view/](../internal/view/)):**
  * Activated top/mobile nav links in [base.templ](../internal/view/layouts/base.templ), plus [products.templ](../internal/view/pages/products.templ) / [products_table.templ](../internal/view/partials/products_table.templ), [suppliers.templ](../internal/view/pages/suppliers.templ) / [suppliers_table.templ](../internal/view/partials/suppliers_table.templ), and [locations.templ](../internal/view/pages/locations.templ) / [locations_table.templ](../internal/view/partials/locations_table.templ) featuring 300ms debounced search, category/location/supplier/low-stock filters, pagination, and Alpine.js add/edit modals.

### Phase 5: Append-Only Stock Ledger & Atomic Mutations (`Completed`)
* **Transactional Stock Service ([internal/service/stock_service.go](../internal/service/stock_service.go)):**
  * `AdjustStock` (`ADMIN`/`STAFF`) executes `IN`, `OUT`, and `ADJUSTMENT` inside a MySQL transaction under `GetProductForUpdate` (`FOR UPDATE`), checks `int64`-safe non-negative & overflow bounds, inserts the `stock_movements` row, and updates `products.current_qty`.
  * `VoidMovement` (`ADMIN`-only) enforces consistent `products` -> `stock_movements` lock ordering to prevent deadlocks, rejects double-voiding and void-of-void chains, verifies non-negative reversal balance, marks `is_voided = TRUE` (checked via `RowsAffected() == 1`), and appends a linked compensating `VOID` entry.
* **Ledger & Stock Handlers ([internal/handler/stock.go](../internal/handler/stock.go)) & UI:**
  * Wired `GET /ledger`, `POST /products/{id}/stock` (`ADMIN`/`STAFF`), and `POST /ledger/{id}/void` (`ADMIN`-only) with `422` OOB error toasts on insufficient stock, `409` on duplicate voids, and `HX-Trigger` refreshes.
  * Built [ledger.templ](../internal/view/pages/ledger.templ) / [ledger_table.templ](../internal/view/partials/ledger_table.templ) (red-highlighted voided rows + linked `Reverses #ID` entries + Admin void modal) and the **Adjust Stock** modal on `/products`.
* **Security & Bug Fixes:** Added `http.MaxBytesReader` (1 MiB) on state-changing requests, `Cache-Control: no-store` on authenticated routes, `SessionMaxTTL` cookie lifetime alignment with Valkey sliding TTL, pagination `int32` overflow clamping, and `400`/`404` HTMX OOB toast handling.

### Phase 6: Real-Time Synchronization (Valkey Pub/Sub + HTMX SSE) (`Completed`)
* **Valkey Pub/Sub Event Bus & SSE Broker ([internal/service/event_bus.go](../internal/service/event_bus.go)):**
  * Single Valkey Pub/Sub subscription (`inventory:updates`, `inventory:alerts`) with reconnect backoff fanning out to bounded per-client subscriber channels (non-blocking drops for slow clients and clean shutdown on `SIGINT`/`SIGTERM`).
  * Post-commit event publishing attached to [product_service.go](../internal/service/product_service.go) and [stock_service.go](../internal/service/stock_service.go).
* **Authenticated `/events` SSE Endpoint ([internal/handler/events.go](../internal/handler/events.go)):**
  * Clears `http.Server.WriteTimeout` via `http.NewResponseController`, streams `alert-badge`, role-scoped `product-row-<id>` (`partials.ProductRow`), `products-list-updated`, and `ledger-updated` events with valid multi-line SSE framing and 25s heartbeats.
  * Periodically verifies session validity via non-touching `VerifySessionActive` ([auth_service.go](../internal/service/auth_service.go), [session.go](../internal/service/session.go)) so revoked users disconnect promptly without extending idle TTL.
* **Sharp-Cornered Live SSE UI:**
  * Wired `hx-ext="sse" sse-connect="/events"` in [base.templ](../internal/view/layouts/base.templ) with sharp-cornered [alert_badge.templ](../internal/view/partials/alert_badge.templ), live `ProductRow` swaps in [products_table.templ](../internal/view/partials/products_table.templ), and `sse:ledger-updated` / `sse:products-list-updated` triggers.

### Phase 7: Smart Forecasting, Automated Alerts & Background Exports (Asynq) (`Completed`)
* **Asynq Worker & Cron Scheduler ([cmd/worker/main.go](../cmd/worker/main.go), [internal/worker/](../internal/worker/)):**
  * Priority-weighted Valkey-backed Asynq server (`critical`, `default`, `exports`) and UTC cron scheduler registering nightly `forecast:calculate_burn_rates` (`FORECAST_CRON_SPEC`, default `0 2 * * *`), plus `--run-forecast-now` CLI flag and graceful `SIGINT`/`SIGTERM` shutdown.
* **30-Day Burn-Rate Forecasting & Alert Deduplication ([internal/service/forecast_service.go](../internal/service/forecast_service.go)):**
  * Evaluates `LOW_STOCK`, `PROJECTED_STOCKOUT` (`days_until_stockout <= lead_time_days`), and `DEAD_STOCK` (no outbound movement in `DEAD_STOCK_WINDOW_DAYS`) using `sqlc` queries (`ListProductsForForecast`, `SumOutMovementsSince`, `ListProductFirstMovements`, `ListProductLastOutMovements`).
  * Locks product rows (`FOR UPDATE`) and checks `GetActiveAlertByProductAndType` (`OPEN`/`ACKNOWLEDGED`) before inserting to guarantee deduplication, publishes live `inventory:alerts` SSE updates, and enqueues `notify:send_alert` with outage-safe `asynq.Deadline(now + ALERT_NOTIFY_MAX_AGE)`.
* **Minimal Outbound Alert Delivery ([internal/service/notification_service.go](../internal/service/notification_service.go)):**
  * Skips non-`OPEN` alerts, sends minimal operational details (SKU, current count, reorder point, internal link—no unit costs or financial dumps) via optional SMTP (`STARTTLS`/TLS) and HMAC-signed webhook, and succeeds cleanly in LAN-only mode when external channels are unconfigured.
* **Background CSV & PDF Audit Ledger Exports ([internal/service/export_service.go](../internal/service/export_service.go), [pdf_report.go](../internal/service/pdf_report.go), [internal/handler/exports.go](../internal/handler/exports.go)):**
  * Enqueues `export:audit_ledger` jobs with Asynq result retention (`EXPORT_RETENTION_TTL`), Valkey sliding-window rate limiting ([ExportRateLimiter](../internal/middleware/ratelimit.go)), per-user ownership checks, CSV formula injection sanitization, and zero-dependency pure-Go multi-page PDF 1.4 tabular report generation.
  * Wired **Export CSV** / **Export PDF** buttons on [ledger.templ](../internal/view/pages/ledger.templ) with live HTMX status polling ([export_status.templ](../internal/view/partials/export_status.templ)) and one-click secure download (`/exports/{id}/download`).

### Phase 8: Dashboard KPIs, Barcode Scanner UX & Production Hardening (`Completed`)
* **Warehouse Overview KPIs & Alert Lifecycle ([internal/service/dashboard_service.go](../internal/service/dashboard_service.go), [alert_service.go](../internal/service/alert_service.go), [internal/handler/alerts.go](../internal/handler/alerts.go)):**
  * Built executive KPI cards (total SKUs/units, inventory cost valuation, low-stock count, open/acknowledged alerts, 30-day outbound velocity), 30-day burn-rate watchlist, active alert actions, and recent ledger feed on [home.templ](../internal/view/pages/home.templ).
  * Activated `/alerts` ([alerts.templ](../internal/view/pages/alerts.templ), [alerts_table.templ](../internal/view/partials/alerts_table.templ)) with `ADMIN`/`STAFF` **Acknowledge** (`OPEN` -> `ACKNOWLEDGED`) and **Resolve** (`OPEN`/`ACKNOWLEDGED` -> `RESOLVED`) transitions broadcasting live SSE `alert-badge` and `alerts-updated` events.
* **Keyboard-First Barcode / QR Scanner UX ([internal/view/partials/scanner_result.templ](../internal/view/partials/scanner_result.templ), [products.templ](../internal/view/pages/products.templ)):**
  * Added `GET /scanner/lookup` exact SKU resolution, keyboard shortcuts (`/` or `Alt+S`) to focus `#barcode-scanner-input`, continuous-scan auto-refocus mode, inline scanned-SKU quick `OUT`/`IN`/`ADJUSTMENT` terminal card showing warehouse bin location, and one-click SKU prefill when scanning unknown barcodes.
* **Strict CSP (`default-src 'self'`), Security Hardening & Production `Caddyfile`:**
  * Vendored the official Alpine.js v3 CSP build (`@alpinejs/csp`) in [static/vendor/alpine.min.js](../static/vendor/alpine.min.js) paired with [static/js/ui.js](../static/js/ui.js), disabled HTMX `allowEval` / `allowScriptTags` / inline indicator styles, and eliminated all inline `style=` attributes.
  * Added global [security_headers.go](../internal/middleware/security_headers.go) (`Content-Security-Policy: default-src 'self' ...`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy`, `Permissions-Policy`), bounded Argon2id login password lengths & PHC cost limits ([password.go](../internal/service/password.go)), disabled webhook redirect-following SSRF, added `Cache-Control: no-store` on `/login`, and added [Caddyfile](../Caddyfile) (`tls internal` + unbuffered `/events` SSE proxy).

---

## 2. Local Development Quickstart

```bash
# 1. Start MySQL 8.4 and Valkey 8 (bound to 127.0.0.1)
docker compose up -d --wait

# 2. Bootstrap DB accounts & apply Goose migrations (first time or after schema changes)
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 mysql -u root < sql/setup/01_bootstrap_roles.sql
GOOSE_DRIVER=mysql GOOSE_DBSTRING="inv_migrator:migratordevpass@tcp(127.0.0.1:3306)/smart_inventory?parseTime=true&loc=UTC" goose -dir sql/migrations up
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 mysql -u root < sql/setup/02_app_privileges.sql

# 3. Seed an initial Admin account
go run ./cmd/server --seed-admin --seed-email=admin@warehouse.local --seed-password='AdminPass123456!'

# 4. Build CSS, run dev server with hot reload, and run Asynq worker (in separate terminals)
tailwindcss -i ./static/css/input.css -o ./static/css/app.css --watch
air
go run ./cmd/worker
```

### Verification Commands (Run After Every Phase)
```bash
templ generate && sqlc generate && go test -race -count=1 ./... && golangci-lint run
```

---

## 3. Production LAN Reverse Proxy (Caddy)

```bash
INVENTORY_DOMAIN=inventory.local APP_UPSTREAM=127.0.0.1:8080 caddy run --config Caddyfile
```
