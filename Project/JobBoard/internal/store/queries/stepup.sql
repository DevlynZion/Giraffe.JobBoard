-- name: GetStepUpEpoch :one
SELECT epoch
FROM instance
WHERE id = 1;

-- name: InsertStepUp :one
INSERT INTO step_up (public_id, requested_by, requested_via_token_id, action, params, description, status, epoch, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)
RETURNING id;

-- name: GetStepUp :one
SELECT s.id, s.public_id, s.requested_by, s.requested_via_token_id, s.action, s.params, s.description,
       s.status, s.epoch, s.created_at, s.expires_at, s.decided_at, s.decided_session_id, s.used_at,
       a.name AS requester_name
FROM step_up AS s
JOIN account AS a ON a.id = s.requested_by
WHERE s.public_id = ?;

-- name: GetStepUpSession :one
SELECT w.id, w.account_id, w.epoch, w.expires_at, w.revoked_at, w.last_reauth_at,
       a.kind AS account_kind, a.state AS account_state
FROM web_session AS w
JOIN account AS a ON a.id = w.account_id
WHERE w.id = ?;

-- name: DecideStepUp :execrows
UPDATE step_up
SET status = ?, decided_at = ?, decided_session_id = ?
WHERE id = ? AND status = 'pending';

-- name: UseStepUp :execrows
UPDATE step_up
SET status = 'used', used_at = ?
WHERE id = ? AND status = 'approved' AND used_at IS NULL;
