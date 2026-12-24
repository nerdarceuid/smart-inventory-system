-- name: CreateLocation :execresult
INSERT INTO locations (
    code,
    name,
    zone
) VALUES (
    ?, ?, ?
);

-- name: GetLocationByID :one
SELECT
    id,
    code,
    name,
    zone
FROM locations
WHERE id = ?
LIMIT 1;

-- name: GetLocationByCode :one
SELECT
    id,
    code,
    name,
    zone
FROM locations
WHERE code = ?
LIMIT 1;

-- name: ListLocations :many
SELECT
    id,
    code,
    name,
    zone
FROM locations
ORDER BY code ASC, id ASC
LIMIT ? OFFSET ?;

-- name: UpdateLocation :execresult
UPDATE locations
SET
    code = ?,
    name = ?,
    zone = ?
WHERE id = ?;

-- name: CountLocations :one
SELECT COUNT(*)
FROM locations;

-- name: ListAllLocations :many
SELECT
    id,
    code,
    name,
    zone
FROM locations
ORDER BY code ASC, id ASC;
