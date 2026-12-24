# Least-Privilege MySQL Account Setup

Per [SECURITY_PLAN.md](../../docs/SECURITY_PLAN.md), database access is split between two dedicated MySQL accounts so runtime application connections (`cmd/server`, `cmd/worker`) cannot alter schemas, drop tables, or tamper with historical ledger entries:

| Account | Used By | Allowed Operations | Explicitly Denied |
|---|---|---|---|
| `inv_migrator` | `goose` CLI only | `CREATE`, `ALTER`, `INDEX`, `DROP`, `REFERENCES`, DML on `smart_inventory.*` | `SUPER`, `FILE`, `GRANT OPTION`, global `*.*` access |
| `inv_app` | Go server & Asynq worker | `SELECT`, `INSERT`, `UPDATE` on `users`, `suppliers`, `locations`, `products`, `alerts`; `SELECT`, `INSERT`, `UPDATE (is_voided)` on `stock_movements` | **All `DELETE` statements** (including `stock_movements`), `UPDATE` on historical ledger columns (`quantity_delta`, `balance_after`, `reason`, etc.), all DDL, and `goose_db_version` |

---

## Why Two SQL Scripts?

1. **`01_bootstrap_roles.sql`** runs *before* Goose migrations:
   * Creates `smart_inventory` (`utf8mb4_unicode_ci`), `inv_migrator`, and `inv_app`.
   * Explicitly executes `REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'inv_app'@'%'` to strip the over-permissive `GRANT ALL ON \`smart\_inventory\`.*` automatically added when the official `mysql:8.4` Docker image initializes `MYSQL_USER`.
2. **Goose migrations** run using `inv_migrator` (never `root`).
3. **`02_app_privileges.sql`** runs *after* tables exist (MySQL requires target tables to exist before granting table- and column-scoped privileges) to grant `inv_app` strictly scoped access.

---

## Local Development Workflow

```bash
# 1. Bootstrap accounts as root (using MYSQL_PWD to avoid exposing password in process argv)
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 \
  mysql -u root < sql/setup/01_bootstrap_roles.sql

# 2. Apply Goose migrations as inv_migrator
GOOSE_DRIVER=mysql \
GOOSE_DBSTRING="inv_migrator:migratordevpass@tcp(127.0.0.1:3306)/smart_inventory?parseTime=true&loc=UTC" \
  goose -dir sql/migrations up

# 3. Lock down inv_app table & column privileges
docker exec -i -e MYSQL_PWD=rootdevpass smart-inventory-mysql-1 \
  mysql -u root < sql/setup/02_app_privileges.sql
```

## Production / LAN Hardening Notes

* Replace `'migratordevpass'` and `'devpass'` with strong randomly generated secrets (`32+` bytes) prior to execution; never commit customized SQL files with production secrets.
* Replace the `'%'` host wildcard with `'127.0.0.1'` (single-host binary) or the dedicated internal Docker bridge subnet (e.g., `'172.20.%'`).
