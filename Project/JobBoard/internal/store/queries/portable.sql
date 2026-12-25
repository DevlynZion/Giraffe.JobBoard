-- name: GetExportBoard :one
SELECT id
FROM board
WHERE key = ? AND deleted_at IS NULL;

-- name: FindPullRequest :one
SELECT id
FROM pull_request
WHERE repo_github_id = ? AND number = ?;

-- name: RecountImportedBlockers :exec
UPDATE ticket
SET unfinished_blockers = (
    SELECT COUNT(*)
    FROM dependency d
    JOIN ticket b ON b.id = d.blocker_id
    WHERE d.ticket_id = ticket.id AND b.stage <> 'done' AND b.closed = 0 AND b.clearout_id IS NULL
)
WHERE ticket.board_id > sqlc.arg(after_board_id);

-- name: ListImportedBoards :many
SELECT b.id, b.key, b.next_ticket_number, b.next_epic_number,
       CAST(COALESCE((SELECT MAX(t.number) FROM ticket t WHERE t.board_id = b.id), 0) AS INTEGER) AS last_ticket_number,
       CAST(COALESCE((SELECT MAX(e.number) FROM epic e WHERE e.board_id = b.id), 0) AS INTEGER) AS last_epic_number
FROM board b
WHERE b.id > sqlc.arg(after_board_id)
ORDER BY b.id;

-- name: ListImportedBoardMismatches :many
SELECT CAST('a ticket has a label of another board' AS TEXT) AS problem
FROM ticket_label x JOIN ticket t ON t.id = x.ticket_id JOIN label l ON l.id = x.label_id
WHERE t.board_id > sqlc.arg(after_board_id) AND l.board_id <> t.board_id
UNION
SELECT 'a claim names another board than its ticket'
FROM claim c JOIN ticket t ON t.id = c.ticket_id
WHERE t.board_id > sqlc.arg(after_board_id) AND c.board_id <> t.board_id
UNION
SELECT 'a review claim names another board than its ticket'
FROM review_claim c JOIN ticket t ON t.id = c.ticket_id
WHERE t.board_id > sqlc.arg(after_board_id) AND c.board_id <> t.board_id
UNION
SELECT 'an epic has a merge ticket of another board'
FROM epic e JOIN ticket t ON t.id = e.merge_ticket_id
WHERE e.board_id > sqlc.arg(after_board_id) AND t.board_id <> e.board_id
UNION
SELECT 'a ticket is in a clear-out of another board'
FROM ticket t JOIN clearout c ON c.id = t.clearout_id
WHERE t.board_id > sqlc.arg(after_board_id) AND c.board_id <> t.board_id
UNION
SELECT 'an epic is in a clear-out of another board'
FROM epic e JOIN clearout c ON c.id = e.clearout_id
WHERE e.board_id > sqlc.arg(after_board_id) AND c.board_id <> e.board_id
UNION
SELECT 'a history entry names a ticket of another board'
FROM activity a JOIN ticket t ON t.id = a.ticket_id
WHERE t.board_id > sqlc.arg(after_board_id) AND a.board_id IS NOT t.board_id
UNION
SELECT 'a history entry names an epic of another board'
FROM activity a JOIN epic e ON e.id = a.epic_id
WHERE e.board_id > sqlc.arg(after_board_id) AND a.board_id IS NOT e.board_id;
