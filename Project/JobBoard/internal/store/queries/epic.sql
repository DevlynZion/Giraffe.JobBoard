-- name: GetEpicBoard :one
SELECT b.id, b.key, b.next_epic_number
FROM board b
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key) AND m.account_id = sqlc.arg(account_id) AND b.deleted_at IS NULL;

-- name: TakeEpicNumber :execrows
UPDATE board
SET next_epic_number = next_epic_number + 1
WHERE id = ? AND next_epic_number = ?;

-- name: InsertEpic :one
INSERT INTO epic (board_id, number, title, description_blob, colour, created_at, created_by, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetMemberEpic :one
SELECT e.id, e.board_id, b.key AS board_key, e.number, e.title, e.description_blob, e.colour, e.state, e.revision,
       e.created_at, cb.name AS created_by_name, e.updated_at, ub.name AS updated_by_name, e.closed_at, xb.name AS closed_by_name,
       e.branch, CAST(COALESCE(e.base_branch, b.default_branch) AS TEXT) AS base_branch,
       mt.id AS merge_id, mt.number AS merge_number, mt.stage AS merge_stage, mt.closed AS merge_closed, mt.unfinished_blockers AS merge_blockers
FROM epic e
JOIN board b ON b.id = e.board_id
JOIN board_member m ON m.board_id = b.id
LEFT JOIN account cb ON cb.id = e.created_by
LEFT JOIN account ub ON ub.id = e.updated_by
LEFT JOIN account xb ON xb.id = e.closed_by
LEFT JOIN ticket mt ON mt.id = e.merge_ticket_id AND mt.clearout_id IS NULL
WHERE b.key = sqlc.arg(key)
  AND e.number = sqlc.arg(epic_number)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND e.clearout_id IS NULL;

-- name: ListBoardEpics :many
SELECT e.id, e.board_id, b.key AS board_key, e.number, e.title, e.description_blob, e.colour, e.state, e.revision,
       e.created_at, cb.name AS created_by_name, e.updated_at, ub.name AS updated_by_name, e.closed_at, xb.name AS closed_by_name,
       e.branch, CAST(COALESCE(e.base_branch, b.default_branch) AS TEXT) AS base_branch,
       mt.id AS merge_id, mt.number AS merge_number, mt.stage AS merge_stage, mt.closed AS merge_closed, mt.unfinished_blockers AS merge_blockers
FROM epic e
JOIN board b ON b.id = e.board_id
LEFT JOIN account cb ON cb.id = e.created_by
LEFT JOIN account ub ON ub.id = e.updated_by
LEFT JOIN account xb ON xb.id = e.closed_by
LEFT JOIN ticket mt ON mt.id = e.merge_ticket_id AND mt.clearout_id IS NULL
WHERE e.board_id = sqlc.arg(board_id)
  AND e.clearout_id IS NULL
  AND (e.state = 'closed') >= CAST(sqlc.arg(after_closed) AS INTEGER)
  AND ((e.state = 'closed') > CAST(sqlc.arg(after_closed) AS INTEGER)
      OR e.updated_at < sqlc.arg(before_updated_at)
      OR (e.updated_at = sqlc.arg(before_updated_at) AND e.id < sqlc.arg(before_id)))
ORDER BY (e.state = 'closed'), e.updated_at DESC, e.id DESC
LIMIT sqlc.arg(max_rows);

-- name: CountEpicTickets :many
SELECT epic_id, stage, closed,
       CAST(COUNT(*) AS INTEGER) AS tickets,
       CAST(SUM(closed = 0 AND unfinished_blockers > 0) AS INTEGER) AS blocked,
       CAST(SUM(closed = 0 AND attention = 1) AS INTEGER) AS flagged
FROM ticket
WHERE epic_id IN (sqlc.slice(epic_ids)) AND clearout_id IS NULL
GROUP BY epic_id, stage, closed;

-- name: ListOpenEpicTickets :many
SELECT t.number, CAST(t.stage = 'review' OR EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = t.id) AS INTEGER) AS held
FROM ticket t
WHERE t.epic_id = ? AND t.closed = 0 AND t.clearout_id IS NULL
ORDER BY t.is_merge_ticket, t.number;

-- name: EpicHasTickets :one
SELECT CAST(EXISTS (SELECT 1 FROM ticket WHERE epic_id = ?) AS INTEGER) AS has_tickets;

-- name: UpdateEpicFields :execrows
UPDATE epic
SET title = sqlc.arg(title),
    description_blob = sqlc.arg(description_blob),
    colour = sqlc.arg(colour),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(revision);

-- name: CloseEpic :execrows
UPDATE epic
SET state = 'closed',
    closed_at = sqlc.arg(closed_at),
    closed_by = sqlc.arg(closed_by),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND state = 'open';

-- name: ReopenEpic :execrows
UPDATE epic
SET state = 'open',
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND state = 'closed';

-- name: DeleteEpic :execrows
DELETE FROM epic
WHERE id = ?;

-- name: GetBoardEpic :one
SELECT e.id, e.state, e.branch, mt.id AS merge_ticket_id, mt.number AS merge_ticket_number
FROM epic e
LEFT JOIN ticket mt ON mt.id = e.merge_ticket_id AND mt.clearout_id IS NULL
WHERE e.board_id = ? AND e.number = ? AND e.clearout_id IS NULL;

-- name: SetTicketEpic :exec
UPDATE ticket
SET epic_id = sqlc.arg(epic_id), updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);

-- name: TouchEpic :exec
UPDATE epic
SET updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);
