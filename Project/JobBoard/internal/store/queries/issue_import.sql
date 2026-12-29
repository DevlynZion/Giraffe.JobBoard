-- name: ListBoardIssueLinks :many
SELECT l.value
FROM ticket_link l
JOIN ticket t ON t.id = l.ticket_id
WHERE t.board_id = ? AND l.kind = 'issue';
