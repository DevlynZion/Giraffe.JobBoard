-- name: CloseTicket :execrows
UPDATE ticket
SET closed = 1,
    close_reason = sqlc.arg(close_reason),
    closed_at = sqlc.arg(closed_at),
    closed_by = sqlc.arg(closed_by),
    agent_approved_at = NULL,
    agent_approved_by = NULL,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND closed = 0;

-- name: ReopenTicket :execrows
UPDATE ticket
SET closed = 0,
    stage = sqlc.arg(stage),
    "rank" = sqlc.arg(ticket_rank),
    approved_at = sqlc.arg(approved_at),
    approved_by = sqlc.arg(approved_by),
    done_at = sqlc.arg(done_at),
    done_itime = sqlc.arg(done_itime),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND closed = 1;

-- name: ListArchivedTickets :many
SELECT t.id, t.number, t.title, t.stage, t.priority, t.close_reason, t.done_at, t.closed_at, a.name AS closed_by_name
FROM ticket t
LEFT JOIN account a ON a.id = t.closed_by
WHERE t.board_id = sqlc.arg(board_id)
  AND t.closed = 1
  AND t.clearout_id IS NULL
  AND t.closed_at <= sqlc.arg(before_closed_at)
  AND (t.closed_at < sqlc.arg(before_closed_at) OR t.id < sqlc.arg(before_id))
ORDER BY t.closed_at DESC, t.id DESC
LIMIT sqlc.arg(max_rows);
