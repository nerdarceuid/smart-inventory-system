# Security Plan

This project operates as a **Level 1 (Self-Hosted LAN-Ready)** web application. Security controls are split cleanly between what is **built into the application** for v1 and what is **recommended to IT/sysadmins at deployment**.

---

## Part 1: Built Into the Application (v1 Scope)

### 1. Authentication & Sessions
* **Password hashing:** Use **Argon2id** (`golang.org/x/crypto/argon2`) with a unique 16-byte random salt per user. Never store plaintext passwords or fast hashes (MD5/SHA-256).
* **Opaque session tokens:** Generate 32-byte cryptographically random tokens via `crypto/rand` and store session records (`user_id`, `role`, `created_at`) in **Valkey**.
* **Idle & absolute expiration:** Set a Valkey sliding idle TTL of **30–60 minutes** (refreshed on authenticated requests) and an absolute maximum lifetime of **7 days**.
* **Cookie hardening:** Set session cookies with `HttpOnly=true`, `SameSite=Lax`, `Path=/`, and `Secure=true` whenever served over HTTPS (toggleable via config for local `http://localhost` development only).
* **Session rotation:** Generate a new session ID immediately upon login and upon any role/privilege change to prevent session fixation.

### 2. Authorization (RBAC Matrix)
Enforce roles in **both** Chi route middleware and the `internal/service/` layer. Never rely on hiding buttons in HTML as an access control.

| Capability | Admin | Staff | Viewer |
|---|---|---|---|
| View dashboard, products, & audit ledger | Yes | Yes | Yes |
| Record Stock IN / OUT / Adjustment | Yes | Yes | No |
| Create / Edit products, locations, & suppliers | Yes | Yes | No |
| Void a stock movement | Yes | No | No |
| Manage users & roles | Yes | No | No |
| Export audit CSV / PDF | Yes | Yes | Yes |

### 3. Web & Input Protections
* **CSRF protection:** Enforce CSRF tokens on all state-changing routes (`POST`, `PUT`, `PATCH`, `DELETE`). Attach the token globally on the `<body>` tag for HTMX requests (`hx-headers='{"X-CSRF-Token": "..."}'`).
* **XSS prevention:** Rely on `templ`'s automatic context-aware HTML escaping. Serve a strict `Content-Security-Policy` header (`default-src 'self'`) enabled by self-hosting all static assets.
* **Input validation:** Validate all incoming form and query structs with `go-playground/validator` before invoking services (e.g., positive quantities, valid movement enums, max string lengths).

### 4. Database, Ledger & Background Job Integrity
* **SQL injection immunity:** All database queries are parameterized through `sqlc`. Any dynamic sorting or filter fields must map through an explicit Go `switch` allowlist.
* **Least-privilege MySQL accounts:**
  * `inv_migrator` — Granted `CREATE`, `ALTER`, `INDEX` (used strictly during Goose migrations).
  * `inv_app` — Restricted to `SELECT`, `INSERT`, `UPDATE` on app tables, with `DELETE` explicitly revoked on `stock_movements`.
* **Rate limiting:** Enforce Valkey-backed sliding-window limits on `/login` (e.g., 5 failed attempts per 15 minutes per IP/email) and heavy report exports.
* **Alert deduplication & outage safety:** Check for an existing `OPEN` alert per SKU in MySQL before inserting a new one, and set Asynq task deadlines so multi-day ISP outages do not trigger stale email floods when internet access returns. Keep outbound email alerts minimal (SKU, current count, internal link—no unit costs or full financial dumps).

### 5. Container Network Hygiene (`docker-compose.yml`)
* Place the Go app, Asynq worker, MySQL (`3306`), and Valkey (`6379`) on an **internal Docker network**.
* Do **not** publish MySQL or Valkey ports to `0.0.0.0` in production/LAN deployments—only the reverse proxy (`443`/`80`) should face the LAN.
* Configure a strong password (`requirepass`) for Valkey and load all secrets via environment variables (never commit `.env` files to Git).

---

## Part 2: Recommended at Deployment (IT / Sysadmin Scope)

These controls live at the host and network level rather than in Go application code, and should be applied when deploying onto a company LAN:

* **LAN HTTPS with Caddy:** Front the Go server with Caddy using `tls internal` (e.g., `https://inventory.local`) and install Caddy's generated local Root CA (`root.crt`) into the OS/browser trust store of authorized warehouse PCs and tablets. This prevents plaintext LAN sniffing, enables `Secure` cookies, and allows mobile camera barcode scanning.
* **Network segmentation:** Place the inventory host and authorized warehouse terminals on a dedicated VLAN, blocking guest Wi-Fi and personal devices via router ACLs.
* **Physical & backup protection:** Enable host full-disk encryption (e.g., LUKS on Linux). Schedule automated daily `mysqldump` backups encrypted at rest (e.g., `age` or `gpg`), copy them to separate NAS/off-box storage, and test restores quarterly.
* **Patch maintenance:** Run monthly OS and container image updates, and run `govulncheck ./...` during release updates to catch vulnerable Go dependencies.

---

## Part 3: Explicitly Deferred (Out of Scope for v1)

To keep v1 focused and maintainable, the following controls are intentionally deferred unless required by a future deployment:
* Mutual TLS (mTLS) client certificates per terminal.
* Mandatory password re-entry on individual Admin void actions.
* Hardware badge-barcode quick user switching.
* Browser-offline PWA caching and IndexedDB conflict-resolution queues.