-- name: AttachPullRequest :one
INSERT INTO pull_request (repo_github_id, number, url, state)
VALUES (?, ?, ?, 'open')
ON CONFLICT (repo_github_id, number) DO UPDATE SET url = excluded.url
RETURNING id;

-- name: SetLinkPullRequest :exec
UPDATE ticket_link
SET pull_request_id = ?
WHERE id = ?;

-- name: GetMemberSyncTicket :one
SELECT t.id, b.id AS board_id, b.key AS board_key, b.repo_owner, b.repo_name, b.repo_github_id, b.last_pr_sync_at, b.archived_at
FROM ticket t
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key)
  AND t.number = sqlc.arg(ticket_number)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: ListTicketPullRequests :many
SELECT l.id, l.value, p.repo_github_id, p.state, p.draft, p.review_decision, p.checks_status, p.head_ref, p.base_ref,
       p.head_from_fork, p.github_updated_at, p.synced_at, p.last_error, p.retry_after_at
FROM ticket_link l
LEFT JOIN pull_request p ON p.id = l.pull_request_id
WHERE l.ticket_id = ? AND l.kind = 'pr'
ORDER BY l.id;

-- name: ListUnattachedPullRequestLinks :many
SELECT l.id, l.value
FROM ticket t
JOIN ticket_link l ON l.ticket_id = t.id
LEFT JOIN pull_request p ON p.id = l.pull_request_id
WHERE t.board_id = sqlc.arg(board_id)
  AND t.clearout_id IS NULL
  AND l.kind = 'pr'
  AND (p.id IS NULL OR p.repo_github_id <> sqlc.arg(repo_github_id))
  AND lower(substr(l.value, 1, length(CAST(sqlc.arg(url_prefix) AS TEXT)))) = lower(CAST(sqlc.arg(url_prefix) AS TEXT))
ORDER BY l.id;

-- name: ListPullRequestsToSync :many
SELECT p.id, p.number, p.state, p.draft, p.review_decision, p.checks_status, p.head_ref, p.base_ref, p.head_from_fork, p.synced_at,
       CAST(MAX(t.id = CAST(sqlc.arg(ticket_id) AS INTEGER)) AS INTEGER) AS asked_for
FROM ticket t
JOIN ticket_link l ON l.ticket_id = t.id
JOIN pull_request p ON p.id = l.pull_request_id
WHERE t.board_id = sqlc.arg(board_id)
  AND t.clearout_id IS NULL
  AND p.repo_github_id = sqlc.arg(repo_github_id)
  AND (p.state = 'open' OR p.synced_at IS NULL OR t.id = CAST(sqlc.arg(ticket_id) AS INTEGER))
  AND (CAST(sqlc.arg(skip_forks) AS INTEGER) = 0 OR p.head_from_fork = 0)
  AND (p.synced_at IS NULL OR p.synced_at <= CAST(sqlc.arg(fresh_after) AS INTEGER) OR p.synced_at > CAST(sqlc.arg(now) AS INTEGER))
  AND COALESCE(p.retry_after_at, 0) <= CAST(sqlc.arg(now) AS INTEGER)
GROUP BY p.id
ORDER BY asked_for DESC, COALESCE(p.synced_at, 0), p.id;

-- name: SavePullRequestStatus :exec
UPDATE pull_request
SET state = ?, draft = ?, review_decision = ?, checks_status = ?, head_ref = ?, base_ref = ?, head_from_fork = ?,
    github_updated_at = ?, synced_at = ?, last_error = NULL, retry_after_at = NULL
WHERE id = ?;

-- name: SavePullRequestFailure :exec
UPDATE pull_request
SET last_error = ?, retry_after_at = ?
WHERE id = ?;

-- name: ListPullRequestTickets :many
SELECT DISTINCT l.pull_request_id, t.board_id, t.id AS ticket_id
FROM ticket_link l
JOIN ticket t ON t.id = l.ticket_id
JOIN board b ON b.id = t.board_id
WHERE l.pull_request_id IN (sqlc.slice(pull_request_ids))
  AND t.clearout_id IS NULL
  AND b.deleted_at IS NULL
ORDER BY t.board_id, t.id;

-- name: SaveBoardPullRequestSync :exec
UPDATE board
SET last_pr_sync_at = ?
WHERE id = ?;

-- name: SaveScheduledPullRequestSync :exec
INSERT INTO github_state (id, last_scheduled_sync_at)
VALUES (1, sqlc.arg(at))
ON CONFLICT (id) DO UPDATE SET last_scheduled_sync_at = excluded.last_scheduled_sync_at;

-- name: ListBoardsDueForPullRequestSync :many
SELECT b.id, b.key, b.repo_owner, b.repo_name, b.repo_github_id
FROM board b
LEFT JOIN board_setting bs ON bs.board_id = b.id AND bs.key = 'pr_sync_interval_ms'
LEFT JOIN instance_setting s ON s.key = 'pr_sync_interval_ms'
WHERE b.repo_github_id IS NOT NULL
  AND b.deleted_at IS NULL
  AND b.archived_at IS NULL
  AND CAST(COALESCE(bs.value, s.value, sqlc.arg(default_interval_ms)) AS INTEGER) > 0
  AND (b.last_pr_sync_at IS NULL
    OR b.last_pr_sync_at > CAST(sqlc.arg(now) AS INTEGER)
    OR b.last_pr_sync_at <= CAST(sqlc.arg(now) AS INTEGER) - CAST(COALESCE(bs.value, s.value, sqlc.arg(default_interval_ms)) AS INTEGER))
ORDER BY COALESCE(b.last_pr_sync_at, 0), b.id;
