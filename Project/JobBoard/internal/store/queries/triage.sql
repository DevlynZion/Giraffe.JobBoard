-- name: GetBoardMemberByName :one
SELECT a.id, a.name, a.kind, m.triage
FROM board_member m
JOIN account a ON a.id = m.account_id
WHERE m.board_id = sqlc.arg(board_id) AND a.name = sqlc.arg(name);

-- name: SetMemberTriage :exec
UPDATE board_member
SET triage = sqlc.arg(triage)
WHERE board_id = sqlc.arg(board_id) AND account_id = sqlc.arg(account_id);
