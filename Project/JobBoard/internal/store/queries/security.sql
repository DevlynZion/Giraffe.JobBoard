-- name: InsertSecurityEvent :exec
INSERT INTO security_event (at, event, account_id, account_name, token_id, session_id, interface, source_ip, board_key, details)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListSecurityEvents :many
SELECT id, at, event, account_id, account_name, token_id, session_id, interface, source_ip, board_key, details
FROM security_event
ORDER BY at, id;

-- name: InsertRevokedCredential :exec
INSERT INTO revoked_credential (kind, ref, revoked_at)
VALUES (?, ?, ?)
ON CONFLICT (kind, ref) DO NOTHING;

-- name: ListRevokedCredentials :many
SELECT kind, ref, revoked_at
FROM revoked_credential
ORDER BY kind, ref;

-- name: UpsertAccountState :exec
INSERT INTO account_state (account_name, state, changed_at, reason)
VALUES (?, ?, ?, ?)
ON CONFLICT (account_name) DO UPDATE SET
    state = excluded.state,
    changed_at = excluded.changed_at,
    reason = excluded.reason;

-- name: ListAccountStates :many
SELECT account_name, state, changed_at, reason
FROM account_state
ORDER BY account_name;

-- name: GetCounterHighWater :one
SELECT CAST(COALESCE(MAX(high_water), 0) AS INTEGER) AS high_water
FROM counter_high_water
WHERE board_key = ? AND kind = ?;

-- name: UpsertCounterHighWater :exec
INSERT INTO counter_high_water (board_key, kind, high_water)
VALUES (?, ?, ?)
ON CONFLICT (board_key, kind) DO UPDATE SET
    high_water = excluded.high_water
WHERE excluded.high_water > counter_high_water.high_water;

-- name: ListCounterHighWaters :many
SELECT board_key, kind, high_water
FROM counter_high_water
ORDER BY board_key, kind;

-- name: GetAccountState :one
SELECT account_name, state, changed_at, reason
FROM account_state
WHERE account_name = ?;
