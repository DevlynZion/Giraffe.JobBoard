-- name: ListColumnTickets :many
SELECT t.id, t.number, t.title, t.stage, t.closed, t.priority, t."rank", t.created_at, t.unfinished_blockers, t.attention,
       e.number AS epic_number, e.title AS epic_title, e.colour AS epic_colour,
       h.name AS holder_name, h.kind AS holder_kind,
       a.name AS assignee_name, a.kind AS assignee_kind,
       p.product_key, m.model_key
FROM ticket t
LEFT JOIN claim c ON c.ticket_id = t.id
LEFT JOIN account h ON h.id = c.account_id
LEFT JOIN account a ON a.id = t.assignee_id
LEFT JOIN epic e ON e.id = t.epic_id
LEFT JOIN ai_product p ON p.id = t.ai_product_id
LEFT JOIN ai_model m ON m.id = t.ai_model_id
WHERE t.board_id = sqlc.arg(board_id)
  AND t.stage = sqlc.arg(stage)
  AND t.closed = 0
  AND t.clearout_id IS NULL
  AND t.priority >= sqlc.arg(after_priority)
  AND (t.priority > sqlc.arg(after_priority) OR t."rank" > sqlc.arg(after_rank) OR (t."rank" = sqlc.arg(after_rank) AND (
      t.created_at > sqlc.arg(after_created_at) OR (t.created_at = sqlc.arg(after_created_at) AND t.id > sqlc.arg(after_id))
  )))
  AND (CAST(sqlc.arg(label_name) AS TEXT) = '' OR EXISTS (
      SELECT 1
      FROM ticket_label tl
      JOIN label l ON l.id = tl.label_id
      WHERE tl.ticket_id = t.id AND l.name = sqlc.arg(label_name)
  ))
  AND (t.priority = sqlc.narg(priority) OR sqlc.narg(priority) IS NULL)
  AND (t.assignee_id = sqlc.narg(assignee_id) OR sqlc.narg(assignee_id) IS NULL)
  AND (c.account_id = sqlc.narg(holder_id) OR sqlc.narg(holder_id) IS NULL)
  AND (t.ai_product_id = sqlc.narg(ai_product_id) OR sqlc.narg(ai_product_id) IS NULL)
  AND (t.epic_id = sqlc.narg(epic_id) OR sqlc.narg(epic_id) IS NULL)
  AND (CAST(sqlc.arg(no_open_epic) AS INTEGER) = 0 OR NOT EXISTS (
      SELECT 1
      FROM epic oe
      WHERE oe.id = t.epic_id AND oe.state = 'open' AND oe.clearout_id IS NULL
  ))
  AND ((t.unfinished_blockers > 0) = sqlc.narg(blocked) OR sqlc.narg(blocked) IS NULL)
  AND (t.attention = sqlc.narg(flagged) OR sqlc.narg(flagged) IS NULL)
  AND (CAST(sqlc.arg(search) AS TEXT) = '' OR t.id IN (SELECT f.rowid FROM ticket_fts f WHERE f.ticket_fts MATCH sqlc.arg(search)))
ORDER BY t.priority, t."rank", t.created_at, t.id
LIMIT sqlc.arg(max_rows);

-- name: ListClosedTickets :many
SELECT t.id, t.number, t.title, t.stage, t.closed, t.priority, t."rank", t.created_at, t.unfinished_blockers, t.attention,
       e.number AS epic_number, e.title AS epic_title, e.colour AS epic_colour,
       h.name AS holder_name, h.kind AS holder_kind,
       a.name AS assignee_name, a.kind AS assignee_kind,
       p.product_key, m.model_key
FROM ticket t
LEFT JOIN claim c ON c.ticket_id = t.id
LEFT JOIN account h ON h.id = c.account_id
LEFT JOIN account a ON a.id = t.assignee_id
LEFT JOIN epic e ON e.id = t.epic_id
LEFT JOIN ai_product p ON p.id = t.ai_product_id
LEFT JOIN ai_model m ON m.id = t.ai_model_id
WHERE t.board_id = sqlc.arg(board_id)
  AND t.closed = 1
  AND t.clearout_id IS NULL
  AND t.priority >= sqlc.arg(after_priority)
  AND (t.priority > sqlc.arg(after_priority) OR t."rank" > sqlc.arg(after_rank) OR (t."rank" = sqlc.arg(after_rank) AND (
      t.created_at > sqlc.arg(after_created_at) OR (t.created_at = sqlc.arg(after_created_at) AND t.id > sqlc.arg(after_id))
  )))
  AND (CAST(sqlc.arg(label_name) AS TEXT) = '' OR EXISTS (
      SELECT 1
      FROM ticket_label tl
      JOIN label l ON l.id = tl.label_id
      WHERE tl.ticket_id = t.id AND l.name = sqlc.arg(label_name)
  ))
  AND (t.priority = sqlc.narg(priority) OR sqlc.narg(priority) IS NULL)
  AND (t.assignee_id = sqlc.narg(assignee_id) OR sqlc.narg(assignee_id) IS NULL)
  AND (c.account_id = sqlc.narg(holder_id) OR sqlc.narg(holder_id) IS NULL)
  AND (t.ai_product_id = sqlc.narg(ai_product_id) OR sqlc.narg(ai_product_id) IS NULL)
  AND (t.epic_id = sqlc.narg(epic_id) OR sqlc.narg(epic_id) IS NULL)
  AND (CAST(sqlc.arg(no_open_epic) AS INTEGER) = 0 OR NOT EXISTS (
      SELECT 1
      FROM epic oe
      WHERE oe.id = t.epic_id AND oe.state = 'open' AND oe.clearout_id IS NULL
  ))
  AND ((t.unfinished_blockers > 0) = sqlc.narg(blocked) OR sqlc.narg(blocked) IS NULL)
  AND (t.attention = sqlc.narg(flagged) OR sqlc.narg(flagged) IS NULL)
  AND (CAST(sqlc.arg(search) AS TEXT) = '' OR t.id IN (SELECT f.rowid FROM ticket_fts f WHERE f.ticket_fts MATCH sqlc.arg(search)))
ORDER BY t.priority, t."rank", t.created_at, t.id
LIMIT sqlc.arg(max_rows);

-- name: ListArchivedTickets :many
SELECT t.id, t.number, t.title, t.stage, t.priority, t.close_reason, t.done_at, t.closed_at, a.name AS closed_by_name
FROM ticket t
LEFT JOIN claim c ON c.ticket_id = t.id
LEFT JOIN account a ON a.id = t.closed_by
WHERE t.board_id = sqlc.arg(board_id)
  AND t.closed = 1
  AND t.clearout_id IS NULL
  AND t.closed_at <= sqlc.arg(before_closed_at)
  AND (t.closed_at < sqlc.arg(before_closed_at) OR t.id < sqlc.arg(before_id))
  AND (CAST(sqlc.arg(stages) AS TEXT) = '' OR instr(sqlc.arg(stages), ',' || t.stage || ',') > 0)
  AND (CAST(sqlc.arg(label_name) AS TEXT) = '' OR EXISTS (
      SELECT 1
      FROM ticket_label tl
      JOIN label l ON l.id = tl.label_id
      WHERE tl.ticket_id = t.id AND l.name = sqlc.arg(label_name)
  ))
  AND (t.priority = sqlc.narg(priority) OR sqlc.narg(priority) IS NULL)
  AND (t.assignee_id = sqlc.narg(assignee_id) OR sqlc.narg(assignee_id) IS NULL)
  AND (c.account_id = sqlc.narg(holder_id) OR sqlc.narg(holder_id) IS NULL)
  AND (t.ai_product_id = sqlc.narg(ai_product_id) OR sqlc.narg(ai_product_id) IS NULL)
  AND (t.epic_id = sqlc.narg(epic_id) OR sqlc.narg(epic_id) IS NULL)
  AND (CAST(sqlc.arg(no_open_epic) AS INTEGER) = 0 OR NOT EXISTS (
      SELECT 1
      FROM epic oe
      WHERE oe.id = t.epic_id AND oe.state = 'open' AND oe.clearout_id IS NULL
  ))
  AND ((t.unfinished_blockers > 0) = sqlc.narg(blocked) OR sqlc.narg(blocked) IS NULL)
  AND (t.attention = sqlc.narg(flagged) OR sqlc.narg(flagged) IS NULL)
  AND (CAST(sqlc.arg(search) AS TEXT) = '' OR t.id IN (SELECT f.rowid FROM ticket_fts f WHERE f.ticket_fts MATCH sqlc.arg(search)))
ORDER BY t.closed_at DESC, t.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListLabelsOfTickets :many
SELECT tl.ticket_id, l.name
FROM ticket_label tl
JOIN label l ON l.id = tl.label_id
WHERE tl.ticket_id IN (sqlc.slice(ticket_ids))
ORDER BY tl.ticket_id, l.name COLLATE NOCASE, l.name;

-- name: GetBoardEpicID :one
SELECT id
FROM epic
WHERE board_id = ? AND number = ? AND clearout_id IS NULL;

-- name: ListOpenTicketsByNumber :many
SELECT t.id, t.number, t.title, t.stage, t.closed, t.priority, t."rank", t.created_at, t.unfinished_blockers, t.attention,
       e.number AS epic_number, e.title AS epic_title, e.colour AS epic_colour,
       h.name AS holder_name, h.kind AS holder_kind,
       a.name AS assignee_name, a.kind AS assignee_kind,
       p.product_key, m.model_key
FROM ticket t
LEFT JOIN claim c ON c.ticket_id = t.id
LEFT JOIN account h ON h.id = c.account_id
LEFT JOIN account a ON a.id = t.assignee_id
LEFT JOIN epic e ON e.id = t.epic_id
LEFT JOIN ai_product p ON p.id = t.ai_product_id
LEFT JOIN ai_model m ON m.id = t.ai_model_id
WHERE t.board_id = sqlc.arg(board_id)
  AND t.closed = 0
  AND t.clearout_id IS NULL
  AND (CAST(sqlc.arg(label_name) AS TEXT) = '' OR EXISTS (
      SELECT 1
      FROM ticket_label tl
      JOIN label l ON l.id = tl.label_id
      WHERE tl.ticket_id = t.id AND l.name = sqlc.arg(label_name)
  ))
  AND (t.priority = sqlc.narg(priority) OR sqlc.narg(priority) IS NULL)
  AND (t.assignee_id = sqlc.narg(assignee_id) OR sqlc.narg(assignee_id) IS NULL)
  AND (c.account_id = sqlc.narg(holder_id) OR sqlc.narg(holder_id) IS NULL)
  AND (t.ai_product_id = sqlc.narg(ai_product_id) OR sqlc.narg(ai_product_id) IS NULL)
  AND (t.epic_id = sqlc.narg(epic_id) OR sqlc.narg(epic_id) IS NULL)
  AND (CAST(sqlc.arg(no_open_epic) AS INTEGER) = 0 OR NOT EXISTS (
      SELECT 1
      FROM epic oe
      WHERE oe.id = t.epic_id AND oe.state = 'open' AND oe.clearout_id IS NULL
  ))
  AND ((t.unfinished_blockers > 0) = sqlc.narg(blocked) OR sqlc.narg(blocked) IS NULL)
  AND (t.attention = sqlc.narg(flagged) OR sqlc.narg(flagged) IS NULL)
  AND (CAST(sqlc.arg(search) AS TEXT) = '' OR t.id IN (SELECT f.rowid FROM ticket_fts f WHERE f.ticket_fts MATCH sqlc.arg(search)))
  AND t.number IN (sqlc.slice(ticket_numbers))
ORDER BY t.priority, t."rank", t.created_at, t.id;
