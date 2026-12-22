-- name: GetEditAccount :one
SELECT a.id, a.name, a.state, CAST(EXISTS (
    SELECT 1 FROM board_member m WHERE m.board_id = sqlc.arg(board_id) AND m.account_id = a.id
) AS INTEGER) AS member
FROM account a
WHERE a.name = sqlc.arg(name);

-- name: GetEditAIProduct :one
SELECT id, product_key, state
FROM ai_product
WHERE product_key = ?;

-- name: GetEditAIModel :one
SELECT id, model_key, state
FROM ai_model
WHERE product_id = ? AND model_key = ?;

-- name: UpdateTicketFields :execrows
UPDATE ticket
SET title = sqlc.arg(title),
    description_blob = sqlc.arg(description_blob),
    priority = sqlc.arg(priority),
    assignee_id = sqlc.arg(assignee_id),
    ai_product_id = sqlc.arg(ai_product_id),
    ai_model_id = sqlc.arg(ai_model_id),
    branch = sqlc.arg(branch),
    base_branch = sqlc.arg(base_branch),
    base_branch_source = sqlc.arg(base_branch_source),
    stage = sqlc.arg(stage),
    "rank" = sqlc.arg(ticket_rank),
    approved_at = sqlc.arg(approved_at),
    approved_by = sqlc.arg(approved_by),
    updated_at = sqlc.arg(updated_at),
    updated_by = sqlc.arg(updated_by)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(revision);
