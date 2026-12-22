-- name: ListAvailableTickets :many
SELECT t.id
FROM ticket t
WHERE t.board_id = sqlc.arg(board_id)
  AND t.stage = 'ready' AND t.closed = 0
  AND t.unfinished_blockers = 0 AND t.clearout_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = t.id)
  AND t.id IN (
      SELECT x.id FROM ticket x WHERE x.id IN (sqlc.slice(ticket_ids))
      UNION
      SELECT m.ticket_id FROM dependency m WHERE m.blocker_id IN (sqlc.slice(moved_ids))
      UNION
      SELECT d.ticket_id
      FROM dependency d
      JOIN ticket b ON b.id = d.blocker_id
      WHERE d.blocker_id IN (sqlc.slice(closed_ids)) AND b.stage <> 'done'
  )
ORDER BY t.priority, t."rank", t.created_at;

-- name: ListReturnedAuthors :many
SELECT DISTINCT c.account_id
FROM claim c
JOIN ticket t ON t.id = c.ticket_id
JOIN account a ON a.id = c.account_id
WHERE c.board_id = sqlc.arg(board_id)
  AND c.kind = 'claim' AND c.agent_session_id IS NULL AND a.kind = 'agent'
  AND t.stage = 'in_progress' AND t.closed = 0 AND t.clearout_id IS NULL
  AND t.id IN (sqlc.slice(ticket_ids));

-- name: CallerStillSignedIn :one
SELECT CAST(COUNT(*) AS INTEGER) AS active
FROM account a
WHERE a.id = sqlc.arg(account_id) AND a.state = 'active'
  AND (CAST(sqlc.arg(token_id) AS INTEGER) = 0 OR EXISTS (
      SELECT 1 FROM api_token k
      WHERE k.id = sqlc.arg(token_id) AND k.revoked_at IS NULL
        AND (k.expires_at IS NULL OR k.expires_at > CAST(sqlc.arg(now) AS INTEGER))))
  AND (CAST(sqlc.arg(session_id) AS INTEGER) = 0 OR EXISTS (
      SELECT 1 FROM web_session s
      WHERE s.id = sqlc.arg(session_id) AND s.revoked_at IS NULL AND s.expires_at > CAST(sqlc.arg(now) AS INTEGER)));
