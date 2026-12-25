-- name: InsertAccount :one
INSERT INTO account (name, name_skeleton, display_name, kind, agent_product_id, enrolled_via, invited_via, created_at, last_active_itime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, (SELECT clock_itime FROM instance))
RETURNING id;

-- name: GetAccount :one
SELECT *
FROM account
WHERE id = ?;

-- name: GetAccountByName :one
SELECT *
FROM account
WHERE name = ?;

-- name: FindAccountNameClashes :many
SELECT name
FROM account
WHERE name = sqlc.arg(name) OR name_skeleton = sqlc.arg(name_skeleton)
ORDER BY id;

-- name: ListAccounts :many
SELECT *
FROM account
WHERE CAST(sqlc.arg(include_disabled) AS INTEGER) = 1 OR state = 'active'
ORDER BY name;

-- name: ListAccountPage :many
SELECT sqlc.embed(a), CAST(COALESCE(d.name, '') AS TEXT) AS disabled_by_name
FROM account a
LEFT JOIN account d ON d.id = a.disabled_by
WHERE a.name > sqlc.arg(after_name)
  AND (CAST(sqlc.arg(include_disabled) AS INTEGER) = 1 OR a.state = 'active')
ORDER BY a.name
LIMIT sqlc.arg(max_rows);

-- name: DisableAccount :execrows
UPDATE account
SET state = 'disabled', disabled_at = ?, disabled_by = ?, disabled_reason = ?
WHERE id = ? AND state = 'active';

-- name: EnableAccount :execrows
UPDATE account
SET state = 'active', disabled_at = NULL, disabled_by = NULL, disabled_reason = NULL,
    last_active_itime = COALESCE((SELECT clock_itime FROM instance), last_active_itime)
WHERE account.id = ? AND account.state = 'disabled';

-- name: ListTicketsAssignedTo :many
SELECT id, board_id, epic_id
FROM ticket
WHERE assignee_id = ?
ORDER BY id;

-- name: ClearTicketAssignee :exec
UPDATE ticket
SET assignee_id = NULL, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: AiProductExists :one
SELECT EXISTS (SELECT 1 FROM ai_product WHERE id = ?) AS found;

-- name: InvitationExists :one
SELECT EXISTS (SELECT 1 FROM invitation WHERE id = ?) AS found;

-- name: EnrollmentCredentialExists :one
SELECT EXISTS (SELECT 1 FROM enrollment_credential WHERE id = ?) AS found;

-- name: CountActiveHumans :one
SELECT count(*)
FROM account
WHERE kind = 'human' AND state = 'active';
