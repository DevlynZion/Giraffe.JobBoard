-- name: CountTicketsInReview :one
SELECT COUNT(*) AS waiting, CAST(COALESCE(MIN(t.review_entered_at), 0) AS INTEGER) AS oldest_entered_at
FROM board AS b
JOIN ticket AS t ON t.board_id = b.id
WHERE t.stage = 'review' AND t.closed = 0 AND t.clearout_id IS NULL
  AND b.archived_at IS NULL AND b.deleted_at IS NULL;

-- name: GetLastSuccessfulBackupStart :one
SELECT CAST(COALESCE(MAX(started_at), 0) AS INTEGER) AS started_at
FROM backup
WHERE finished_at IS NOT NULL AND error IS NULL AND started_at <= sqlc.arg(now);

-- name: GetGithubBudget :one
SELECT rate_limit, rate_remaining, rate_reset_at
FROM github_state
WHERE id = 1;

-- name: ListClientVersionsInUse :many
SELECT CAST(t.last_client_version AS TEXT) AS version, COUNT(*) AS tokens
FROM api_token AS t
JOIN account AS a ON a.id = t.account_id
WHERE t.last_client_version IS NOT NULL
  AND t.revoked_at IS NULL
  AND (t.expires_at IS NULL OR t.expires_at > CAST(sqlc.arg(now) AS INTEGER))
  AND a.state = 'active'
GROUP BY t.last_client_version
ORDER BY tokens DESC, version;
