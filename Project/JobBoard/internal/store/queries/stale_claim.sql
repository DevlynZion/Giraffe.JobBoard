-- name: ListStaleClaims :many
SELECT c.ticket_id, c.agent_session_id, CAST(c.last_seen_itime AS INTEGER) AS last_seen_itime,
       a.name AS holder_name, b.key AS board_key,
       t.board_id, t.number AS ticket_number, t.epic_id, t.approved_at
FROM claim c
JOIN ticket t ON t.id = c.ticket_id
JOIN board b ON b.id = t.board_id
JOIN account a ON a.id = c.account_id
JOIN instance i ON i.id = 1
LEFT JOIN board_setting bs ON bs.board_id = t.board_id AND bs.key = 'stale_timeout_ms'
LEFT JOIN instance_setting s ON s.key = 'stale_timeout_ms'
WHERE c.kind = 'claim'
  AND c.last_seen_itime IS NOT NULL
  AND c.last_seen_itime < CAST(sqlc.arg(now_itime) AS INTEGER) - CAST(COALESCE(bs.value, s.value, sqlc.arg(default_timeout_ms)) AS INTEGER)
  AND i.grace_until_itime <= CAST(sqlc.arg(now_itime) AS INTEGER)
  AND i.maintenance = 0
  AND t.stage = 'in_progress'
  AND t.closed = 0
  AND t.clearout_id IS NULL
  AND (c.ticket_id = sqlc.narg(ticket_id) OR sqlc.narg(ticket_id) IS NULL)
ORDER BY c.last_seen_itime, c.ticket_id
LIMIT sqlc.arg(max_rows);

-- name: ReturnStaleTicket :execrows
UPDATE ticket
SET stage = sqlc.arg(stage),
    "rank" = sqlc.arg(ticket_rank),
    attention = 1,
    attention_reason = sqlc.arg(attention_reason),
    updated_at = sqlc.arg(updated_at),
    updated_by = NULL
WHERE id = sqlc.arg(id) AND stage = 'in_progress' AND closed = 0;
