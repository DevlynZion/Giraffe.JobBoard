-- name: ListNextReviews :many
SELECT t.id, t.number
FROM ticket AS t INDEXED BY ticket_review
JOIN claim AS h ON h.ticket_id = t.id AND h.kind = 'review_hold'
WHERE t.board_id = sqlc.arg(board_id)
  AND t.stage = 'review' AND t.closed = 0 AND t.clearout_id IS NULL
  AND h.account_id <> sqlc.arg(reviewer_id)
  AND NOT EXISTS (SELECT 1 FROM review_claim r WHERE r.ticket_id = t.id)
  AND (t.agent_approved_at IS NULL OR CAST(sqlc.arg(include_agent_approved) AS INTEGER) = 1)
ORDER BY t.priority, t.review_entered_at, t.id
LIMIT sqlc.arg(max_rows);

-- name: ListAvailableReviews :many
SELECT t.id
FROM ticket t
JOIN claim h ON h.ticket_id = t.id AND h.kind = 'review_hold'
WHERE t.board_id = sqlc.arg(board_id)
  AND t.stage = 'review' AND t.closed = 0 AND t.clearout_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM review_claim r WHERE r.ticket_id = t.id)
  AND (t.agent_approved_at IS NULL OR CAST(sqlc.arg(include_agent_approved) AS INTEGER) = 1)
  AND t.id IN (sqlc.slice(ticket_ids))
ORDER BY t.priority, t.review_entered_at, t.id;

-- name: InsertReviewClaim :exec
INSERT INTO review_claim (ticket_id, board_id, account_id, agent_session_id, epoch, claimed_at, last_seen_itime, last_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: RecordAgentApproval :execrows
UPDATE ticket
SET agent_approved_at = sqlc.arg(agent_approved_at),
    agent_approved_by = sqlc.arg(agent_approved_by),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND stage = 'review' AND closed = 0;

-- name: ListStaleReviewClaims :many
SELECT r.ticket_id, r.agent_session_id, CAST(r.last_seen_itime AS INTEGER) AS last_seen_itime,
       a.name AS holder_name, b.key AS board_key,
       t.board_id, t.number AS ticket_number, t.epic_id
FROM review_claim r
JOIN ticket t ON t.id = r.ticket_id
JOIN board b ON b.id = t.board_id
JOIN account a ON a.id = r.account_id
JOIN instance i ON i.id = 1
LEFT JOIN board_setting bs ON bs.board_id = t.board_id AND bs.key = 'stale_timeout_ms'
LEFT JOIN instance_setting s ON s.key = 'stale_timeout_ms'
WHERE r.last_seen_itime IS NOT NULL
  AND r.last_seen_itime < CAST(sqlc.arg(now_itime) AS INTEGER) - CAST(COALESCE(bs.value, s.value, sqlc.arg(default_timeout_ms)) AS INTEGER)
  AND i.grace_until_itime <= CAST(sqlc.arg(now_itime) AS INTEGER)
  AND i.maintenance = 0
  AND t.stage = 'review'
  AND t.closed = 0
  AND t.clearout_id IS NULL
  AND (r.ticket_id = sqlc.narg(ticket_id) OR sqlc.narg(ticket_id) IS NULL)
ORDER BY r.last_seen_itime, r.ticket_id
LIMIT sqlc.arg(max_rows);
