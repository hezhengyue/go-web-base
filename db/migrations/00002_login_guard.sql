-- +goose Up
-- 账号级登录保护：失败计数与锁定截止时间。
-- locked_until = 0 表示未锁定；>0 表示锁定到该 Unix 时间；
-- -1 表示永久锁定，直到管理员解锁（或重置密码）。
ALTER TABLE users ADD COLUMN failed_login_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN locked_until INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE users DROP COLUMN locked_until;
ALTER TABLE users DROP COLUMN failed_login_attempts;
