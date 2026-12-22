-- name: ListAiProducts :many
SELECT id, product_key, display_name, detect, source, state, updated_at, updated_by
FROM ai_product
ORDER BY id;

-- name: ListAiModels :many
SELECT id, product_id, model_key, display_name, source, state, updated_at, updated_by
FROM ai_model
ORDER BY product_id, id;

-- name: GetAiProduct :one
SELECT id, product_key, display_name, detect, source, state, updated_at, updated_by
FROM ai_product
WHERE id = ?;

-- name: GetAiModel :one
SELECT id, product_id, model_key, display_name, source, state, updated_at, updated_by
FROM ai_model
WHERE id = ?;

-- name: GetAiProductByKey :one
SELECT id, product_key, display_name, detect, source, state, updated_at, updated_by
FROM ai_product
WHERE product_key = ?;

-- name: GetAiModelByKey :one
SELECT id, product_id, model_key, display_name, source, state, updated_at, updated_by
FROM ai_model
WHERE product_id = ? AND model_key = ?;

-- name: InsertAiProduct :one
INSERT INTO ai_product (product_key, display_name, detect, source, state, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: InsertAiModel :one
INSERT INTO ai_model (product_id, model_key, display_name, source, state, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateBuiltinAiProduct :execrows
UPDATE ai_product
SET display_name = ?, detect = ?, state = ?, updated_at = ?, updated_by = NULL
WHERE id = ? AND source = 'builtin';

-- name: UpdateBuiltinAiModel :execrows
UPDATE ai_model
SET display_name = ?, state = ?, updated_at = ?, updated_by = NULL
WHERE id = ? AND source = 'builtin';

-- name: EditAiProduct :execrows
UPDATE ai_product
SET display_name = ?, detect = ?, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: EditAiModel :execrows
UPDATE ai_model
SET display_name = ?, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: RetireAiProduct :execrows
UPDATE ai_product
SET state = 'retired', updated_at = ?, updated_by = ?
WHERE id = ? AND state = 'current';

-- name: RetireAiModel :execrows
UPDATE ai_model
SET state = 'retired', updated_at = ?, updated_by = ?
WHERE id = ? AND state = 'current';
