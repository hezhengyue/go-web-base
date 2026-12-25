-- +goose Up
-- 任务中心记录提交任务时的来源 IP，用于页面展示和审计排查；老任务保持空串。
ALTER TABLE task_center_tasks ADD COLUMN client_ip TEXT NOT NULL DEFAULT '';

-- +goose Down
-- SQLite 旧版本不支持 DROP COLUMN；回滚时由应用不读取该列即可，保留数据列。