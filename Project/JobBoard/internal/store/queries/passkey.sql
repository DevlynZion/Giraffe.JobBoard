-- name: GetPasskeyAccount :one
SELECT id, name, display_name, kind, state
FROM account
WHERE id = ?;

-- name: ListAccountPasskeys :many
SELECT id, credential_id, public_key, sign_count, flags, name, created_at, last_used_at, revoked_at
FROM passkey
WHERE account_id = ?
ORDER BY id;

-- name: GetPasskeyByCredential :one
SELECT id, account_id, revoked_at
FROM passkey
WHERE credential_id = ?;

-- name: CountPasskeysWithCredential :one
SELECT COUNT(*)
FROM passkey
WHERE credential_id = ?;

-- name: InsertPasskey :one
INSERT INTO passkey (account_id, credential_id, public_key, sign_count, flags, name, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UsePasskey :execrows
UPDATE passkey
SET sign_count = ?, flags = ?, last_used_at = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: GetPasskey :one
SELECT p.id, p.account_id, p.credential_id, p.name, p.revoked_at, a.name AS account_name
FROM passkey AS p
JOIN account AS a ON a.id = p.account_id
WHERE p.id = ?;

-- name: RevokePasskey :execrows
UPDATE passkey
SET revoked_at = ?, revoked_by = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: RenamePasskey :execrows
UPDATE passkey
SET name = ?
WHERE id = ? AND revoked_at IS NULL;
