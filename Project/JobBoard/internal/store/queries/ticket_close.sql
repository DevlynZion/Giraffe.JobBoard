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
    review_entered_at = sqlc.arg(review_entered_at),
    done_at = sqlc.arg(done_at),
    done_itime = sqlc.arg(done_itime),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND closed = 1;
