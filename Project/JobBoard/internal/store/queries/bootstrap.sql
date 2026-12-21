-- name: GetBootstrapCode :one
SELECT bootstrap_code_hash, bootstrap_used_at
FROM instance
WHERE id = 1;

-- name: UseBootstrapCode :execrows
UPDATE instance
SET bootstrap_code_hash = NULL, bootstrap_used_at = ?
WHERE id = 1 AND bootstrap_code_hash = ?;

-- name: NextAccountID :one
SELECT CAST(coalesce(max(id), 0) + 1 AS INTEGER) AS next_id
FROM account;
