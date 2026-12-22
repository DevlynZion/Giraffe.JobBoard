-- name: InsertCLISignIn :exec
INSERT INTO cli_signin (public_id, poll_secret_hash, user_code, client_label, status, created_at, expires_at)
VALUES (?, ?, ?, ?, 'pending', ?, ?);

-- name: GetCLISignIn :one
SELECT c.id, c.public_id, c.poll_secret_hash, c.user_code, c.client_label, c.status, c.expires_at,
       c.approved_by, c.approved_session_id,
       a.name AS approved_by_name, w.epoch AS session_epoch, i.epoch AS instance_epoch
FROM cli_signin AS c
JOIN instance AS i ON i.id = 1
LEFT JOIN account AS a ON a.id = c.approved_by
LEFT JOIN web_session AS w ON w.id = c.approved_session_id
WHERE c.public_id = ?;

-- name: ApproveCLISignIn :execrows
UPDATE cli_signin
SET status = 'approved', approved_by = ?, approved_session_id = ?
WHERE id = ? AND status = 'pending';

-- name: RejectCLISignIn :execrows
UPDATE cli_signin
SET status = 'rejected'
WHERE id = ? AND status = 'pending';

-- name: CollectCLISignIn :execrows
UPDATE cli_signin
SET status = 'collected', token_id = ?
WHERE id = ? AND status = 'approved';
