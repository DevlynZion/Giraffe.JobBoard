-- name: HighestSchemaVersion :one
SELECT CAST(COALESCE(MAX(version), 0) AS INTEGER) AS version
FROM schema_migration;

-- name: InsertSchemaMigration :exec
INSERT INTO schema_migration (version, applied_at, app_version)
VALUES (?, ?, ?);

-- name: ListSchemaMigrations :many
SELECT version, applied_at, app_version
FROM schema_migration
ORDER BY version;
