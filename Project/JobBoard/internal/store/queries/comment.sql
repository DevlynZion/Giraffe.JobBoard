-- name: InsertComment :one
INSERT INTO comment (ticket_id, account_id, body_blob, created_at)
VALUES (?, ?, ?, ?)
RETURNING id;

-- name: GetMemberCommentTicket :one
SELECT b.key AS board_key, t.number
FROM comment c
JOIN ticket t ON t.id = c.ticket_id
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE c.id = sqlc.arg(id)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: GetComment :one
SELECT c.id, c.account_id, a.name AS author, c.body_blob, c.revision, c.created_at, c.edited_at,
       c.removed_at, r.name AS removed_by_name, c.redacted_at, d.name AS redacted_by_name, c.redaction_reason,
       CAST(CASE WHEN c.removed_at IS NULL OR c.redacted_at IS NOT NULL THEN x.content ELSE '' END AS TEXT) AS body
FROM comment c
JOIN account a ON a.id = c.account_id
JOIN text_blob x ON x.hash = c.body_blob
LEFT JOIN account r ON r.id = c.removed_by
LEFT JOIN account d ON d.id = c.redacted_by
WHERE c.id = ?;

-- name: ListTicketComments :many
SELECT c.id, c.account_id, a.name AS author, c.body_blob, c.revision, c.created_at, c.edited_at,
       c.removed_at, r.name AS removed_by_name, c.redacted_at, d.name AS redacted_by_name, c.redaction_reason,
       CAST(CASE WHEN c.removed_at IS NULL OR c.redacted_at IS NOT NULL THEN x.content ELSE '' END AS TEXT) AS body
FROM comment c
JOIN account a ON a.id = c.account_id
JOIN text_blob x ON x.hash = c.body_blob
LEFT JOIN account r ON r.id = c.removed_by
LEFT JOIN account d ON d.id = c.redacted_by
WHERE c.ticket_id = sqlc.arg(ticket_id)
  AND c.created_at >= sqlc.arg(after_created_at)
  AND (c.created_at > sqlc.arg(after_created_at) OR c.id > sqlc.arg(after_id))
ORDER BY c.created_at, c.id
LIMIT sqlc.arg(max_rows);

-- name: UpdateCommentBody :exec
UPDATE comment
SET body_blob = sqlc.arg(body_blob), edited_at = sqlc.arg(edited_at), revision = revision + 1
WHERE id = sqlc.arg(id);

-- name: RemoveComment :exec
UPDATE comment
SET removed_at = sqlc.arg(removed_at), removed_by = sqlc.arg(removed_by), revision = revision + 1
WHERE id = sqlc.arg(id);
