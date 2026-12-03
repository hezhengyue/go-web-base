-- +goose Up
-- 口令有效期：记录「当前这个密码」是何时设置的。
-- 0 表示迁移之前的历史数据；回填为账号创建时间（建号时设的就是这个密码），
-- 避免升级后所有老账号立刻被判过期。
ALTER TABLE users ADD COLUMN password_changed_at INTEGER NOT NULL DEFAULT 0;
UPDATE users SET password_changed_at = created_at WHERE password_changed_at = 0;

-- +goose Down
ALTER TABLE users DROP COLUMN password_changed_at;
