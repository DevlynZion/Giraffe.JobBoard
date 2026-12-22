-- name: GetTicketAtPosition :one
SELECT id, "rank"
FROM ticket
WHERE board_id = sqlc.arg(board_id)
  AND number = sqlc.arg(ticket_number)
  AND stage = sqlc.arg(stage)
  AND closed = 0
  AND clearout_id IS NULL;

-- name: PreviousTicketRank :one
SELECT CAST(COALESCE(MAX("rank"), '') AS TEXT) AS previous_rank
FROM ticket
WHERE board_id = sqlc.arg(board_id)
  AND stage = sqlc.arg(stage)
  AND id <> sqlc.arg(moving_id)
  AND "rank" < sqlc.arg(ticket_rank);

-- name: NextTicketRank :one
SELECT CAST(COALESCE(MIN("rank"), '') AS TEXT) AS next_rank
FROM ticket
WHERE board_id = sqlc.arg(board_id)
  AND stage = sqlc.arg(stage)
  AND id <> sqlc.arg(moving_id)
  AND "rank" > sqlc.arg(ticket_rank);

-- name: LastOtherTicketRank :one
SELECT CAST(COALESCE(MAX("rank"), '') AS TEXT) AS last_rank
FROM ticket
WHERE board_id = sqlc.arg(board_id)
  AND stage = sqlc.arg(stage)
  AND id <> sqlc.arg(moving_id);

-- name: MoveTicket :execrows
UPDATE ticket
SET stage = sqlc.arg(stage),
    "rank" = sqlc.arg(ticket_rank),
    approved_at = sqlc.arg(approved_at),
    approved_by = sqlc.arg(approved_by),
    agent_approved_at = sqlc.arg(agent_approved_at),
    agent_approved_by = sqlc.arg(agent_approved_by),
    done_at = sqlc.arg(done_at),
    done_itime = sqlc.arg(done_itime),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);

-- name: RecountUnfinishedBlockers :exec
UPDATE ticket
SET unfinished_blockers = (
    SELECT COUNT(*)
    FROM dependency d
    JOIN ticket b ON b.id = d.blocker_id
    WHERE d.ticket_id = ticket.id AND b.stage <> 'done' AND b.closed = 0 AND b.clearout_id IS NULL
)
WHERE ticket.id IN (SELECT p.ticket_id FROM dependency p WHERE p.blocker_id = sqlc.arg(blocker_id));

-- name: ListColumnTicketNumbers :many
SELECT number
FROM ticket
WHERE board_id = ? AND stage = ? AND closed = 0 AND clearout_id IS NULL
ORDER BY priority, "rank", created_at, id;
