-- name: GetGithubState :one
SELECT rate_limit, rate_remaining, rate_reset_at, retry_after_at
FROM github_state
WHERE id = 1;

-- name: SaveGithubRate :exec
INSERT INTO github_state (id, rate_limit, rate_remaining, rate_reset_at)
VALUES (1, sqlc.arg(rate_limit), sqlc.arg(rate_remaining), sqlc.arg(rate_reset_at))
ON CONFLICT (id) DO UPDATE SET
    rate_limit = excluded.rate_limit,
    rate_remaining = excluded.rate_remaining,
    rate_reset_at = excluded.rate_reset_at;

-- name: SaveGithubRetryAfter :exec
INSERT INTO github_state (id, retry_after_at)
VALUES (1, sqlc.arg(retry_after_at))
ON CONFLICT (id) DO UPDATE SET
    retry_after_at = MAX(COALESCE(retry_after_at, 0), excluded.retry_after_at);
