-- name: GetMemberEventBoard :one
SELECT b.id, b.key
FROM board b
JOIN board_member m ON m.board_id = b.id
WHERE b.key = ? AND m.account_id = ? AND b.deleted_at IS NULL;

-- name: IsEventBoardMember :one
SELECT EXISTS (
  SELECT 1
  FROM board b
  JOIN board_member m ON m.board_id = b.id
  WHERE b.id = ? AND m.account_id = ? AND b.deleted_at IS NULL
);

-- name: GetBoardEventHead :one
SELECT event_seq
FROM board
WHERE id = ?;

-- name: GetOldestBoardEventSeq :one
SELECT seq
FROM board_event
WHERE board_id = ?
ORDER BY seq
LIMIT 1;

-- name: ListBoardEventsAfter :many
SELECT seq, at, entity, entity_id, change
FROM board_event
WHERE board_id = sqlc.arg(board_id) AND seq > sqlc.arg(after_seq) AND seq <= sqlc.arg(up_to_seq)
ORDER BY seq
LIMIT sqlc.arg(max_rows);

-- name: GetEventTicketID :one
SELECT id
FROM ticket
WHERE board_id = ? AND number = ?;

-- name: GetEventEpicID :one
SELECT id
FROM epic
WHERE board_id = ? AND number = ?;
