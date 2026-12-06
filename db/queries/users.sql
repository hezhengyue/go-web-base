-- name: CountUsers :one
SELECT COUNT(*) FROM users;

-- name: GetUserByID :one
SELECT id, username, display_name, password_hash, status, must_change_password,
       created_at, updated_at, failed_login_attempts, locked_until, password_changed_at, email
FROM users WHERE id = ?;

-- name: ListUserNames :many
SELECT id, username FROM users ORDER BY id ASC;

-- name: GetUserByUsername :one
SELECT id, username, display_name, password_hash, status, must_change_password,
       created_at, updated_at, failed_login_attempts, locked_until, password_changed_at, email
FROM users WHERE username = ?;

-- name: GetUserByEmail :one
SELECT id, username, display_name, password_hash, status, must_change_password,
       created_at, updated_at, failed_login_attempts, locked_until, password_changed_at, email
FROM users WHERE email = ? AND email <> '';

-- Counts active users holding the admin role. Used inside transactions to
-- protect the last remaining administrator from being disabled or demoted.
-- name: CountActiveAdmins :one
SELECT COUNT(DISTINCT u.id)
FROM users u
JOIN user_roles ur ON ur.user_id = u.id
JOIN roles r ON r.id = ur.role_id
WHERE u.status = 'active' AND r.code = 'admin';

-- A user holds at most one role (user_roles.user_id is the primary key), so
-- aggregate with MAX instead of concatenating: role names may contain commas
-- or semicolons, and any delimiter-joined form would corrupt them.
-- name: ListUsersFiltered :many
SELECT u.id, u.username, u.display_name, u.email, u.status, u.must_change_password,
       u.failed_login_attempts, u.locked_until, u.created_at, u.updated_at,
       CAST(COALESCE(MAX(r.code), '') AS TEXT) AS role_codes,
       CAST(COALESCE(MAX(r.name), '') AS TEXT) AS role_names
FROM users u
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles r ON r.id = ur.role_id
WHERE (CAST(sqlc.arg(q) AS TEXT) = '' OR instr(lower(u.username), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.display_name), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.email), lower(CAST(sqlc.arg(q) AS TEXT))) > 0)
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR u.status = CAST(sqlc.arg(status) AS TEXT))
GROUP BY u.id
ORDER BY u.id ASC
LIMIT sqlc.arg(limit) OFFSET sqlc.arg(offset);

-- name: CountUsersFiltered :one
SELECT COUNT(*)
FROM users u
WHERE (CAST(sqlc.arg(q) AS TEXT) = '' OR instr(lower(u.username), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.display_name), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.email), lower(CAST(sqlc.arg(q) AS TEXT))) > 0)
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR u.status = CAST(sqlc.arg(status) AS TEXT));

-- ListUsersFilteredAll mirrors the filtered list without pagination for CSV export.
-- MAX (not GROUP_CONCAT): one role per user, and a role name may contain "," or ";".
-- name: ListUsersFilteredAll :many
SELECT u.id, u.username, u.display_name, u.email, u.status, u.created_at,
       CAST(COALESCE(MAX(r.code), '') AS TEXT) AS role_codes,
       CAST(COALESCE(MAX(r.name), '') AS TEXT) AS role_names
FROM users u
LEFT JOIN user_roles ur ON ur.user_id = u.id
LEFT JOIN roles r ON r.id = ur.role_id
WHERE (CAST(sqlc.arg(q) AS TEXT) = '' OR instr(lower(u.username), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.display_name), lower(CAST(sqlc.arg(q) AS TEXT))) > 0
       OR instr(lower(u.email), lower(CAST(sqlc.arg(q) AS TEXT))) > 0)
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR u.status = CAST(sqlc.arg(status) AS TEXT))
GROUP BY u.id
ORDER BY u.id ASC
LIMIT sqlc.arg(limit);

-- name: CreateUser :one
INSERT INTO users (username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id, username, display_name, password_hash, status, must_change_password,
          created_at, updated_at, failed_login_attempts, locked_until, password_changed_at, email;

-- name: UpdateUserStatus :exec
UPDATE users SET status = ?, updated_at = ? WHERE id = ?;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = ?;

-- name: UpdateUserPassword :exec
UPDATE users
SET password_hash = ?, password_changed_at = ?,
    must_change_password = ?, failed_login_attempts = 0, locked_until = 0, updated_at = ?
WHERE id = ?;

-- name: UpdateUserPasswordIfCurrent :execrows
UPDATE users
SET password_hash = ?,
    password_changed_at = ?,
    must_change_password = ?,
    failed_login_attempts = 0,
    locked_until = 0,
    updated_at = ?
WHERE id = sqlc.arg(id) AND password_hash = sqlc.arg(expected_hash);

-- name: SetUserMustChangePassword :exec
UPDATE users SET must_change_password = ?, updated_at = ? WHERE id = ?;

-- name: UpdateUserProfile :exec
UPDATE users SET display_name = ?, email = ?, updated_at = ? WHERE id = ?;

-- name: RecordLoginFailure :one
UPDATE users
SET failed_login_attempts = failed_login_attempts + 1,
    locked_until = CASE WHEN failed_login_attempts + 1 >= sqlc.arg(threshold) THEN sqlc.arg(lock_until) ELSE locked_until END,
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id)
RETURNING failed_login_attempts, locked_until;

-- name: ClearLoginFailures :exec
UPDATE users
SET failed_login_attempts = 0, locked_until = 0, updated_at = ?
WHERE id = ?;
