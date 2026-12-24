-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, csrf_token, ip, user_agent, expires_at, created_at, last_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetSessionByTokenHash :one
SELECT token_hash, user_id, csrf_token, ip, user_agent, expires_at, created_at, last_seen_at
FROM sessions WHERE token_hash = ?;

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = max(last_seen_at, CAST(sqlc.arg(last_seen_at) AS INTEGER)) WHERE token_hash = sqlc.arg(token_hash);

-- name: DeleteSessionByTokenHash :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteSessionsForUser :exec
DELETE FROM sessions WHERE user_id = ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at > 0 AND expires_at <= ?;

-- name: DeleteStaleSessions :exec
DELETE FROM sessions
WHERE (expires_at > 0 AND expires_at <= CAST(sqlc.arg(now) AS INTEGER))
   OR (CAST(sqlc.arg(idle_cutoff) AS INTEGER) > 0
       AND COALESCE(NULLIF(last_seen_at, 0), created_at) <= CAST(sqlc.arg(idle_cutoff) AS INTEGER))
   OR (CAST(sqlc.arg(max_age_cutoff) AS INTEGER) > 0
       AND created_at <= CAST(sqlc.arg(max_age_cutoff) AS INTEGER));

-- name: ListSessionTokenHashesForUser :many
SELECT token_hash FROM sessions WHERE user_id = ? ORDER BY created_at DESC, rowid DESC;
