-- name: GetTokenAccount :one
SELECT id, name, kind, state
FROM account
WHERE id = ?;

-- name: InsertAPIToken :one
INSERT INTO api_token (account_id, token_hash, hint, label, created_at, created_by, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetAPITokenByHash :one
SELECT t.id, t.account_id, t.expires_at, t.revoked_at,
       a.name AS account_name, a.kind AS account_kind, a.state AS account_state
FROM api_token AS t
JOIN account AS a ON a.id = t.account_id
WHERE t.token_hash = ?;

-- name: GetAPITokenByID :one
SELECT t.id, t.account_id, t.expires_at, t.revoked_at,
       a.name AS account_name, a.kind AS account_kind, a.state AS account_state
FROM api_token AS t
JOIN account AS a ON a.id = t.account_id
WHERE t.id = ?;

-- name: GetAPIToken :one
SELECT t.id, t.account_id, t.token_hash, t.revoked_at, a.name AS account_name
FROM api_token AS t
JOIN account AS a ON a.id = t.account_id
WHERE t.id = ?;

-- name: RevokeAPIToken :execrows
UPDATE api_token
SET revoked_at = ?, revoked_by = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: TouchAPIToken :exec
UPDATE api_token
SET last_used_at = sqlc.arg(last_used_at),
    last_client_version = COALESCE(sqlc.narg(last_client_version), last_client_version)
WHERE id = sqlc.arg(id);

-- name: TouchAccountActivity :exec
UPDATE account
SET last_active_itime = ?, last_active_at = ?
WHERE id = ?;
