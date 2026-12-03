-- +goose Up
-- 无操作自动退出：记录该会话最后一次活动的时间。
-- 0 表示迁移前的历史会话，回填为 created_at（创建时视为刚活动过）。
ALTER TABLE sessions ADD COLUMN last_seen_at INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET last_seen_at = created_at WHERE last_seen_at = 0;

-- +goose Down
ALTER TABLE sessions DROP COLUMN last_seen_at;
