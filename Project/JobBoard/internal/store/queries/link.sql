-- name: ListTicketLinks :many
SELECT id, kind, value
FROM ticket_link
WHERE ticket_id = ?
ORDER BY id;

-- name: GetMemberLinkTicket :one
SELECT b.key AS board_key, t.number
FROM ticket_link l
JOIN ticket t ON t.id = l.ticket_id
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE l.id = sqlc.arg(id)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: InsertTicketLink :one
INSERT INTO ticket_link (ticket_id, kind, value, pull_request_id, created_at, created_by)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: DeleteTicketLink :exec
DELETE FROM ticket_link
WHERE id = ?;
