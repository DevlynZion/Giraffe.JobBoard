-- name: ListPullRequestsOfTickets :many
SELECT l.id, l.ticket_id, l.value, p.state, p.draft, p.review_decision, p.checks_status, p.synced_at
FROM ticket_link l
LEFT JOIN pull_request p ON p.id = l.pull_request_id
WHERE l.ticket_id IN (sqlc.slice(ticket_ids))
  AND l.kind = 'pr'
ORDER BY l.ticket_id, l.id;
