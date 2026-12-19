-- name: GetIdempotencyKey :one
SELECT request_hash, status, response
FROM idempotency_key
WHERE account_id = ? AND request_key = ?;

-- name: InsertIdempotencyKey :exec
INSERT INTO idempotency_key (account_id, request_key, request_hash, status, response, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: InsertActivity :exec
INSERT INTO activity (board_id, ticket_id, epic_id, at, actor_id, interface, token_id, session_id, action, field, old_value, new_value, message)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertTextBlob :exec
INSERT INTO text_blob (hash, content, created_at)
VALUES (?, ?, ?)
ON CONFLICT (hash) DO NOTHING;

-- name: NextBoardEventSeq :one
UPDATE board
SET event_seq = event_seq + 1
WHERE id = ?
RETURNING event_seq;

-- name: InsertBoardEvent :exec
INSERT INTO board_event (board_id, seq, at, entity, entity_id, change)
VALUES (?, ?, ?, ?, ?, ?);

-- name: BumpTicketRevision :one
UPDATE ticket
SET revision = revision + 1
WHERE id = ?
RETURNING revision;
