-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, csrf_token, ip, user_agent, expires_at, created_at, last_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetSessionByTokenHash :one
SELECT token_hash, user_id, csrf_token, ip, user_agent, expires_at, created_at, last_seen_at
FROM sessions WHERE token_hash = ?;

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?;

-- name: DeleteSessionByTokenHash :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteSessionsForUser :exec
DELETE FROM sessions WHERE user_id = ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at > 0 AND expires_at <= ?;

-- name: DeleteStaleSessions :exec
DELETE FROM sessions
WHERE (expires_at > 0 AND expires_at <= sqlc.arg(now))
   OR (sqlc.arg(idle_cutoff) > 0 AND last_seen_at <= sqlc.arg(idle_cutoff));

-- name: ListSessionTokenHashesForUser :many
SELECT token_hash FROM sessions WHERE user_id = ? ORDER BY created_at DESC, token_hash DESC;
