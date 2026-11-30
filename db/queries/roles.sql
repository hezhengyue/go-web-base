-- name: ListRoles :many
SELECT id, code, name, description FROM roles ORDER BY id ASC;

-- name: GetRoleByCode :one
SELECT id, code, name, description FROM roles WHERE code = ?;

-- name: ListRolePermissions :many
SELECT role_id, permission FROM role_permissions WHERE role_id = ? ORDER BY permission ASC;

-- name: ListPermissionsForUser :many
SELECT DISTINCT rp.permission AS permission
FROM user_roles ur
JOIN role_permissions rp ON rp.role_id = ur.role_id
WHERE ur.user_id = ?
ORDER BY rp.permission ASC;

-- name: ListRolesForUser :many
SELECT r.id, r.code, r.name
FROM roles r
JOIN user_roles ur ON ur.role_id = r.id
WHERE ur.user_id = ?
ORDER BY r.id ASC;

-- name: ListRoleCodesForUser :many
SELECT r.code
FROM roles r
JOIN user_roles ur ON ur.role_id = r.id
WHERE ur.user_id = ?
ORDER BY r.code ASC;

-- name: DeleteUserRoles :exec
DELETE FROM user_roles WHERE user_id = ?;

-- name: AssignUserRole :exec
INSERT INTO user_roles (user_id, role_id) VALUES (?, ?) ON CONFLICT DO NOTHING;
