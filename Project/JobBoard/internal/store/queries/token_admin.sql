-- name: ListAccountAPITokens :many
SELECT id, label, hint, created_at, last_used_at, expires_at, revoked_at
FROM api_token
WHERE account_id = ? AND revoked_at IS NULL
ORDER BY id;

-- name: GetAccountAPIToken :one
SELECT id, label, hint, created_at, last_used_at, expires_at, revoked_at
FROM api_token
WHERE id = ? AND account_id = ?;

-- name: ListAccountBoardKeys :many
SELECT b.key
FROM board AS b
JOIN board_member AS m ON m.board_id = b.id
WHERE m.account_id = ? AND b.deleted_at IS NULL AND b.archived_at IS NULL
ORDER BY b.key;

-- name: GetAccountWorktreeUID :one
SELECT worktree_uid
FROM worktree
WHERE account_id = ?;
