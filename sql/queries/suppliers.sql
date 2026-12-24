-- name: CreateSupplier :execresult
INSERT INTO suppliers (
    name,
    contact_email,
    default_lead_time_days
) VALUES (
    ?, ?, ?
);

-- name: GetSupplierByID :one
SELECT
    id,
    name,
    contact_email,
    default_lead_time_days,
    created_at
FROM suppliers
WHERE id = ?
LIMIT 1;

-- name: ListSuppliers :many
SELECT
    id,
    name,
    contact_email,
    default_lead_time_days,
    created_at
FROM suppliers
ORDER BY name ASC, id ASC
LIMIT ? OFFSET ?;

-- name: UpdateSupplier :execresult
UPDATE suppliers
SET
    name = ?,
    contact_email = ?,
    default_lead_time_days = ?
WHERE id = ?;

-- name: CountSuppliers :one
SELECT COUNT(*)
FROM suppliers;

-- name: ListAllSuppliers :many
SELECT
    id,
    name,
    contact_email,
    default_lead_time_days,
    created_at
FROM suppliers
ORDER BY name ASC, id ASC;
