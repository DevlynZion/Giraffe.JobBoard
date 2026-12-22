-- name: GetAgentSession :one
SELECT s.id, s.public_id, s.account_id, s.ticket_id, s.kind, s.ended_at, s.end_reason,
       t.board_id, t.number AS ticket_number, b.key AS board_key,
       c.last_seen_at AS claim_seen_at, r.last_seen_at AS review_seen_at
FROM agent_session s
JOIN ticket t ON t.id = s.ticket_id
JOIN board b ON b.id = t.board_id
LEFT JOIN claim c ON c.ticket_id = s.ticket_id AND c.agent_session_id = s.id
LEFT JOIN review_claim r ON r.ticket_id = s.ticket_id AND r.agent_session_id = s.id
WHERE s.public_id = ?;

-- name: TouchSessionClaim :execrows
UPDATE claim
SET last_seen_itime = MAX(COALESCE(last_seen_itime, 0), CAST(sqlc.arg(itime) AS INTEGER)), last_seen_at = sqlc.arg(seen_at)
WHERE ticket_id = sqlc.arg(ticket_id) AND agent_session_id = sqlc.arg(agent_session_id) AND kind = 'claim';

-- name: TouchSessionReviewClaim :execrows
UPDATE review_claim
SET last_seen_itime = MAX(COALESCE(last_seen_itime, 0), CAST(sqlc.arg(itime) AS INTEGER)), last_seen_at = sqlc.arg(seen_at)
WHERE ticket_id = sqlc.arg(ticket_id) AND agent_session_id = sqlc.arg(agent_session_id);
