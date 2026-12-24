-- Step 2: Apply Strict Table & Column Grants to inv_app (Run as root/DBA AFTER Goose migrations)
-- Enforces tamper-evident append-only immutability on stock_movements at the MySQL engine level:
--   * No DDL (CREATE/ALTER/DROP/TRUNCATE/INDEX) on any table
--   * No access to goose_db_version
--   * No DELETE on stock_movements (or any core application table)
--   * On stock_movements, UPDATE is restricted strictly to the (is_voided) column;
--     historical quantity_delta, balance_after, reason, movement_type, created_by,
--     product_id, voided_movement_id, and created_at are immutable to inv_app.

-- Strip ALL existing global, schema (`smart\_inventory`.*), table, and column grants idempotently
REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'inv_app'@'%';

GRANT SELECT, INSERT, UPDATE ON smart_inventory.users TO 'inv_app'@'%';
GRANT SELECT, INSERT, UPDATE ON smart_inventory.suppliers TO 'inv_app'@'%';
GRANT SELECT, INSERT, UPDATE ON smart_inventory.locations TO 'inv_app'@'%';
GRANT SELECT, INSERT, UPDATE ON smart_inventory.products TO 'inv_app'@'%';
GRANT SELECT, INSERT, UPDATE ON smart_inventory.alerts TO 'inv_app'@'%';

-- Append-only ledger: SELECT + INSERT + column-scoped UPDATE (is_voided) ONLY.
-- DELETE and destructive column UPDATEs are denied by MySQL authorization.
GRANT SELECT, INSERT, UPDATE (is_voided) ON smart_inventory.stock_movements TO 'inv_app'@'%';

FLUSH PRIVILEGES;
