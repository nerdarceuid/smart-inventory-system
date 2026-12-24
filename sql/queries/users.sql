-- name: CreateUser :execresult
INSERT INTO users (
    email,
    password_hash,
    role,
    is_active
) VALUES (
    ?, ?, ?, ?
);

-- name: GetUserByID :one
SELECT
    id,
    email,
    password_hash,
    role,
    is_active,
    created_at
FROM users
WHERE id = ?
LIMIT 1;

-- name: GetUserByEmail :one
SELECT
    id,
    email,
    password_hash,
    role,
    is_active,
    created_at
FROM users
WHERE email = ?
LIMIT 1;

-- name: ListUsers :many
SELECT
    id,
    email,
    role,
    is_active,
    created_at
FROM users
ORDER BY created_at DESC, id DESC
LIMIT ? OFFSET ?;

-- name: UpdateUserRoleAndStatus :execresult
UPDATE users
SET
    role = ?,
    is_active = ?
WHERE id = ?;

-- name: UpdateUserPasswordHash :execresult
UPDATE users
SET password_hash = ?
WHERE id = ?;

-- name: CountUsers :one
SELECT COUNT(*)
FROM users;

-- name: CountActiveAdmins :one
SELECT COUNT(*)
FROM users
WHERE role = 'ADMIN' AND is_active = TRUE;

-- name: LockActiveAdminIDs :many
SELECT id
FROM users
WHERE role = 'ADMIN' AND is_active = TRUE
FOR UPDATE;

-- name: GetUserByIDForUpdate :one
SELECT
    id,
    email,
    password_hash,
    role,
    is_active,
    created_at
FROM users
WHERE id = ?
FOR UPDATE;
