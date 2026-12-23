-- name: GetInstance :one
SELECT id, instance_uid, name, profile, epoch, clock_itime, clock_saved_at, grace_until_itime,
       maintenance, bootstrap_code_hash, bootstrap_used_at, created_at, restored_at
FROM instance
WHERE id = 1;

-- name: InsertInstance :execrows
INSERT INTO instance (id, instance_uid, name, profile, epoch, clock_itime, clock_saved_at,
                      grace_until_itime, maintenance, bootstrap_code_hash, created_at)
VALUES (1, ?, ?, ?, 1, 0, ?, 0, 0, ?, ?)
ON CONFLICT (id) DO NOTHING;

-- name: SaveInstanceClock :exec
UPDATE instance
SET clock_itime = ?, clock_saved_at = ?
WHERE id = 1;

-- name: SetInstanceGrace :exec
UPDATE instance
SET grace_until_itime = ?
WHERE id = 1;

-- name: SetInstanceMaintenance :exec
UPDATE instance
SET maintenance = ?, grace_until_itime = ?
WHERE id = 1;
