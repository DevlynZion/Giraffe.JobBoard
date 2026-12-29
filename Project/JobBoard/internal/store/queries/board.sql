-- name: InsertBoard :one
INSERT INTO board (key, name, default_branch, created_at, created_by, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: BoardKeyUsedByOther :one
SELECT EXISTS (
    SELECT 1 FROM board_key_reservation r WHERE r.key = sqlc.arg(key) AND r.board_id <> sqlc.arg(board_id)
    UNION ALL
    SELECT 1 FROM board b WHERE b.key = sqlc.arg(key) AND b.id <> sqlc.arg(board_id)
) AS found;

-- name: ListAllBoardKeys :many
SELECT key FROM board_key_reservation
UNION
SELECT key FROM board
ORDER BY key;

-- name: GetBoardByID :one
SELECT *
FROM board
WHERE id = ? AND deleted_at IS NULL;

-- name: GetMemberBoard :one
SELECT b.*
FROM board b
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key) AND m.account_id = sqlc.arg(account_id) AND b.deleted_at IS NULL;

-- name: ListMemberBoards :many
SELECT b.*
FROM board b
JOIN board_member m ON m.board_id = b.id
WHERE m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND (b.archived_at IS NOT NULL) = (CAST(sqlc.arg(archived) AS INTEGER) = 1)
ORDER BY b.key;

-- name: AddHumansToBoard :exec
INSERT INTO board_member (board_id, account_id, added_at, added_by)
SELECT sqlc.arg(board_id), a.id, sqlc.arg(added_at), sqlc.arg(added_by)
FROM account a
WHERE a.kind = 'human'
ON CONFLICT (board_id, account_id) DO NOTHING;

-- name: AddAccountToAllBoards :exec
INSERT INTO board_member (board_id, account_id, added_at, added_by)
SELECT b.id, sqlc.arg(account_id), sqlc.arg(added_at), sqlc.arg(added_by)
FROM board b
WHERE b.deleted_at IS NULL
ON CONFLICT (board_id, account_id) DO NOTHING;

-- name: AddBoardMember :execrows
INSERT INTO board_member (board_id, account_id, added_at, added_by)
VALUES (?, ?, ?, ?)
ON CONFLICT (board_id, account_id) DO NOTHING;

-- name: IsBoardMember :one
SELECT EXISTS (SELECT 1 FROM board_member WHERE board_id = ? AND account_id = ?) AS found;

-- name: GetBoardAccount :one
SELECT id, name, kind
FROM account
WHERE id = ?;

-- name: UpdateBoard :exec
UPDATE board
SET key = ?, name = ?, default_branch = ?, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: LinkBoardRepository :exec
UPDATE board
SET repo_host = ?, repo_owner = ?, repo_name = ?, repo_github_id = ?, default_branch = ?, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: UnlinkBoardRepository :exec
UPDATE board
SET repo_host = NULL, repo_owner = NULL, repo_name = NULL, repo_github_id = NULL, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: ArchiveBoard :execrows
UPDATE board
SET archived_at = ?, archived_by = ?, updated_at = ?, updated_by = ?
WHERE id = ? AND archived_at IS NULL;

-- name: RestoreBoard :execrows
UPDATE board
SET archived_at = NULL, archived_by = NULL, updated_at = ?, updated_by = ?
WHERE id = ? AND archived_at IS NOT NULL;

-- name: BoardKeyReserved :one
SELECT EXISTS (SELECT 1 FROM board_key_reservation WHERE key = ?) AS found;

-- name: CountBoardTickets :one
SELECT COUNT(*) AS tickets,
       CAST(COALESCE(SUM(clearout_id IS NOT NULL), 0) AS INTEGER) AS cleared
FROM ticket
WHERE board_id = ?;

-- name: DeleteBoard :execrows
UPDATE board
SET deleted_at = ?, deleted_by = ?, updated_at = ?, updated_by = ?
WHERE id = ? AND deleted_at IS NULL;
