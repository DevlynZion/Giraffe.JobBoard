-- name: GetTicketBlocker :one
SELECT d.blocker_id, d.automatic
FROM dependency d
JOIN ticket b ON b.id = d.blocker_id
WHERE d.ticket_id = sqlc.arg(ticket_id)
  AND b.number = sqlc.arg(blocker_number)
  AND b.clearout_id IS NULL;

-- name: DependsOn :one
WITH RECURSIVE upstream (blocker_id) AS (
    SELECT CAST(sqlc.arg(ticket_id) AS INTEGER)
    UNION
    SELECT d.blocker_id
    FROM upstream u
    JOIN dependency d ON d.ticket_id = u.blocker_id
)
SELECT CAST(COUNT(*) AS INTEGER) AS matches
FROM ticket t
WHERE t.id = sqlc.arg(upstream_id) AND t.id IN (SELECT upstream.blocker_id FROM upstream);

-- name: InsertDependency :exec
INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at, created_by)
VALUES (?, ?, ?, ?, ?);

-- name: DeleteDependency :exec
DELETE FROM dependency
WHERE ticket_id = ? AND blocker_id = ?;

-- name: RecountUnfinishedBlockers :exec
UPDATE ticket
SET unfinished_blockers = (
    SELECT COUNT(*)
    FROM dependency d
    JOIN ticket b ON b.id = d.blocker_id
    WHERE d.ticket_id = ticket.id AND b.stage <> 'done' AND b.closed = 0 AND b.clearout_id IS NULL
)
WHERE ticket.id = sqlc.arg(ticket_id)
   OR ticket.id IN (SELECT p.ticket_id FROM dependency p WHERE p.blocker_id = sqlc.arg(ticket_id));
