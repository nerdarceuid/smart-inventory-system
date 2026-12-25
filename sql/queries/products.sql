-- name: CreateProduct :execresult
INSERT INTO products (
    sku,
    name,
    category,
    supplier_id,
    location_id,
    current_qty,
    reorder_point,
    lead_time_days,
    unit_cost,
    selling_price
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
);

-- name: GetProductByID :one
SELECT
    p.id,
    p.sku,
    p.name,
    p.category,
    p.supplier_id,
    s.name AS supplier_name,
    p.location_id,
    l.code AS location_code,
    l.name AS location_name,
    p.current_qty,
    p.reorder_point,
    p.lead_time_days,
    p.unit_cost,
    p.selling_price,
    p.updated_at
FROM products p
INNER JOIN suppliers s ON s.id = p.supplier_id
INNER JOIN locations l ON l.id = p.location_id
WHERE p.id = ?
LIMIT 1;

-- name: GetProductBySKU :one
SELECT
    p.id,
    p.sku,
    p.name,
    p.category,
    p.supplier_id,
    s.name AS supplier_name,
    p.location_id,
    l.code AS location_code,
    l.name AS location_name,
    p.current_qty,
    p.reorder_point,
    p.lead_time_days,
    p.unit_cost,
    p.selling_price,
    p.updated_at
FROM products p
INNER JOIN suppliers s ON s.id = p.supplier_id
INNER JOIN locations l ON l.id = p.location_id
WHERE p.sku = ?
LIMIT 1;

-- name: GetProductForUpdate :one
SELECT
    id,
    sku,
    name,
    current_qty,
    reorder_point,
    lead_time_days
FROM products
WHERE id = ?
FOR UPDATE;

-- name: UpdateProductQty :execresult
UPDATE products
SET current_qty = ?
WHERE id = ?;

-- name: UpdateProduct :execresult
UPDATE products
SET
    sku = ?,
    name = ?,
    category = ?,
    supplier_id = ?,
    location_id = ?,
    reorder_point = ?,
    lead_time_days = ?,
    unit_cost = ?,
    selling_price = ?
WHERE id = ?;

-- name: ListProducts :many
SELECT
    p.id,
    p.sku,
    p.name,
    p.category,
    p.supplier_id,
    s.name AS supplier_name,
    p.location_id,
    l.code AS location_code,
    l.name AS location_name,
    p.current_qty,
    p.reorder_point,
    p.lead_time_days,
    p.unit_cost,
    p.selling_price,
    p.updated_at
FROM products p
INNER JOIN suppliers s ON s.id = p.supplier_id
INNER JOIN locations l ON l.id = p.location_id
WHERE
    (sqlc.narg('search') IS NULL OR p.sku LIKE sqlc.narg('search') OR p.name LIKE sqlc.narg('search'))
    AND (sqlc.narg('category') IS NULL OR p.category = sqlc.narg('category'))
    AND (sqlc.narg('location_id') IS NULL OR p.location_id = sqlc.narg('location_id'))
    AND (sqlc.narg('supplier_id') IS NULL OR p.supplier_id = sqlc.narg('supplier_id'))
    AND (sqlc.arg('low_stock_only') = FALSE OR p.current_qty <= p.reorder_point)
ORDER BY
    CASE WHEN sqlc.arg('sort_by') = 'qty_asc' THEN p.current_qty END ASC,
    CASE WHEN sqlc.arg('sort_by') = 'qty_desc' THEN p.current_qty END DESC,
    CASE WHEN sqlc.arg('sort_by') = 'name_asc' THEN p.name END ASC,
    CASE WHEN sqlc.arg('sort_by') = 'name_desc' THEN p.name END DESC,
    CASE WHEN sqlc.arg('sort_by') = 'updated_desc' THEN p.updated_at END DESC,
    p.sku ASC,
    p.id ASC
LIMIT ? OFFSET ?;

-- name: CountProducts :one
SELECT COUNT(*)
FROM products p
WHERE
    (sqlc.narg('search') IS NULL OR p.sku LIKE sqlc.narg('search') OR p.name LIKE sqlc.narg('search'))
    AND (sqlc.narg('category') IS NULL OR p.category = sqlc.narg('category'))
    AND (sqlc.narg('location_id') IS NULL OR p.location_id = sqlc.narg('location_id'))
    AND (sqlc.narg('supplier_id') IS NULL OR p.supplier_id = sqlc.narg('supplier_id'))
    AND (sqlc.arg('low_stock_only') = FALSE OR p.current_qty <= p.reorder_point);

-- name: GetInventoryValuation :one
SELECT
    COUNT(*) AS total_skus,
    CAST(COALESCE(SUM(current_qty), 0) AS SIGNED) AS total_units,
    CAST(COALESCE(SUM(current_qty * unit_cost), 0.00) AS DECIMAL(18, 2)) AS total_cost_value
FROM products;

-- name: ListProductCategories :many
SELECT DISTINCT category
FROM products
ORDER BY category ASC;

-- name: ListAllProductsSummary :many
SELECT
    id,
    sku,
    name
FROM products
ORDER BY sku ASC, id ASC;

-- name: ListProductsForForecast :many
SELECT
    id,
    sku,
    name,
    current_qty,
    reorder_point,
    lead_time_days,
    updated_at
FROM products
ORDER BY id ASC;
