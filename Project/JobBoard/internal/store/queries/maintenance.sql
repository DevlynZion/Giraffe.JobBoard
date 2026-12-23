-- name: InstanceInMaintenance :one
SELECT EXISTS (SELECT 1 FROM instance WHERE id = 1 AND maintenance = 1) AS maintenance;
