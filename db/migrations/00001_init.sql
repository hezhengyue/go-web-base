-- +goose Up
-- 唯一基线迁移：一次性建出当前最终结构。
--
-- 模板还处在测试阶段，历史库没有保留价值，所以不再保留“先建旧结构、再打
-- 补丁改回来”的 00002-00011。好处有两个：
--   1. 空库初始化只有一份可读的最终结构；
--   2. 不会出现“升级迁移把旧 viewer 账号并进 operator 造成权限扩大”这类
--      历史数据问题。
--
-- 升级策略：不兼容旧库。旧库请删除 data/ 下的数据库文件，由程序重建。
-- 内置角色（超级管理员 / 业务管理员）与权限由 Seed() 写入，不放在迁移里。

CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    must_change_password INTEGER NOT NULL DEFAULT 0 CHECK (must_change_password IN (0, 1)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token TEXT NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE INDEX idx_sessions_user_id ON sessions(user_id);
CREATE INDEX idx_sessions_expires_at ON sessions(expires_at);

-- 角色名称是唯一对外标识：创建后不可修改，也不允许重名。
-- COLLATE NOCASE 让数据库唯一约束与应用层的 EqualFold 规则一致（ASCII 大小写），
-- 并发创建时也不会绕过应用层预检。
CREATE TABLE roles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL COLLATE NOCASE,
    description TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX idx_roles_name_unique ON roles (name);

CREATE TABLE role_permissions (
    role_id INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    permission TEXT NOT NULL,
    PRIMARY KEY (role_id, permission)
);

-- 一个账号只对应一个角色：user_id 直接做主键，从结构上排除多角色叠加。
CREATE TABLE user_roles (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    role_id INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE
);

CREATE TABLE audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type TEXT NOT NULL CHECK (event_type IN ('authentication', 'authorization', 'data_change', 'security', 'system')),
    module TEXT NOT NULL,
    action TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('success', 'failure')),
    actor_id INTEGER,
    actor_name TEXT NOT NULL DEFAULT '',
    target_type TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    request_id TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL
);

-- 与列表查询的 ORDER BY created_at DESC, id DESC 对齐。
CREATE INDEX idx_audit_logs_created_id ON audit_logs(created_at DESC, id DESC);
CREATE INDEX idx_audit_logs_event_outcome ON audit_logs(event_type, outcome, created_at DESC, id DESC);

CREATE TABLE app_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS app_settings;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS user_roles;
DROP TABLE IF EXISTS role_permissions;
DROP TABLE IF EXISTS roles;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS users;
