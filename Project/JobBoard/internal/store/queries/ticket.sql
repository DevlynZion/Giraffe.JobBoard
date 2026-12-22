-- name: GetTicketBoard :one
SELECT b.id, b.key, b.default_branch, b.next_ticket_number, m.triage
FROM board b
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key) AND m.account_id = sqlc.arg(account_id) AND b.deleted_at IS NULL;

-- name: TakeTicketNumber :execrows
UPDATE board
SET next_ticket_number = next_ticket_number + 1
WHERE id = ? AND next_ticket_number = ?;

-- name: LastTicketRank :one
SELECT CAST(COALESCE(MAX("rank"), '') AS TEXT) AS last_rank
FROM ticket
WHERE board_id = ? AND stage = ?;

-- name: InsertTicket :one
INSERT INTO ticket (
    board_id, number, title, description_blob, stage, priority, "rank", branch, base_branch, base_branch_source, epic_id, is_merge_ticket,
    approved_at, approved_by, created_at, created_by, updated_at, updated_by
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetMemberTicket :one
SELECT t.*, b.key AS board_key, b.default_branch AS board_default_branch
FROM ticket t
JOIN board b ON b.id = t.board_id
JOIN board_member m ON m.board_id = b.id
WHERE b.key = sqlc.arg(key)
  AND t.number = sqlc.arg(ticket_number)
  AND m.account_id = sqlc.arg(account_id)
  AND b.deleted_at IS NULL
  AND t.clearout_id IS NULL;

-- name: TouchTicket :exec
UPDATE ticket
SET updated_at = sqlc.arg(updated_at), updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id);

-- name: GetTicketText :one
SELECT content
FROM text_blob
WHERE hash = ?;

-- name: GetTicketAccountName :one
SELECT name
FROM account
WHERE id = ?;

-- name: GetTicketHold :one
SELECT c.kind, c.account_id, a.name, c.claimed_at
FROM claim c
JOIN account a ON a.id = c.account_id
WHERE c.ticket_id = ?;

-- name: GetTicketReviewer :one
SELECT r.account_id, a.name, r.claimed_at
FROM review_claim r
JOIN account a ON a.id = r.account_id
WHERE r.ticket_id = ?;

-- name: GetTicketEpic :one
SELECT e.number, e.title, mt.id AS merge_ticket_id, mt.number AS merge_ticket_number
FROM epic e
LEFT JOIN ticket mt ON mt.id = e.merge_ticket_id AND mt.clearout_id IS NULL
WHERE e.id = ?;

-- name: GetTicketAIProduct :one
SELECT product_key, display_name
FROM ai_product
WHERE id = ?;

-- name: GetTicketAIModel :one
SELECT model_key, display_name
FROM ai_model
WHERE id = ?;

-- name: ListTicketLabels :many
SELECT l.name
FROM ticket_label tl
JOIN label l ON l.id = tl.label_id
WHERE tl.ticket_id = ?
ORDER BY l.name COLLATE NOCASE, l.name;

-- name: CountTicketComments :one
SELECT CAST(COUNT(*) AS INTEGER) AS total
FROM comment
WHERE ticket_id = ? AND removed_at IS NULL;

-- name: ListTicketBlockers :many
SELECT t.number, t.title, t.stage, t.closed
FROM dependency d
JOIN ticket t ON t.id = d.blocker_id
WHERE d.ticket_id = ? AND t.clearout_id IS NULL
ORDER BY t.number;

-- name: ListTicketBlocks :many
SELECT t.number, t.title, t.stage, t.closed
FROM dependency d
JOIN ticket t ON t.id = d.ticket_id
WHERE d.blocker_id = ? AND t.clearout_id IS NULL
ORDER BY t.number;
