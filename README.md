# Smart Inventory System

Smart Inventory System is a self-hosted, LAN-ready warehouse and stock management web application built with Go, HTMX, `templ`, MySQL 8, Valkey, and Asynq. It provides atomic row-locked stock tracking, a tamper-evident append-only audit ledger, real-time Server-Sent Events synchronization, automated 30-day burn-rate forecasting, and background CSV/PDF reporting with zero external CDN dependencies.

---

## Who Is This For? (Perfect-Fit Users)

* **Small & Mid-Sized Warehouses / Stockrooms:** Teams that need fast SKU lookup, bin/location tracking, and keyboard-first USB/Bluetooth barcode scanning without bloated ERP licensing.
* **Manufacturing & Assembly Workshops:** Operations tracking raw parts, reorder points, supplier lead times, and daily consumption burn rates to avoid unexpected stockouts.
* **Retail Back-of-House & Local Distributors:** Multi-role teams (`ADMIN`, `STAFF`, `VIEWER`) needing strict accountability over stock receipts (`IN`), dispatches (`OUT`), cycle-count adjustments (`ADJUSTMENT`), and Admin-only reversals (`VOID`).
* **Self-Hosted / Air-Gapped LAN Environments:** IT and sysadmin teams that want all assets self-hosted locally, strict `Content-Security-Policy` (`default-src 'self'`), least-privilege MySQL permissions, and local HTTPS via Caddy (`tls internal`).

---

## Core Capabilities

* **Atomic Stock Mutations & Append-Only Ledger:** Every stock change runs inside a MySQL transaction with `SELECT ... FOR UPDATE` row locking, non-negative balance checks, and column-level MySQL privileges (`inv_app` cannot `DELETE` or overwrite historical rows).
* **Real-Time Multi-Tab Sync (Valkey Pub/Sub + HTMX SSE):** Product rows, alert badge counts, dashboard KPIs, and ledger updates stream live to connected browsers over `/events`.
* **Nightly Forecasting & Deduplicated Alerts (Asynq):** Calculates 30-day burn rates (`LOW_STOCK`, `PROJECTED_STOCKOUT`, `DEAD_STOCK`), deduplicates active `OPEN` alerts per SKU, enforces outage-safe notification deadlines, and supports optional SMTP/HMAC-webhook delivery.
* **Async CSV & PDF Audit Exports:** Generates formula-sanitized CSV and multi-page PDF 1.4 audit reports in background worker jobs protected by Valkey sliding-window rate limiting.
* **Hardened Security:** Argon2id password hashing, 32-byte Valkey opaque sessions with idle/max TTLs, HMAC-SHA256 CSRF protection, dual-layer RBAC, global confirmation modals on state-changing actions, and zero-`eval` Alpine.js CSP build.

---

## Tech Stack

* **Backend:** Go, Chi router, `sqlc` (`database/sql`), Goose migrations, `go-playground/validator`, `log/slog`
* **Frontend:** `templ`, HTMX v2 (`htmx-ext-sse`), Alpine.js v3 CSP build (`@alpinejs/csp`), Tailwind CSS v4 (standalone CLI), inline Lucide SVGs
* **Data & Background Jobs:** MySQL 8.4 (InnoDB), Valkey 8, Asynq
* **Reverse Proxy:** Caddy (`Caddyfile` with `tls internal`)

---

## Quickstart (Local / Self-Hosted)

### 1. Start MySQL 8.4 & Valkey 8
```bash
docker compose up -d --wait
```

### 2. Bootstrap Database Roles & Run Migrations
```bash
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 mysql -u root < sql/setup/01_bootstrap_roles.sql
GOOSE_DRIVER=mysql GOOSE_DBSTRING="inv_migrator:migratordevpass@tcp(127.0.0.1:3306)/smart_inventory?parseTime=true&loc=UTC" goose -dir sql/migrations up
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 mysql -u root < sql/setup/02_app_privileges.sql
```

### 3. Seed the Initial Admin Account
```bash
go run ./cmd/server --seed-admin --seed-email=admin@warehouse.local --seed-password='AdminPass123456!'
```

### 4. Run CSS Builder, Web Server & Worker
Open three terminals in the project root:
```bash
# Terminal 1: Compile Tailwind CSS
tailwindcss -i ./static/css/input.css -o ./static/css/app.css --watch

# Terminal 2: HTTP server (use HTTP_ADDR=:8080 for IPv4 + IPv6)
HTTP_ADDR=:8080 air

# Terminal 3: Asynq background worker & nightly forecast scheduler
go run ./cmd/worker
```

Open **`http://127.0.0.1:8080`** in your browser (`http://127.0.0.1:8080/health` checks MySQL and Valkey readiness).

---

## Step-by-Step: How to Use the Application

1. **Sign In (`/login`):**
   * Log in with your seeded Admin email and password (e.g., `admin@warehouse.local`).
   * Verify the status indicator in the top-right navbar switches from `SYNC` to **`LIVE`** once the real-time SSE stream connects.

2. **Create Team Accounts & Assign Roles (`/users` — Admin Only):**
   * Open **Users** in the navbar and click **Add User**.
   * Enter the operator's email, an initial password (minimum 12 characters), and select their role:
     * **`ADMIN`:** Full access, user management, and permission to `VOID` ledger entries.
     * **`STAFF`:** Can create/edit master data, record stock `IN`/`OUT`/`ADJUSTMENT`, and acknowledge/resolve alerts.
     * **`VIEWER`:** Read-only visibility across dashboard, inventory, alerts, and ledger, plus CSV/PDF exports.
   * Role changes, account disables, and password resets require confirmation and immediately revoke the user's active sessions.

3. **Set Up Suppliers & Warehouse Locations (`/suppliers`, `/locations`):**
   * Go to **Suppliers** → **Add Supplier** to record vendor names, contact emails, and default lead times (in days).
   * Go to **Locations** → **Add Location** to define storage bins, racks, and warehouse zones (e.g., `A-01-R1`, `Main Dry Storage`).

4. **Add Product SKUs (`/products`):**
   * Open **Inventory** (`/products`) and click **Add Product**.
   * Enter the SKU, name, category, supplier, location, reorder point, lead time, unit cost, and selling price.
   * New SKUs start at quantity `0`—all stock quantity changes flow strictly through the audit ledger.

5. **Record Stock Movements & Use the Barcode Scanner (`/products`):**
   * **Manual Adjustment:** Click **Adjust Stock** on any product row, choose `IN`, `OUT`, or `ADJUSTMENT`, enter the quantity and reason, and confirm.
   * **Keyboard-First Barcode/QR Scanner:** Press `/` (or `Alt+S`) from anywhere on the Inventory page to focus the **Barcode / SKU** scanner bar. Scan or type an exact SKU and press `Enter`:
     * If found, the scanner terminal card displays the bin location, on-hand count, and instant **`OUT` / `IN` / `ADJ`** submission controls.
     * With **Continuous scan** checked, confirming a movement automatically clears the card and re-focuses the scanner input for the next item.
     * If a scanned SKU does not exist yet, click **+ Create SKU** to pre-fill the new product modal.

6. **Monitor Dashboard KPIs, Forecasting & Alerts (`/`, `/alerts`):**
   * **Overview (`/`):** Track total units, SKU count, inventory cost valuation, 30-day outbound volume, low-stock SKUs, open alerts, and the 30-day burn-rate watchlist.
   * **Forecasting:** The worker runs `forecast:calculate_burn_rates` nightly at `02:00 UTC` (or manually via `go run ./cmd/worker --run-forecast-now`), creating deduplicated `LOW_STOCK`, `PROJECTED_STOCKOUT`, and `DEAD_STOCK` alerts.
   * **Alerts (`/alerts`):** Staff and Admins can **Acknowledge** (`OPEN` → `ACKNOWLEDGED`) when replenishment is ordered and **Resolve** (`RESOLVED`) once stock is replenished. The navbar badge updates live across all open tabs.

7. **Audit the Ledger, Void Mistakes & Export Reports (`/ledger`):**
   * Filter movements by product, movement type (`IN`, `OUT`, `ADJUSTMENT`, `VOID`), and UTC date range.
   * **Admin Voiding:** If an entry was recorded in error, an Admin can click **Void** and enter a reason. The original row stays visible in red (`Voided`) alongside a linked compensating `VOID` row.
   * **Export CSV / PDF:** Click **Export CSV** or **Export PDF** to queue a background Asynq export job. Wait for the status banner to turn green and click **Download**.

8. **Sign Out:**
   * Click **Sign Out** in the navbar and confirm in the dialog to destroy your Valkey session and clear your session cookie.

---

## Documentation

* [AGENT.md](./AGENT.md) — Architecture guardrails and implementation summary
* [docs/PROJECT_STRUCTURE.md](./docs/PROJECT_STRUCTURE.md) — Directory and file reference
* [docs/CODING_STANDARDS.md](./docs/CODING_STANDARDS.md) — Go, `templ`, SQL, and HTMX conventions
* [docs/SECURITY_PLAN.md](./docs/SECURITY_PLAN.md) — Security controls, RBAC matrix, and LAN deployment hardening
* [docs/LIBRARIES.md](./docs/LIBRARIES.md) — Approved dependencies and tooling tracker
* [docs/handout.md](./docs/handout.md) — Phase-by-phase build log and verification commands
* [sql/setup/README.md](./sql/setup/README.md) — Least-privilege MySQL account bootstrap guide
