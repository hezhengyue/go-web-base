-- +goose Up
-- 用户邮箱：用于账号开通通知（批量导入时发送初始密码）。
-- 空串表示"没有邮箱"，不参与唯一约束；非空值全局唯一，避免两个人收到
-- 同一封带密码的邮件时分不清账号。邮箱不参与登录，登录标识仍是 username。
ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_users_email_unique ON users (email) WHERE email <> '';

-- +goose Down
DROP INDEX IF EXISTS idx_users_email_unique;
ALTER TABLE users DROP COLUMN email;
