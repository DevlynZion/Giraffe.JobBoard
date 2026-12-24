-- name: ListTicketHistory :many
SELECT v.id, v.at, a.name AS actor_name, a.kind AS actor_kind, v.interface, v.action, v.field, v.old_value, v.new_value, v.message, v.redacted_at
FROM activity v
LEFT JOIN account a ON a.id = v.actor_id
WHERE v.ticket_id = sqlc.arg(ticket_id)
  AND v.id < sqlc.arg(before_id)
ORDER BY v.id DESC
LIMIT sqlc.arg(max_rows);
