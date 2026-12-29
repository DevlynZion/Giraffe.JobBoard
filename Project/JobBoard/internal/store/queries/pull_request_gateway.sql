-- name: ListBoardsToPoll :many
SELECT b.id, b.key, b.repo_owner, b.repo_name, b.repo_github_id
FROM board b
WHERE b.repo_github_id IS NOT NULL
  AND b.deleted_at IS NULL
  AND b.archived_at IS NULL
ORDER BY b.id;
