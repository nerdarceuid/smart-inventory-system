-- name: CreateAlert :execresult
INSERT INTO alerts (
    product_id,
    alert_type,
    status,
    message
) VALUES (
    ?, ?, 'OPEN', ?
);

-- name: GetAlertByID :one
SELECT
    a.id,
    a.product_id,
    p.sku AS product_sku,
    p.name AS product_name,
    p.current_qty AS product_current_qty,
    p.reorder_point AS product_reorder_point,
    a.alert_type,
    a.status,
    a.message,
    a.created_at,
    a.resolved_at
FROM alerts a
INNER JOIN products p ON p.id = a.product_id
WHERE a.id = ?
LIMIT 1;

-- name: GetActiveAlertByProductAndType :one
SELECT
    id,
    product_id,
    alert_type,
    status,
    message,
    created_at,
    resolved_at
FROM alerts
WHERE product_id = ?
  AND alert_type = ?
  AND status IN ('OPEN', 'ACKNOWLEDGED')
LIMIT 1;

-- name: ListAlerts :many
SELECT
    a.id,
    a.product_id,
    p.sku AS product_sku,
    p.name AS product_name,
    p.current_qty AS product_current_qty,
    p.reorder_point AS product_reorder_point,
    a.alert_type,
    a.status,
    a.message,
    a.created_at,
    a.resolved_at
FROM alerts a
INNER JOIN products p ON p.id = a.product_id
WHERE (sqlc.narg('status') IS NULL OR a.status = sqlc.narg('status'))
ORDER BY a.created_at DESC, a.id DESC
LIMIT ? OFFSET ?;

-- name: AcknowledgeAlert :execresult
UPDATE alerts
SET status = 'ACKNOWLEDGED'
WHERE id = ?
  AND status = 'OPEN';

-- name: ResolveAlert :execresult
UPDATE alerts
SET
    status = 'RESOLVED',
    resolved_at = CURRENT_TIMESTAMP
WHERE id = ?
  AND status IN ('OPEN', 'ACKNOWLEDGED');

-- name: CountOpenAlerts :one
SELECT COUNT(*)
FROM alerts
WHERE status = 'OPEN';
