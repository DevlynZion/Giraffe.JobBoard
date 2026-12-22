-- name: ListInstanceSettings :many
SELECT key, value
FROM instance_setting
ORDER BY key;

-- name: ListBoardSettingOverrides :many
SELECT bs.board_id, b.key AS board_key, bs.key, bs.value
FROM board_setting bs
JOIN board b ON b.id = bs.board_id
WHERE b.deleted_at IS NULL
ORDER BY b.key, bs.key;

-- name: GetSettingBoardKey :one
SELECT key
FROM board
WHERE id = ? AND deleted_at IS NULL;

-- name: GetSettingProfile :one
SELECT profile
FROM instance
WHERE id = 1;

-- name: UpsertInstanceSetting :exec
INSERT INTO instance_setting (key, value, updated_at, updated_by)
VALUES (?, ?, ?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by;

-- name: UpsertBoardSetting :exec
INSERT INTO board_setting (board_id, key, value, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (board_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by;

-- name: DeleteBoardSetting :exec
DELETE FROM board_setting
WHERE board_id = ? AND key = ?;
