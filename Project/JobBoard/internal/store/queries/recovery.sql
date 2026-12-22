-- name: InsertRecoveryCode :one
INSERT INTO invitation (kind, code_hash, account_id, created_at, created_by, expires_at)
VALUES ('recovery', ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetRecoveryCodeByHash :one
SELECT id, CAST(account_id AS INTEGER) AS account_id, expires_at, used_at, revoked_at
FROM invitation
WHERE code_hash = ? AND kind = 'recovery';

-- name: UseRecoveryCode :execrows
UPDATE invitation
SET used_at = ?, used_by_account_id = account_id
WHERE id = ? AND kind = 'recovery' AND used_at IS NULL AND revoked_at IS NULL;
