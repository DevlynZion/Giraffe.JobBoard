-- name: ListIdleAgents :many
SELECT a.*
FROM account AS a INDEXED BY account_idle
WHERE a.kind = 'agent'
  AND a.state = 'active'
  AND a.last_active_itime <= CAST(sqlc.arg(idle_since_itime) AS INTEGER)
  AND NOT EXISTS (SELECT 1 FROM claim AS c WHERE c.account_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM review_claim AS r WHERE r.account_id = a.id)
ORDER BY a.last_active_itime, a.id
LIMIT sqlc.arg(max_rows);

-- name: GetIdleAgent :one
SELECT a.*
FROM account AS a
WHERE a.id = sqlc.arg(id)
  AND a.kind = 'agent'
  AND a.state = 'active'
  AND a.last_active_itime <= CAST(sqlc.arg(idle_since_itime) AS INTEGER)
  AND NOT EXISTS (SELECT 1 FROM claim AS c WHERE c.account_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM review_claim AS r WHERE r.account_id = a.id);
