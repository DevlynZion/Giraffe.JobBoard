-- name: GetTicketLabel :one
SELECT l.id, l.name
FROM ticket_label tl
JOIN label l ON l.id = tl.label_id
WHERE tl.ticket_id = sqlc.arg(ticket_id) AND l.name = sqlc.arg(name);

-- name: EnsureLabel :exec
INSERT INTO label (board_id, name, created_at, created_by)
VALUES (?, ?, ?, ?)
ON CONFLICT (board_id, name) DO NOTHING;

-- name: GetBoardLabel :one
SELECT id, name
FROM label
WHERE board_id = ? AND name = ?;

-- name: InsertTicketLabel :exec
INSERT INTO ticket_label (ticket_id, label_id, added_at, added_by)
VALUES (?, ?, ?, ?);

-- name: DeleteTicketLabel :exec
DELETE FROM ticket_label
WHERE ticket_id = ? AND label_id = ?;

-- name: TouchLabelledTicket :exec
UPDATE ticket
SET updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);

-- name: ListBoardLabels :many
SELECT name
FROM label
WHERE board_id = ?
ORDER BY name COLLATE NOCASE, name;
