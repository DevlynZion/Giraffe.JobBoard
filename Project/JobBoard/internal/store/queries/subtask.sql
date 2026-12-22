-- name: ListTicketSubtasks :many
SELECT id, text, done, position
FROM subtask
WHERE ticket_id = ?
ORDER BY position, id;

-- name: GetMemberSubtaskTicket :one
SELECT b.key AS board_key, t.number
FROM subtask s
JOIN ticket t ON t.id = s.ticket_id
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE s.id = sqlc.arg(id)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: InsertSubtask :one
INSERT INTO subtask (ticket_id, text, position, created_at, created_by, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateSubtask :exec
UPDATE subtask
SET text = sqlc.arg(text),
    done = sqlc.arg(done),
    position = sqlc.arg(position),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);

-- name: DeleteSubtask :exec
DELETE FROM subtask
WHERE id = ?;

-- name: TouchSubtaskTicket :exec
UPDATE ticket
SET updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);
