# Coding Standards

This document defines the conventions for Go, `templ`, SQL, HTMX, and Git across the Smart Inventory System.

---

## 1. Repository & Directory Structure

* **Go packages:** Short, lowercase, single-word names (`internal/inventory`, `internal/auth`, `internal/worker`). Never use underscores or `camelCase` in Go package names.
* **Non-Go directories:** Use `kebab-case` (`docs/`, `static/vendor/`, `sql/migrations/`, `sql/queries/`).
* **Strict layer separation inside `internal/`:**
  * `internal/handler/` — HTTP parsing, `HX-Request` detection, validation, and rendering `.templ` views. **Zero SQL or business rules here.**
  * `internal/service/` — Business logic, MySQL transaction boundaries, RBAC checks, and burn-rate calculations.
  * `internal/store/` — Auto-generated `sqlc` code. **Never manually edit files in this directory.**
  * `internal/view/` — `.templ` components organized into `layouts/`, `pages/`, and `partials/`.
  * `internal/worker/` — Asynq job definitions, task handlers, and cron schedules.
  * `internal/middleware/` — Chi middleware (auth session lookup, RBAC guards, CSRF, rate limiting, logging).

---

## 2. Naming & Formatting

* **Go source files:** `snake_case.go` (e.g., `stock_service.go`, `product_handler.go`).
* **templ files:** `snake_case.templ` containing exported `PascalCase` components (e.g., `ProductTableRow`, `StockAdjustModal`).
* **Formatting:** All Go code must pass `gofmt` / `goimports`.
* **Import grouping:** Strictly three groups separated by a single blank line:
  1. Go standard library (`context`, `net/http`, `time`)
  2. Third-party dependencies (`github.com/go-chi/chi/v5`, `github.com/redis/go-redis/v9`)
  3. Internal project packages (`<module>/internal/service`)

---

## 3. Error Handling & Logging

* **Never ignore errors:** Blank assignment (`_ = ...`) is forbidden except on explicit `defer` cleanup calls (e.g., `defer rows.Close()`).
* **Wrap with context:** Always wrap returned errors using `%w` so callers can inspect sentinel errors (`errors.Is` / `errors.As`):

```go
if err != nil {
    return fmt.Errorf("adjust stock for product %d: %w", productID, err)
}
```

* **Structured logging:** Use Go's standard `log/slog` (JSON handler in production, text handler in development). Never use `fmt.Println` or `log.Printf` for application logging.
* **No sensitive data in logs:** Never log raw passwords, password hashes, session tokens, or full CSRF tokens.

---

## 4. Database, `sqlc`, and Ledger Rules

* **Zero raw SQL in Go files:** All queries live in `sql/queries/*.sql` and are compiled via `sqlc generate`.
* **Schema changes via Goose only:** Never alter database tables manually. Create versioned SQL migration files in `sql/migrations/`.
* **Atomic stock mutations:** Every quantity change must execute inside a single MySQL transaction:
  1. `BEGIN`
  2. Lock the target row with `SELECT current_qty, reorder_point FROM products WHERE id = ? FOR UPDATE`
  3. Validate `current_qty + quantity_delta >= 0` (abort and `ROLLBACK` on insufficient stock)
  4. `INSERT INTO stock_movements (...)`
  5. `UPDATE products SET current_qty = ? WHERE id = ?`
  6. `COMMIT`
* **Tamper-evident append-only ledger:**
  * Never execute `DELETE` on `stock_movements`.
  * Never overwrite historical quantities or reasons in `stock_movements`.
  * To void an entry (Admin only), mark the original record as voided (highlighted in red in the UI) and insert a compensating `VOID` entry with `-quantity_delta` referencing `voided_movement_id` inside the same transaction.

---

## 5. HTMX, `templ`, and Frontend Rules

* **Dual-render handlers:** Every page handler must inspect `r.Header.Get("HX-Request") == "true"`:
  * If `true`, return only the targeted partial `.templ` component.
  * If `false`, wrap the component in the base layout so full browser refreshes and direct URLs work cleanly.
* **Self-hosted assets only (Level 1 LAN-Ready):** Vendor all JS/CSS (`htmx`, `htmx-ext-sse`, `alpine`, compiled Tailwind CSS, inline Lucide SVGs) inside `static/vendor/` or `static/css/`. Never load scripts, fonts, or stylesheets from external CDNs.
* **Alpine.js boundary:** Use HTMX for all server communication. Use Alpine.js strictly for local UI state (toggling modals, dropdowns, focusing barcode inputs).
* **No Node.js build pipeline:** Compile Tailwind CSS using the standalone Tailwind CLI binary.

---

## 6. Git, Linting & Documentation Discipline

* **Conventional Commits:** Prefix every commit with `feat:`, `fix:`, `refactor:`, `docs:`, `test:`, or `chore:` (e.g., `feat(inventory): add atomic stock adjustment handler`).
* **Pre-merge checks:** Run `templ generate`, `sqlc generate`, `golangci-lint run`, and `go test ./...` before merging.
* **Keep `docs/LIBRARIES.md` current:** Whenever you add or finish wiring a library or tool, update its status from `Not Implemented` to `In Progress` or `Implemented` in the same PR/commit.