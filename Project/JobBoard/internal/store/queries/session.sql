-- name: GetWebSessionAccount :one
SELECT a.id, a.name, a.kind, a.state, i.epoch
FROM account AS a, instance AS i
WHERE a.id = ? AND i.id = 1;

-- name: InsertWebSession :one
INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_seen_at, last_reauth_at, source_ip, user_agent)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetWebSessionByHash :one
SELECT w.id, w.account_id, w.epoch, w.created_at, w.expires_at, w.last_seen_at, w.revoked_at,
       a.name AS account_name, a.kind AS account_kind, a.state AS account_state,
       i.epoch AS instance_epoch
FROM web_session AS w
JOIN account AS a ON a.id = w.account_id
JOIN instance AS i ON i.id = 1
WHERE w.session_hash = ?;

-- name: GetWebSessionByID :one
SELECT w.id, w.account_id, w.epoch, w.created_at, w.expires_at, w.last_seen_at, w.revoked_at,
       a.name AS account_name, a.kind AS account_kind, a.state AS account_state,
       i.epoch AS instance_epoch
FROM web_session AS w
JOIN account AS a ON a.id = w.account_id
JOIN instance AS i ON i.id = 1
WHERE w.id = ?;

-- name: TouchWebSession :exec
UPDATE web_session
SET last_seen_at = ?
WHERE id = ?;

-- name: ReauthWebSession :execrows
UPDATE web_session
SET last_reauth_at = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: EndWebSession :exec
UPDATE web_session
SET revoked_at = ?
WHERE id = ? AND revoked_at IS NULL;
