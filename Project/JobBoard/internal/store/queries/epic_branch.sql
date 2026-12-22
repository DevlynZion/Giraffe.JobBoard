-- name: SetEpicBranch :execrows
UPDATE epic
SET branch = sqlc.arg(branch),
    base_branch = sqlc.arg(base_branch),
    merge_ticket_id = sqlc.arg(merge_ticket_id),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(revision);

-- name: ListInheritingTickets :many
SELECT number
FROM ticket
WHERE epic_id = ? AND is_merge_ticket = 0 AND base_branch_source <> 'manual' AND clearout_id IS NULL
ORDER BY number;

-- name: ListMergeBlockers :many
SELECT number, CAST(stage = 'done' OR closed = 1 AS INTEGER) AS finished
FROM ticket
WHERE epic_id = ? AND is_merge_ticket = 0 AND clearout_id IS NULL
ORDER BY number;

-- name: InsertMergeBlockers :exec
INSERT INTO dependency (ticket_id, blocker_id, board_id, automatic, created_at, created_by)
SELECT CAST(sqlc.arg(merge_ticket_id) AS INTEGER), t.id, t.board_id, 1, CAST(sqlc.arg(created_at) AS INTEGER), sqlc.narg(created_by)
FROM ticket t
WHERE t.epic_id = sqlc.arg(epic_id) AND t.is_merge_ticket = 0 AND t.clearout_id IS NULL;

-- name: UpsertMergeBlocker :exec
INSERT INTO dependency (ticket_id, blocker_id, board_id, automatic, created_at, created_by)
VALUES (?, ?, ?, 1, ?, ?)
ON CONFLICT (ticket_id, blocker_id) DO UPDATE SET automatic = 1;

-- name: DeleteMergeBlockers :exec
DELETE FROM dependency
WHERE ticket_id = ? AND automatic = 1;

-- name: SetTicketBaseBranch :exec
UPDATE ticket
SET base_branch = sqlc.arg(base_branch), base_branch_source = sqlc.arg(base_branch_source)
WHERE id = sqlc.arg(id);

-- name: RetireMergeTicket :exec
UPDATE ticket
SET is_merge_ticket = 0
WHERE id = ?;

-- name: GetEpicState :one
SELECT number, state, revision
FROM epic
WHERE id = ?;
