-- name: InsertInvitation :one
INSERT INTO invitation (kind, code_hash, suggested_name, created_at, created_by, expires_at)
VALUES ('invite', ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetInvitation :one
SELECT v.id, v.code_hash, v.suggested_name, v.created_at, v.expires_at, v.used_at, v.revoked_at,
       c.name AS created_by_name, u.name AS used_by_name, r.name AS revoked_by_name
FROM invitation AS v
LEFT JOIN account AS c ON c.id = v.created_by
LEFT JOIN account AS u ON u.id = v.used_by_account_id
LEFT JOIN account AS r ON r.id = v.revoked_by
WHERE v.id = ? AND v.kind = 'invite';

-- name: ListInvitations :many
SELECT v.id, v.code_hash, v.suggested_name, v.created_at, v.expires_at, v.used_at, v.revoked_at,
       c.name AS created_by_name, u.name AS used_by_name, r.name AS revoked_by_name
FROM invitation AS v
LEFT JOIN account AS c ON c.id = v.created_by
LEFT JOIN account AS u ON u.id = v.used_by_account_id
LEFT JOIN account AS r ON r.id = v.revoked_by
WHERE v.kind = 'invite'
ORDER BY v.id DESC;

-- name: GetInvitationByCode :one
SELECT id, suggested_name, expires_at, used_at, revoked_at
FROM invitation
WHERE code_hash = ? AND kind = 'invite';

-- name: UseInvitation :execrows
UPDATE invitation
SET used_at = ?, used_by_account_id = ?
WHERE id = ? AND kind = 'invite' AND used_at IS NULL AND revoked_at IS NULL;

-- name: RevokeInvitation :execrows
UPDATE invitation
SET revoked_at = ?, revoked_by = ?
WHERE id = ? AND kind = 'invite' AND used_at IS NULL AND revoked_at IS NULL;
