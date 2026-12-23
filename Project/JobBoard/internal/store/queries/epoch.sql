-- name: StartInstanceEpoch :one
UPDATE instance
SET epoch = epoch + 1, restored_at = sqlc.arg(restored_at)
WHERE id = 1
RETURNING epoch;

-- name: ListLiveClaims :many
SELECT c.ticket_id, a.name AS holder_name, b.key AS board_key,
       t.board_id, t.number AS ticket_number, t.epic_id, t.approved_at
FROM claim c
JOIN ticket t ON t.id = c.ticket_id
JOIN board b ON b.id = t.board_id
JOIN account a ON a.id = c.account_id
WHERE c.kind = 'claim'
ORDER BY c.ticket_id;

-- name: ListReviewClaims :many
SELECT r.ticket_id, a.name AS holder_name, b.key AS board_key,
       t.board_id, t.number AS ticket_number, t.epic_id
FROM review_claim r
JOIN ticket t ON t.id = r.ticket_id
JOIN board b ON b.id = t.board_id
JOIN account a ON a.id = r.account_id
ORDER BY r.ticket_id;

-- name: MoveReviewHoldsToEpoch :exec
UPDATE claim
SET epoch = ?
WHERE kind = 'review_hold';

-- name: EndOpenAgentSessions :exec
UPDATE agent_session
SET ended_at = sqlc.arg(ended_at), end_reason = sqlc.arg(end_reason)
WHERE ended_at IS NULL;

-- name: ReapplyTokenRevocation :execrows
UPDATE api_token
SET revoked_at = ?
WHERE token_hash = ? AND revoked_at IS NULL;

-- name: ReapplyPasskeyRevocation :execrows
UPDATE passkey
SET revoked_at = ?
WHERE credential_id = ? AND revoked_at IS NULL;

-- name: ReapplyEnrollmentRevocation :execrows
UPDATE enrollment_credential
SET revoked_at = ?
WHERE secret_hash = ? AND revoked_at IS NULL;

-- name: ReapplyInvitationRevocation :execrows
UPDATE invitation
SET revoked_at = ?
WHERE code_hash = ? AND used_at IS NULL AND revoked_at IS NULL;

-- name: RaiseNextTicketNumber :exec
UPDATE board
SET next_ticket_number = MAX(next_ticket_number, CAST(sqlc.arg(high_water) AS INTEGER) + 1)
WHERE key = sqlc.arg(key);

-- name: RaiseNextEpicNumber :exec
UPDATE board
SET next_epic_number = MAX(next_epic_number, CAST(sqlc.arg(high_water) AS INTEGER) + 1)
WHERE key = sqlc.arg(key);
