-- name: CreateAuditLog :exec
INSERT INTO audit_logs (event_type, module, action, outcome, actor_id, actor_name,
                        target_type, target_id, ip, user_agent, request_id, detail, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListAuditLogsFiltered :many
SELECT id, event_type, module, action, outcome, actor_id, actor_name, target_type, target_id,
       ip, user_agent, request_id, detail, created_at
FROM audit_logs
WHERE (CAST(sqlc.arg(q) AS TEXT) = '' OR instr(lower(actor_name), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(target_id), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(detail), lower(CAST(sqlc.arg(q) AS TEXT))) > 0)
  AND (CAST(sqlc.arg(event_type) AS TEXT) = '' OR event_type = CAST(sqlc.arg(event_type) AS TEXT))
  AND (CAST(sqlc.arg(outcome) AS TEXT) = '' OR outcome = CAST(sqlc.arg(outcome) AS TEXT))
  AND (CAST(sqlc.arg(created_from) AS INTEGER) = 0 OR created_at >= CAST(sqlc.arg(created_from) AS INTEGER))
  AND (CAST(sqlc.arg(created_to) AS INTEGER) = 0 OR created_at < CAST(sqlc.arg(created_to) AS INTEGER))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountAuditLogsFiltered :one
SELECT COUNT(*) FROM audit_logs
WHERE (CAST(sqlc.arg(q) AS TEXT) = '' OR instr(lower(actor_name), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(target_id), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(detail), lower(CAST(sqlc.arg(q) AS TEXT))) > 0)
  AND (CAST(sqlc.arg(event_type) AS TEXT) = '' OR event_type = CAST(sqlc.arg(event_type) AS TEXT))
  AND (CAST(sqlc.arg(outcome) AS TEXT) = '' OR outcome = CAST(sqlc.arg(outcome) AS TEXT))
  AND (CAST(sqlc.arg(created_from) AS INTEGER) = 0 OR created_at >= CAST(sqlc.arg(created_from) AS INTEGER))
  AND (CAST(sqlc.arg(created_to) AS INTEGER) = 0 OR created_at < CAST(sqlc.arg(created_to) AS INTEGER));

-- name: DeleteAuditLogsBefore :execrows
DELETE FROM audit_logs WHERE created_at < ?;

-- name: ListRecentLoginsByActor :many
SELECT created_at, ip, user_agent, outcome
FROM audit_logs
WHERE event_type = 'authentication' AND action = 'login'
  AND actor_name = sqlc.arg(actor_name)
ORDER BY created_at DESC, id DESC
LIMIT 5;
