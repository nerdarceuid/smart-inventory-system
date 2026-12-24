# Libraries & Tooling Tracker

Track every backend dependency, self-hosted frontend asset, and dev/ops tool here. Update the **Status** column whenever a library is added or integrated into the codebase.

**Status Legend:** `Not Implemented` | `In Progress` | `Implemented`

---

## Go Backend Dependencies (`go.mod`)

| Library | Status | Import Path | Purpose |
|---|---|---|---|
| **Chi** | Implemented | `github.com/go-chi/chi/v5` | HTTP routing and middleware chaining |
| **templ** | Implemented | `github.com/a-h/templ` | Compile-time type-safe HTML templating for HTMX |
| **MySQL Driver** | Implemented | `github.com/go-sql-driver/mysql` | Pure Go MySQL driver for `database/sql` |
| **go-redis** | Implemented | `github.com/redis/go-redis/v9` | Valkey client for sessions, rate limits, and Pub/Sub |
| **Asynq** | Not Implemented | `github.com/hibiken/asynq` | Background worker queue and cron scheduler on Valkey |
| **x/crypto** | Not Implemented | `golang.org/x/crypto` | Argon2id password hashing |
| **Validator** | Not Implemented | `github.com/go-playground/validator/v10` | Struct-based form and payload validation |
| **UUID** | Implemented | `github.com/google/uuid` | Public IDs and request correlation IDs |
| **env** | Implemented | `github.com/caarlos0/env/v11` | Typed configuration loading from environment variables |

---

## Frontend Assets (Self-Hosted in `static/vendor/` & `static/css/`)

All frontend assets are vendored locally for **Level 1 (LAN-Offline)** reliability with zero external CDN dependencies.

| Library | Status | Purpose |
|---|---|---|
| **HTMX (v2.x)** | Implemented | Partial HTML swaps, debounced search, inline mutations |
| **htmx-ext-sse** | Implemented | Native Server-Sent Events extension for live updates |
| **Alpine.js (v3.x)** | Implemented | Lightweight local UI state (modals, dropdowns, scanner focus) |
| **Tailwind CSS (Standalone CLI)** | Implemented | Utility CSS compiled to `static/css/app.css` without Node.js |
| **Lucide SVG Icons** | Implemented | Inline SVG icons embedded inside `.templ` components |

---

## Codegen, Migration & Ops Tools

| Tool | Status | Purpose |
|---|---|---|
| **sqlc** | In Progress | Generates type-safe Go data access code from `.sql` files |
| **Goose** | Not Implemented | Versioned MySQL schema migrations |
| **Air** | Implemented | Hot-reloads Go and `templ` builds during local development |
| **golangci-lint** | Implemented | Static analysis and Go style enforcement |
| **Docker Compose** | Implemented | Local and LAN orchestration for MySQL 8 and Valkey |
| **Caddy** | Not Implemented | Reverse proxy for LAN/production HTTPS (`tls internal`) |