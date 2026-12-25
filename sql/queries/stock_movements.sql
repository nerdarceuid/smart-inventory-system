-- name: InsertStockMovement :execresult
INSERT INTO stock_movements (
    product_id,
    created_by,
    movement_type,
    quantity_delta,
    balance_after,
    reason,
    voided_movement_id
) VALUES (
    ?, ?, ?, ?, ?, ?, ?
);

-- name: GetStockMovementByID :one
SELECT
    sm.id,
    sm.product_id,
    p.sku AS product_sku,
    p.name AS product_name,
    sm.created_by,
    u.email AS created_by_email,
    sm.movement_type,
    sm.quantity_delta,
    sm.balance_after,
    sm.reason,
    sm.is_voided,
    sm.voided_movement_id,
    sm.created_at
FROM stock_movements sm
INNER JOIN products p ON p.id = sm.product_id
INNER JOIN users u ON u.id = sm.created_by
WHERE sm.id = ?
LIMIT 1;

-- name: GetStockMovementForUpdate :one
SELECT
    id,
    product_id,
    created_by,
    movement_type,
    quantity_delta,
    balance_after,
    reason,
    is_voided,
    voided_movement_id,
    created_at
FROM stock_movements
WHERE id = ?
FOR UPDATE;

-- name: MarkStockMovementVoided :execresult
UPDATE stock_movements
SET is_voided = TRUE
WHERE id = ?
  AND is_voided = FALSE
  AND movement_type <> 'VOID';

-- name: ListStockMovements :many
SELECT
    sm.id,
    sm.product_id,
    p.sku AS product_sku,
    p.name AS product_name,
    sm.created_by,
    u.email AS created_by_email,
    sm.movement_type,
    sm.quantity_delta,
    sm.balance_after,
    sm.reason,
    sm.is_voided,
    sm.voided_movement_id,
    sm.created_at
FROM stock_movements sm
INNER JOIN products p ON p.id = sm.product_id
INNER JOIN users u ON u.id = sm.created_by
WHERE
    (sqlc.narg('product_id') IS NULL OR sm.product_id = sqlc.narg('product_id'))
    AND (sqlc.narg('movement_type') IS NULL OR sm.movement_type = sqlc.narg('movement_type'))
    AND (sqlc.narg('from_created_at') IS NULL OR sm.created_at >= sqlc.narg('from_created_at'))
    AND (sqlc.narg('to_created_at') IS NULL OR sm.created_at <= sqlc.narg('to_created_at'))
ORDER BY sm.created_at DESC, sm.id DESC
LIMIT ? OFFSET ?;

-- name: ListStockMovementsByProduct :many
SELECT
    sm.id,
    sm.product_id,
    sm.created_by,
    u.email AS created_by_email,
    sm.movement_type,
    sm.quantity_delta,
    sm.balance_after,
    sm.reason,
    sm.is_voided,
    sm.voided_movement_id,
    sm.created_at
FROM stock_movements sm
INNER JOIN users u ON u.id = sm.created_by
WHERE sm.product_id = ?
ORDER BY sm.created_at DESC, sm.id DESC
LIMIT ? OFFSET ?;

-- name: SumOutMovementsSince :many
SELECT
    product_id,
    CAST(COALESCE(SUM(-quantity_delta), 0) AS SIGNED) AS total_out_qty
FROM stock_movements
WHERE movement_type = 'OUT'
  AND is_voided = FALSE
  AND created_at >= ?
GROUP BY product_id;

-- name: ListProductLastOutMovements :many
SELECT
    product_id,
    CAST(MAX(created_at) AS DATETIME) AS last_out_at
FROM stock_movements
WHERE movement_type = 'OUT'
  AND is_voided = FALSE
GROUP BY product_id;

-- name: ListProductFirstMovements :many
SELECT
    product_id,
    CAST(MIN(created_at) AS DATETIME) AS first_movement_at
FROM stock_movements
GROUP BY product_id;

-- name: CountStockMovements :one
SELECT COUNT(*)
FROM stock_movements sm
WHERE
    (sqlc.narg('product_id') IS NULL OR sm.product_id = sqlc.narg('product_id'))
    AND (sqlc.narg('movement_type') IS NULL OR sm.movement_type = sqlc.narg('movement_type'))
    AND (sqlc.narg('from_created_at') IS NULL OR sm.created_at >= sqlc.narg('from_created_at'))
    AND (sqlc.narg('to_created_at') IS NULL OR sm.created_at <= sqlc.narg('to_created_at'));
