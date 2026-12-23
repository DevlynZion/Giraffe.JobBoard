-- name: InsertBackup :one
INSERT INTO backup (kind, path, started_at, schema_version, epoch)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: FinishBackup :one
UPDATE backup
SET finished_at = ?, size_bytes = ?, sha256 = ?, error = ?
WHERE id = ?
RETURNING *;

-- name: GetBackup :one
SELECT *
FROM backup
WHERE id = ?;

-- name: ListBackups :many
SELECT *
FROM backup
ORDER BY started_at DESC, id DESC;

-- name: DeleteBackup :exec
DELETE FROM backup
WHERE id = ?;

-- name: GetInstanceIdentity :one
SELECT instance_uid, epoch
FROM instance
WHERE id = 1;
