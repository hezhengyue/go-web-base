-- name: ListSettings :many
SELECT key, value, updated_at FROM app_settings ORDER BY key ASC;

-- name: UpsertSetting :exec
INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: DeleteSetting :exec
DELETE FROM app_settings WHERE key = ?;
