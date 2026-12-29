-- name: GetAgentProduct :one
SELECT agent_product_id
FROM account
WHERE id = ?;

-- name: ListNextTickets :many
SELECT t.id, t.number,
       CAST(t.ai_product_id IS NOT NULL AND t.ai_product_id <> CAST(sqlc.arg(agent_product_id) AS INTEGER) AS INTEGER) AS for_other_agent
FROM ticket AS t INDEXED BY ticket_next
WHERE t.board_id = sqlc.arg(board_id)
  AND t.stage = 'ready' AND t.closed = 0
  AND t.unfinished_blockers = 0 AND t.clearout_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = t.id)
  AND (t.epic_id = sqlc.narg(epic_id) OR sqlc.narg(epic_id) IS NULL)
  AND (CAST(sqlc.arg(only_mine) AS INTEGER) = 0 OR t.ai_product_id IS NULL OR t.ai_product_id = CAST(sqlc.arg(agent_product_id) AS INTEGER))
  AND (t.attention = 0 OR CAST(sqlc.arg(may_take_over_stale) AS INTEGER) = 1)
ORDER BY for_other_agent, t.priority, t."rank", t.created_at
LIMIT sqlc.arg(max_rows);

-- name: ListReturnedTickets :many
SELECT t.id, t.number
FROM claim c
JOIN ticket t ON t.id = c.ticket_id
WHERE c.account_id = sqlc.arg(account_id)
  AND c.board_id = sqlc.arg(board_id)
  AND c.kind = 'claim'
  AND c.agent_session_id IS NULL
  AND t.stage = 'in_progress' AND t.closed = 0 AND t.clearout_id IS NULL
ORDER BY t.priority, t."rank", t.created_at
LIMIT sqlc.arg(max_rows);

-- name: ResumeClaim :execrows
UPDATE claim
SET agent_session_id = sqlc.arg(agent_session_id),
    last_seen_itime = sqlc.arg(last_seen_itime),
    last_seen_at = sqlc.arg(last_seen_at)
WHERE ticket_id = sqlc.arg(ticket_id) AND kind = 'claim' AND agent_session_id IS NULL;

-- name: ListTicketsByID :many
SELECT t.id, t.number, t.title, t.stage, t.closed, t.priority, t."rank", t.created_at, t.unfinished_blockers, t.attention,
       e.number AS epic_number, e.title AS epic_title, e.colour AS epic_colour,
       h.name AS holder_name, h.kind AS holder_kind,
       a.name AS assignee_name, a.kind AS assignee_kind,
       p.product_key, m.model_key
FROM ticket t
LEFT JOIN claim c ON c.ticket_id = t.id
LEFT JOIN account h ON h.id = c.account_id
LEFT JOIN account a ON a.id = t.assignee_id
LEFT JOIN epic e ON e.id = t.epic_id
LEFT JOIN ai_product p ON p.id = t.ai_product_id
LEFT JOIN ai_model m ON m.id = t.ai_model_id
WHERE t.id IN (sqlc.slice(ticket_ids));
