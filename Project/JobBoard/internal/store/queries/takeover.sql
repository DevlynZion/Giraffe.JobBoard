-- name: GetLiveClaim :one
SELECT c.account_id, a.name, a.kind AS account_kind, c.claimed_at, c.last_seen_at
FROM claim c
JOIN account a ON a.id = c.account_id
WHERE c.ticket_id = ? AND c.kind = 'claim';

-- name: GetTakeoverFrom :one
SELECT a.name, c.claimed_at
FROM claim c
JOIN account a ON a.id = c.account_id
WHERE c.ticket_id = sqlc.arg(ticket_id)
  AND c.kind = 'claim'
  AND c.account_id <> CAST(sqlc.arg(account_id) AS INTEGER)
  AND (
      EXISTS (
          SELECT 1 FROM agent_session s
          WHERE s.ticket_id = c.ticket_id
            AND s.account_id = CAST(sqlc.arg(account_id) AS INTEGER)
            AND s.end_reason = 'taken_over'
            AND s.ended_at = c.claimed_at
      )
      OR c.taken_over_from = CAST(sqlc.arg(account_id) AS INTEGER) AND 'claim.takeover' = (
          SELECT v.action FROM activity v
          WHERE v.ticket_id = c.ticket_id AND v.action IN ('claim.acquire', 'claim.takeover')
          ORDER BY v.id DESC
          LIMIT 1
      )
  );

-- name: GetStaleHolder :one
SELECT a.id AS account_id, a.name, stale.at AS stale_at
FROM activity stale
JOIN activity acquired ON acquired.id = (
    SELECT MAX(h.id) FROM activity h
    WHERE h.ticket_id = stale.ticket_id AND h.action = 'claim.acquire'
)
JOIN account a ON a.id = acquired.actor_id
WHERE stale.action = 'claim.stale'
  AND stale.id = (
      SELECT MAX(v.id) FROM activity v
      WHERE v.ticket_id = ?
        AND v.action IN ('claim.acquire', 'claim.takeover', 'claim.release', 'claim.stale', 'review.request_changes')
  );
