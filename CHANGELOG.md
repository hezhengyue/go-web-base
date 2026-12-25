# 变更记录

## 2026-12-25 · 通用任务执行中心（任务中心）

### 新增

- `pkg/taskcenter`：跨项目复用的任务执行中心公共 API，只依赖 Go 标准库。
  - 状态机：`queued`、`running`、`succeeded`、`failed`、`cancel_requested`、`cancelled`、`interrupted`；终态不可被后续进度/统计覆盖。
  - 持久化：任务主记录与阶段事件；应用自己的 Goose migration `db/migrations/00007_task_center.sql` 建表，包内不自动建表。
  - 取消：用户取消把 `ErrCancelledByUser` 传入真实 worker Context；服务停止由 worker Context 取消并落 `interrupted`；进程重启时遗留活动任务统一标记 `interrupted`，不自动续跑。
  - 事件/错误上限：单任务最多保留 200 条事件、100 条错误明细；错误消息 1024 字符、事件消息 512 字符、阶段名 64 字符；终态任务保留 30 天后由 `PurgeExpired` 清理。
  - 删除终态任务时显式级联清理事件；活动任务拒绝删除。
  - `TaskSnapshot` 原有六字段 `status/total/done/stats/errors/error_total` 完全兼容，扩展字段向后兼容。
- `internal/tasksview`：任务中心页面与接口（`/admin/tasks` 列表/详情/状态/事件/取消/删除），只允许查看和操作当前登录用户自己的任务。
- 导航新增「任务中心」入口。
- `tests/task_center_test.go`：任务中心路由的归属隔离、筛选分页、事件、级联删除、CSRF 与安全跳转测试。

### 变更

- 用户 CSV 导入迁移到 `pkg/taskcenter`：保留原任务所有权、幂等键（`import:<token>`）、并发上限、部分失败语义与后台 worker 生命周期；重启后任务不再依赖内存。
- 系统备份迁移到 `pkg/taskcenter`：保留单任务互斥、审计语义（备份成功后审计失败只记警告）、下载与删除行为。
- `webui` 的 `TaskSnapshot` / `TaskProgress` / `task-progress.js` 支持新增状态、取消入口与终态刷新；旧六字段调用方无需改动。
- `internal/web/taskview` 适配器改为从 `taskcenter.Snapshot` 转换。
- 原有 `internal/platform/jobs` 保留为旧轻量任务包（仅历史测试引用），新业务任务统一使用 `pkg/taskcenter`。

### 文档

- 新增 `docs/task-center.md`：公共 API、状态机、接入方式、测试记录与已知限制。
- 新增 `BASE_COMPATIBILITY.md` 示例：下游项目兼容契约、版本引用策略与 NetBackup `internal/platform` 同步清单。
- 更新 `README.md`、`docs/development.md`、`docs/import-export.md` 与 `webui/docs/README.md` 中的任务说明。