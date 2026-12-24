-- name: ListBoardActivity :many
SELECT v.id, v.at, a.name AS actor_name, a.kind AS actor_kind, v.interface, v.action, v.field, v.old_value, v.new_value, v.message, v.redacted_at,
       t.number AS ticket_number, e.number AS epic_number
FROM activity v
LEFT JOIN account a ON a.id = v.actor_id
LEFT JOIN ticket t ON t.id = v.ticket_id
LEFT JOIN epic e ON e.id = v.epic_id
WHERE v.board_id = sqlc.arg(board_id)
  AND v.id < sqlc.arg(before_id)
  AND t.clearout_id IS NULL
  AND e.clearout_id IS NULL
ORDER BY v.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListTicketActivity :many
SELECT v.id, v.at, a.name AS actor_name, a.kind AS actor_kind, v.interface, v.action, v.field, v.old_value, v.new_value, v.message, v.redacted_at,
       t.number AS ticket_number, e.number AS epic_number
FROM activity v
LEFT JOIN account a ON a.id = v.actor_id
LEFT JOIN ticket t ON t.id = v.ticket_id
LEFT JOIN epic e ON e.id = v.epic_id
WHERE v.ticket_id = sqlc.arg(ticket_id)
  AND v.id < sqlc.arg(before_id)
  AND t.clearout_id IS NULL
  AND e.clearout_id IS NULL
ORDER BY v.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListEpicActivity :many
SELECT v.id, v.at, a.name AS actor_name, a.kind AS actor_kind, v.interface, v.action, v.field, v.old_value, v.new_value, v.message, v.redacted_at,
       t.number AS ticket_number, e.number AS epic_number
FROM activity v
LEFT JOIN account a ON a.id = v.actor_id
LEFT JOIN ticket t ON t.id = v.ticket_id
LEFT JOIN epic e ON e.id = v.epic_id
WHERE v.epic_id = sqlc.arg(epic_id)
  AND v.id < sqlc.arg(before_id)
  AND v.ticket_id IS NULL
  AND e.clearout_id IS NULL
ORDER BY v.id DESC
LIMIT sqlc.arg(max_rows);
