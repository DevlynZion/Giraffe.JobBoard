-- name: ClearTicketAttention :execrows
UPDATE ticket
SET attention = 0,
    attention_reason = NULL,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(revision);
