-- name: GetClaimHolder :one
SELECT c.account_id, c.kind, c.agent_session_id, a.name, a.kind AS account_kind, a.state AS account_state
FROM claim c
JOIN account a ON a.id = c.account_id
WHERE c.ticket_id = ?;

-- name: HoldClaimForReview :execrows
UPDATE claim
SET kind = 'review_hold', agent_session_id = NULL, claimed_at = sqlc.arg(claimed_at), last_seen_itime = NULL, last_seen_at = NULL, taken_over_from = NULL
WHERE ticket_id = sqlc.arg(ticket_id) AND kind = 'claim';

-- name: ReturnClaimToAuthor :execrows
UPDATE claim
SET kind = 'claim',
    agent_session_id = NULL,
    claimed_at = sqlc.arg(claimed_at),
    last_seen_itime = sqlc.arg(last_seen_itime),
    last_seen_at = sqlc.arg(last_seen_at)
WHERE ticket_id = sqlc.arg(ticket_id) AND kind = 'review_hold';

-- name: SendTicketBack :execrows
UPDATE ticket
SET stage = sqlc.arg(stage),
    "rank" = sqlc.arg(ticket_rank),
    attention = sqlc.arg(attention),
    attention_reason = sqlc.arg(attention_reason),
    approved_at = sqlc.arg(approved_at),
    approved_by = sqlc.arg(approved_by),
    agent_approved_at = NULL,
    agent_approved_by = NULL,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND stage = 'review' AND closed = 0;
