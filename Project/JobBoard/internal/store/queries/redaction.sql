-- name: GetRedactionComment :one
SELECT c.id, c.body_blob, c.revision, c.redacted_at, a.name AS author,
       t.id AS ticket_id, t.number AS ticket_number, b.id AS board_id, b.key AS board_key
FROM comment c
JOIN account a ON a.id = c.account_id
JOIN ticket t ON t.id = c.ticket_id
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE c.id = sqlc.arg(id)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: GetRedactionEpic :one
SELECT e.id, e.board_id, b.key AS board_key, e.description_blob
FROM epic e
JOIN board b ON b.id = e.board_id
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key)
  AND e.number = sqlc.arg(epic_number)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND e.clearout_id IS NULL;

-- name: GetRedactionEntry :one
SELECT v.*, b.key AS board_key, t.number AS ticket_number, t.epic_id AS ticket_epic_id, e.number AS epic_number
FROM activity v
LEFT JOIN board b ON b.id = v.board_id
LEFT JOIN ticket t ON t.id = v.ticket_id
LEFT JOIN epic e ON e.id = v.epic_id
WHERE v.id = sqlc.arg(id)
  AND (v.board_id IS NULL OR (
      b.deleted_at IS NULL
      AND EXISTS (SELECT 1 FROM board_member m WHERE m.board_id = v.board_id AND m.account_id = sqlc.arg(account_id))
  ))
  AND t.clearout_id IS NULL
  AND e.clearout_id IS NULL;

-- name: ListCommentEntries :many
SELECT *
FROM activity
WHERE ticket_id = sqlc.arg(ticket_id)
  AND field = 'comment'
  AND redacted_at IS NULL
  AND (json_extract(old_value, '$.id') = CAST(sqlc.arg(comment_id) AS INTEGER) OR json_extract(new_value, '$.id') = CAST(sqlc.arg(comment_id) AS INTEGER))
ORDER BY id;

-- name: ListTicketTextEntries :many
SELECT *
FROM activity
WHERE ticket_id = sqlc.arg(ticket_id)
  AND field IS NOT 'comment'
  AND redacted_at IS NULL
  AND (instr(old_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0 OR instr(new_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0)
ORDER BY id;

-- name: ListEpicTextEntries :many
SELECT *
FROM activity
WHERE epic_id = sqlc.arg(epic_id)
  AND ticket_id IS NULL
  AND redacted_at IS NULL
  AND (instr(old_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0 OR instr(new_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0)
ORDER BY id;

-- name: RedactComment :exec
UPDATE comment
SET body_blob = sqlc.arg(body_blob), redacted_at = sqlc.arg(redacted_at), redacted_by = sqlc.arg(redacted_by),
    redaction_reason = sqlc.arg(redaction_reason), revision = revision + 1
WHERE id = sqlc.arg(id);

-- name: RedactTicketDescription :one
UPDATE ticket
SET description_blob = sqlc.arg(description_blob), revision = revision + 1,
    updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id)
RETURNING revision;

-- name: RedactEpicDescription :one
UPDATE epic
SET description_blob = sqlc.arg(description_blob), revision = revision + 1,
    updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id)
RETURNING revision;

-- name: RedactActivity :exec
UPDATE activity
SET old_value = CASE WHEN old_value IS NULL THEN NULL ELSE CAST(sqlc.arg(value) AS TEXT) END,
    new_value = CASE WHEN new_value IS NULL THEN NULL ELSE CAST(sqlc.arg(value) AS TEXT) END,
    message = sqlc.arg(message),
    redacted_at = sqlc.arg(redacted_at),
    redacted_by = sqlc.arg(redacted_by)
WHERE id = sqlc.arg(id);

-- name: DeleteUnreferencedText :exec
DELETE FROM text_blob
WHERE hash = sqlc.arg(hash)
  AND NOT EXISTS (SELECT 1 FROM ticket WHERE description_blob = sqlc.arg(hash))
  AND NOT EXISTS (SELECT 1 FROM epic WHERE description_blob = sqlc.arg(hash))
  AND NOT EXISTS (SELECT 1 FROM comment WHERE body_blob = sqlc.arg(hash))
  AND NOT EXISTS (
      SELECT 1 FROM activity
      WHERE instr(old_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0 OR instr(new_value, CAST(sqlc.arg(blob_ref) AS TEXT)) > 0
  );

-- name: VoidStoredResponsesAbout :exec
UPDATE idempotency_key
SET request_hash = zeroblob(32), response = 'null'
WHERE instr(response, CAST(sqlc.arg(quoted_ref) AS TEXT)) > 0;

-- name: VoidStoredResponsesAt :exec
UPDATE idempotency_key
SET request_hash = zeroblob(32), response = 'null'
WHERE account_id = sqlc.arg(account_id) AND created_at = sqlc.arg(created_at);

-- name: PruneBoardEventsUntil :exec
DELETE FROM board_event
WHERE board_event.board_id = sqlc.arg(board_id)
  AND board_event.seq <= (
      SELECT MAX(p.seq) FROM board_event p WHERE p.board_id = sqlc.arg(board_id) AND p.at <= sqlc.arg(until_at)
  );

-- name: CompactTicketSearch :exec
INSERT INTO ticket_fts (ticket_fts) VALUES ('optimize');
