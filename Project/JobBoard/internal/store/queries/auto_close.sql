-- name: ListAutoCloseTickets :many
SELECT t.id, t.number, t.board_id, t.epic_id, t.is_merge_ticket, b.key AS board_key
FROM ticket AS t INDEXED BY ticket_done
JOIN board b ON b.id = t.board_id
JOIN instance i ON i.id = 1
LEFT JOIN board_setting bs ON bs.board_id = t.board_id AND bs.key = 'auto_close_after_ms'
LEFT JOIN instance_setting s ON s.key = 'auto_close_after_ms'
WHERE t.stage = 'done'
  AND t.closed = 0
  AND t.clearout_id IS NULL
  AND b.deleted_at IS NULL
  AND CAST(COALESCE(bs.value, s.value, sqlc.arg(default_after_ms)) AS INTEGER) > 0
  AND t.done_itime <= CAST(sqlc.arg(now_itime) AS INTEGER) - CAST(COALESCE(bs.value, s.value, sqlc.arg(default_after_ms)) AS INTEGER)
  AND i.grace_until_itime <= CAST(sqlc.arg(now_itime) AS INTEGER)
  AND i.maintenance = 0
  AND (t.id = sqlc.narg(ticket_id) OR sqlc.narg(ticket_id) IS NULL)
ORDER BY t.done_itime, t.id
LIMIT sqlc.arg(max_rows);
