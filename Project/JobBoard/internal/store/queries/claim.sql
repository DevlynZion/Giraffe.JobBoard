-- name: CountActiveClaims :one
SELECT CAST(
    (SELECT COUNT(*) FROM claim c WHERE c.account_id = sqlc.arg(account_id) AND c.board_id = sqlc.arg(board_id) AND c.kind = 'claim')
    + (SELECT COUNT(*) FROM review_claim r WHERE r.account_id = sqlc.arg(account_id) AND r.board_id = sqlc.arg(board_id))
AS INTEGER) AS total;

-- name: InsertAgentSession :one
INSERT INTO agent_session (public_id, account_id, ticket_id, kind, process_id, process_started_at, started_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: EndAgentSession :exec
UPDATE agent_session
SET ended_at = sqlc.arg(ended_at), end_reason = sqlc.arg(end_reason)
WHERE id = sqlc.arg(id) AND ended_at IS NULL;

-- name: InsertClaim :exec
INSERT INTO claim (ticket_id, board_id, account_id, kind, agent_session_id, epoch, claimed_at, last_seen_itime, last_seen_at, taken_over_from)
VALUES (?, ?, ?, 'claim', ?, ?, ?, ?, ?, ?);

-- name: DeleteClaim :one
DELETE FROM claim
WHERE ticket_id = ?
RETURNING account_id, kind, agent_session_id;

-- name: DeleteReviewClaim :one
DELETE FROM review_claim
WHERE ticket_id = ?
RETURNING account_id, agent_session_id;

-- name: TouchClaim :exec
UPDATE claim
SET last_seen_itime = MAX(last_seen_itime, CAST(sqlc.arg(itime) AS INTEGER)), last_seen_at = sqlc.arg(seen_at)
WHERE ticket_id = sqlc.arg(ticket_id)
  AND account_id = sqlc.arg(account_id)
  AND kind = 'claim'
  AND last_seen_itime IS NOT NULL;

-- name: TouchReviewClaim :exec
UPDATE review_claim
SET last_seen_itime = MAX(COALESCE(last_seen_itime, 0), CAST(sqlc.arg(itime) AS INTEGER)), last_seen_at = sqlc.arg(seen_at)
WHERE ticket_id = sqlc.arg(ticket_id) AND account_id = sqlc.arg(account_id);

-- name: StartTicketWork :execrows
UPDATE ticket
SET stage = 'in_progress',
    "rank" = sqlc.arg(ticket_rank),
    branch = sqlc.arg(branch),
    attention = 0,
    attention_reason = NULL,
    agent_approved_at = NULL,
    agent_approved_by = NULL,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(revision);
