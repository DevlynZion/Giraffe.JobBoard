-- name: PreviewClearoutTickets :one
SELECT COUNT(*) AS tickets,
       CAST(COALESCE(MIN(closed_at), 0) AS INTEGER) AS oldest_at,
       CAST(COALESCE(MAX(closed_at), 0) AS INTEGER) AS newest_at
FROM ticket
WHERE board_id = sqlc.arg(board_id) AND closed = 1 AND clearout_id IS NULL AND closed_at < sqlc.arg(before_at);

-- name: PreviewClearoutEpics :one
SELECT COUNT(*) AS epics,
       CAST(COALESCE(MIN(e.closed_at), 0) AS INTEGER) AS oldest_at,
       CAST(COALESCE(MAX(e.closed_at), 0) AS INTEGER) AS newest_at
FROM epic e
WHERE e.board_id = sqlc.arg(board_id) AND e.state = 'closed' AND e.clearout_id IS NULL AND e.closed_at < sqlc.arg(before_at)
  AND NOT EXISTS (
      SELECT 1 FROM ticket t
      WHERE t.epic_id = e.id
        AND (t.closed = 0 OR t.clearout_id IS NOT NULL OR t.closed_at IS NULL OR t.closed_at >= sqlc.arg(before_at))
  );

-- name: InsertClearout :one
INSERT INTO clearout (board_id, closed_before_at, step_up_id, backup_id, ticket_count, epic_count, created_at, created_by, purge_after_itime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: HideClearedEpics :execrows
UPDATE epic
SET clearout_id = sqlc.arg(clearout_id)
WHERE epic.board_id = sqlc.arg(board_id) AND epic.state = 'closed' AND epic.clearout_id IS NULL AND epic.closed_at < sqlc.arg(before_at)
  AND NOT EXISTS (
      SELECT 1 FROM ticket t
      WHERE t.epic_id = epic.id
        AND (t.closed = 0 OR t.clearout_id IS NOT NULL OR t.closed_at IS NULL OR t.closed_at >= sqlc.arg(before_at))
  );

-- name: HideClearedTickets :execrows
UPDATE ticket
SET clearout_id = sqlc.arg(clearout_id)
WHERE board_id = sqlc.arg(board_id) AND closed = 1 AND clearout_id IS NULL AND closed_at < sqlc.arg(before_at);

-- name: RecountClearedBlockers :exec
UPDATE ticket
SET unfinished_blockers = (
    SELECT COUNT(*)
    FROM dependency d
    JOIN ticket b ON b.id = d.blocker_id
    WHERE d.ticket_id = ticket.id AND b.stage <> 'done' AND b.closed = 0
      AND (b.clearout_id IS NULL OR b.clearout_id = sqlc.arg(restoring_id))
)
WHERE ticket.id IN (
    SELECT p.ticket_id
    FROM dependency p
    JOIN ticket c ON c.id = p.blocker_id
    WHERE c.clearout_id = sqlc.arg(clearout_id)
);

-- name: GetMemberClearout :one
SELECT c.*, b.key AS board_key
FROM clearout c
JOIN board b ON b.id = c.board_id
JOIN board_member m ON m.board_id = b.id
WHERE c.id = sqlc.arg(id) AND m.account_id = sqlc.arg(account_id) AND b.deleted_at IS NULL;

-- name: CountClearedRows :one
SELECT (SELECT COUNT(*) FROM ticket t WHERE t.clearout_id = sqlc.arg(clearout_id)) AS tickets,
       (SELECT COUNT(*) FROM epic e WHERE e.clearout_id = sqlc.arg(clearout_id)) AS epics;

-- name: UndoClearout :execrows
UPDATE clearout
SET undone_at = ?, undone_by = ?
WHERE id = ? AND undone_at IS NULL AND purged_at IS NULL;

-- name: RestoreClearedEpics :exec
UPDATE epic
SET clearout_id = NULL
WHERE clearout_id = ?;

-- name: RestoreClearedTickets :exec
UPDATE ticket
SET clearout_id = NULL,
    is_merge_ticket = CASE WHEN EXISTS (SELECT 1 FROM epic e WHERE e.merge_ticket_id = ticket.id) THEN ticket.is_merge_ticket ELSE 0 END
WHERE ticket.clearout_id = ?;

-- name: ListClearoutsToPurge :many
SELECT id, board_id
FROM clearout
WHERE purged_at IS NULL AND undone_at IS NULL AND purge_after_itime <= sqlc.arg(now_itime)
ORDER BY id;

-- name: DeleteClearedTickets :execrows
DELETE FROM ticket
WHERE id IN (SELECT t.id FROM ticket t WHERE t.clearout_id = sqlc.arg(clearout_id) LIMIT sqlc.arg(max_rows));

-- name: DeleteClearedEpics :execrows
DELETE FROM epic
WHERE id IN (SELECT e.id FROM epic e WHERE e.clearout_id = sqlc.arg(clearout_id) LIMIT sqlc.arg(max_rows));

-- name: FinishClearout :one
UPDATE clearout
SET purged_at = ?
WHERE id = ? AND undone_at IS NULL AND purged_at IS NULL
RETURNING ticket_count, epic_count;

-- name: LastActivityID :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) AS id
FROM activity;

-- name: ListTextsOnlyHistoryMayUse :many
SELECT b.hash
FROM text_blob b
WHERE NOT EXISTS (SELECT 1 FROM ticket t WHERE t.description_blob = b.hash)
  AND NOT EXISTS (SELECT 1 FROM comment c WHERE c.body_blob = b.hash)
  AND b.hash NOT IN (SELECT e.description_blob FROM epic e WHERE e.description_blob IS NOT NULL);

-- name: ListTextEntriesAfter :many
SELECT id, old_value, new_value
FROM activity
WHERE id > sqlc.arg(after_id)
  AND (instr(old_value, '"blob":"') > 0 OR instr(new_value, '"blob":"') > 0)
ORDER BY id
LIMIT sqlc.arg(max_rows);

-- name: DeleteTextWithoutOwner :execrows
DELETE FROM text_blob
WHERE hash = sqlc.arg(hash)
  AND NOT EXISTS (SELECT 1 FROM ticket t WHERE t.description_blob = sqlc.arg(hash))
  AND NOT EXISTS (SELECT 1 FROM comment c WHERE c.body_blob = sqlc.arg(hash))
  AND NOT EXISTS (SELECT 1 FROM epic e WHERE e.description_blob = sqlc.arg(hash));

-- name: ListRecentClearouts :many
SELECT c.id, c.closed_before_at, c.ticket_count, c.epic_count, c.created_at, c.purge_after_itime, c.undone_at,
       CAST(COALESCE(maker.name, '') AS TEXT) AS created_by_name,
       CAST(COALESCE(undoer.name, '') AS TEXT) AS undone_by_name
FROM clearout c
LEFT JOIN account maker ON maker.id = c.created_by
LEFT JOIN account undoer ON undoer.id = c.undone_by
WHERE c.board_id = sqlc.arg(board_id)
ORDER BY c.id DESC
LIMIT sqlc.arg(max_rows);
