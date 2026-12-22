-- name: InsertEnrollmentCredential :one
INSERT INTO enrollment_credential (board_id, secret_hash, created_at, created_by, expires_at, max_uses)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetEnrollmentCredential :one
SELECT e.id, e.secret_hash, e.created_at, e.expires_at, e.max_uses, e.use_count, e.revoked_at,
       b.key AS board_key, c.name AS created_by_name, r.name AS revoked_by_name
FROM enrollment_credential AS e
JOIN board AS b ON b.id = e.board_id
LEFT JOIN account AS c ON c.id = e.created_by
LEFT JOIN account AS r ON r.id = e.revoked_by
WHERE e.id = ? AND e.board_id = ?;

-- name: ListEnrollmentCredentials :many
SELECT e.id, e.secret_hash, e.created_at, e.expires_at, e.max_uses, e.use_count, e.revoked_at,
       b.key AS board_key, c.name AS created_by_name, r.name AS revoked_by_name
FROM enrollment_credential AS e
JOIN board AS b ON b.id = e.board_id
LEFT JOIN account AS c ON c.id = e.created_by
LEFT JOIN account AS r ON r.id = e.revoked_by
WHERE e.board_id = ?
ORDER BY e.id DESC;

-- name: GetEnrollmentCredentialByHash :one
SELECT e.id, e.board_id, e.expires_at, e.max_uses, e.use_count, e.revoked_at,
       b.key AS board_key, b.archived_at AS board_archived_at, b.deleted_at AS board_deleted_at
FROM enrollment_credential AS e
JOIN board AS b ON b.id = e.board_id
WHERE e.secret_hash = ?;

-- name: UseEnrollmentCredential :execrows
UPDATE enrollment_credential
SET use_count = use_count + 1
WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND use_count < max_uses AND expires_at > sqlc.arg(now);

-- name: RevokeEnrollmentCredential :execrows
UPDATE enrollment_credential
SET revoked_at = ?, revoked_by = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: InsertWorktree :exec
INSERT INTO worktree (worktree_uid, account_id, board_id, folder_name, enrolled_at)
VALUES (?, ?, ?, ?, ?);

-- name: GetAiProductIDByKey :one
SELECT id
FROM ai_product
WHERE product_key = ?;
