-- +goose Up
-- 任务执行中心：只持久化任务主记录与阶段事件，用于状态、进度、事件、取消和历史。
-- 不是自动重试或断点续跑队列：进程重启后遗留的非终态任务统一标记为 interrupted，
-- 不会自动重新执行。业务模块自己的记录表不受影响。
CREATE TABLE task_center_tasks (
    id TEXT PRIMARY KEY,
    module TEXT NOT NULL,
    task_type TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    owner_id INTEGER NOT NULL,
    owner_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN (
        'queued', 'running', 'succeeded', 'failed',
        'cancel_requested', 'cancelled', 'interrupted'
    )),
    total INTEGER NOT NULL DEFAULT 0 CHECK (total >= 0),
    done INTEGER NOT NULL DEFAULT 0 CHECK (done >= 0),
    stats TEXT NOT NULL DEFAULT '[]',
    errors TEXT NOT NULL DEFAULT '[]',
    error_total INTEGER NOT NULL DEFAULT 0 CHECK (error_total >= 0),
    idempotency_key TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    cancel_reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    started_at INTEGER,
    finished_at INTEGER,
    cancel_requested_at INTEGER
);

-- 同一 module + owner + 幂等键在任务保留期内只对应一个任务。
CREATE UNIQUE INDEX idx_task_center_tasks_idem
    ON task_center_tasks (module, owner_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE INDEX idx_task_center_tasks_owner_created
    ON task_center_tasks (owner_id, created_at DESC);
CREATE INDEX idx_task_center_tasks_status_updated
    ON task_center_tasks (status, updated_at);

CREATE TABLE task_center_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id TEXT NOT NULL REFERENCES task_center_tasks(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    stage TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);

CREATE INDEX idx_task_center_events_task_id ON task_center_events (task_id, id);

-- +goose Down
DROP TABLE IF EXISTS task_center_events;
DROP TABLE IF EXISTS task_center_tasks;