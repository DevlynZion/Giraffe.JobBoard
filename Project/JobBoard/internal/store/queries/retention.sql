-- name: ListBoardEventWindows :many
SELECT b.id AS board_id, b.event_seq,
       CAST(COALESCE((SELECT o.seq FROM board_event o WHERE o.board_id = b.id ORDER BY o.seq LIMIT 1), 0) AS INTEGER) AS oldest_seq,
       CAST(COALESCE((SELECT e.seq FROM board_event e WHERE e.board_id = b.id AND e.at < sqlc.arg(before_at) ORDER BY e.seq DESC LIMIT 1), 0) AS INTEGER) AS expired_seq
FROM board b
ORDER BY b.id;

-- name: PruneBoardEvents :execrows
DELETE FROM board_event
WHERE board_event.board_id = sqlc.arg(board_id)
  AND board_event.seq IN (
      SELECT p.seq FROM board_event p
      WHERE p.board_id = sqlc.arg(board_id) AND p.seq <= sqlc.arg(until_seq)
      ORDER BY p.seq
      LIMIT sqlc.arg(max_rows)
  );

-- name: PruneIdempotencyKeys :execrows
DELETE FROM idempotency_key
WHERE (account_id, request_key) IN (
    SELECT p.account_id, p.request_key FROM idempotency_key p
    WHERE p.created_at < sqlc.arg(before_at)
    LIMIT sqlc.arg(max_rows)
);

-- name: PruneAgentSessions :execrows
DELETE FROM agent_session
WHERE id IN (
    SELECT p.id FROM agent_session p
    WHERE p.ended_at < sqlc.arg(before_at)
      AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = p.ticket_id
                        AND (c.agent_session_id = p.id OR (c.kind = 'claim' AND p.end_reason = 'taken_over' AND c.claimed_at = p.ended_at)))
      AND NOT EXISTS (SELECT 1 FROM review_claim r WHERE r.ticket_id = p.ticket_id AND r.agent_session_id = p.id)
    LIMIT sqlc.arg(max_rows)
);

-- name: PruneStepUps :execrows
DELETE FROM step_up
WHERE id IN (SELECT p.id FROM step_up p WHERE p.expires_at < sqlc.arg(before_at) LIMIT sqlc.arg(max_rows));

-- name: PruneCLISignIns :execrows
DELETE FROM cli_signin
WHERE id IN (SELECT p.id FROM cli_signin p WHERE p.expires_at < sqlc.arg(before_at) LIMIT sqlc.arg(max_rows));

-- name: PruneInvitations :execrows
DELETE FROM invitation
WHERE id IN (SELECT p.id FROM invitation p WHERE p.expires_at < sqlc.arg(before_at) LIMIT sqlc.arg(max_rows));

-- name: PruneWebSessions :execrows
DELETE FROM web_session
WHERE id IN (SELECT p.id FROM web_session p WHERE p.expires_at < sqlc.arg(before_at) LIMIT sqlc.arg(max_rows));

-- name: PruneSecurityEvents :execrows
DELETE FROM security_event
WHERE id IN (SELECT p.id FROM security_event p WHERE p.at < sqlc.arg(before_at) ORDER BY p.at LIMIT sqlc.arg(max_rows));
