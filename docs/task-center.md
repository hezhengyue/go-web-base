# 通用任务执行中心（platform/taskcenter）

## 定位

任务中心是 `go-web-base` 内的通用任务底座，负责**状态、进度、阶段事件、取消和历史**，并持久化任务主记录与事件。

它**不是**自动重试队列、断点续跑队列或定时调度器：

- 后台执行仍由应用现有的 `worker.Group` 控制生命周期（`Go` / `Stop` / `Wait`）；`platform/taskcenter` 只依赖结构接口 `Runner`，不引用应用 `internal` 包。
- 服务重启后，遗留的 `queued` / `running` / `cancel_requested` 统一标记为 `interrupted`，不自动重跑。
- 业务模块自己的记录表不受影响；迁移由应用自己的 Goose migration 管理。

## 公共 API（`platform/taskcenter`）

```go
mgr, err := taskcenter.New(db, workers, taskcenter.Options{})
// 进程启动时执行一次：把上次遗留的活动任务标成 interrupted，不自动续跑
recovered, err := mgr.RecoverInterrupted(ctx)

snap, created, err := mgr.Submit(ctx, taskcenter.StartRequest{
    Module: "persons", Type: "persons-import", Title: "导入人员",
    OwnerID: actorID, OwnerName: actorName, ClientIP: clientIP, Total: total,
    IdempotencyKey: "import:" + token,
}, func(ctx context.Context, h *taskcenter.Handle) error {
    h.Stage("解析", "开始解析 CSV")
    h.Progress(done)
    h.SetStats([]taskcenter.Stat{{Key: "created", Label: "新增", Value: n}})
    h.AddError(line, message)
    return err
})

snap, _ = mgr.Get(ctx, id, ownerID)
items, total, _ := mgr.List(ctx, taskcenter.ListFilter{OwnerID: ownerID, OwnerName: "alice", Type: "backup", Status: taskcenter.StatusFailed, Query: "导入", Limit: 20, Offset: 0})
events, _ := mgr.Events(ctx, id, ownerID)
// 超级管理员全局只读视图：GetAny / EventsAny 不校验 owner，仅用于读取
snapAny, _ := mgr.GetAny(ctx, id)
eventsAny, _ := mgr.EventsAny(ctx, id)
_, _ = mgr.RequestCancel(ctx, id, ownerID, "用户取消任务")
deleted, _ := mgr.PurgeExpired(ctx)
// 应用按系统设置中的保留天数动态清理：只删除 cutoff 之前进入终态的任务
deleted, _ = mgr.PurgeBefore(ctx, time.Now().AddDate(0, 0, -days))
```

- 归属：`Get` / `Events` / `RequestCancel` / `Delete` 都按 `OwnerID` 校验，非本人或不存在统一返回 `ErrNotFound`。`GetAny` / `EventsAny` 仅供超级管理员只读查看，不参与取消/删除等写操作。
- 来源 IP：`StartRequest.ClientIP` 随任务落库（为空时页面显示 `—`），由调用方从请求上下文 `ctxutil.ClientIP` 传入；Base 的用户导入与系统备份任务已接入。
- 幂等：`Module + OwnerID + IdempotencyKey` 在保留期内只对应一个任务；空 key 每次新建。
- 并发上限：默认同时非终态任务 `MaxRunning=8`，超出返回 `ErrTooManyRunning`。
- 错误映射：`ErrStopped`（worker 已停止）、`ErrFinished`（终态不可更新/取消）、`ErrNotCancellable`、`ErrActive`（活动任务不可删）、`ErrInvalid`。
- 限制：错误明细最多 `MaxErrors=100` 条，事件最多 `MaxEvents=200` 条；错误消息 1024 字符、事件消息 512 字符、阶段名 64 字符；`DefaultRetention=30天` 是 `PurgeExpired` 的默认保留期，Base 通过 `PurgeBefore` 按系统设置动态传入截止时间。
- `Manager.Options()` 返回补齐默认值后的配置副本。

## 状态机

```
queued ──► running ──► succeeded
                ├───► failed
                ├───► cancelled           （用户取消：cancel_requested 后 worker 退出）
                └───► interrupted         （服务停止 / 重启恢复）
queued/running ──► cancel_requested ──► cancelled / interrupted / failed
```

- 终态：`succeeded`、`failed`、`cancelled`、`interrupted`，进入终态后进度/统计/错误/阶段更新返回 `ErrFinished`。
- 用户取消：`RequestCancel` 把状态改为 `cancel_requested` 并以 `ErrCancelledByUser` 取消任务 Context；worker 返回后落 `cancelled`。重复取消幂等。
- 服务停止：worker Context 被父 Context 取消，任务落 `interrupted`。
- 执行体返回 `nil` 时即使取消/关机同时发生也按 `succeeded` 落盘，避免已完成结果被误报。
- 执行体 panic 会被兜底转为 `failed`，不影响进程。
- 事件类型：`created`、`started`、`stage`、`cancel_requested`、`succeeded`、`failed`、`cancelled`、`interrupted`。

## 数据库迁移

`db/migrations/00007_task_center.sql` 新增：

- `task_center_tasks`：任务主记录，状态有 CHECK 约束，`(module, owner_id, idempotency_key)` 部分唯一索引（空 key 不参与），按用户创建时间和状态更新时间建索引。
- `task_center_events`：阶段事件，`task_id` 外键 `ON DELETE CASCADE`。
- `00008_task_center_client_ip.sql`：为 `task_center_tasks` 增加 `client_ip` 列（老任务默认空串）。

不修改任何业务表（用户、备份、审计等）。

## Base 接入

- `internal/app/app.go`：`Open` 与 `newHandler` 都会创建 `taskcenter.Manager`；启动时执行 `RecoverInterrupted`；`Run` 启动先按系统设置「任务历史保留天数」清理一次过期任务，之后每 24 小时重新读取设置并清理；实际删除记录时写一条 `system/taskcenter/purge` 审计。
- 用户导入 `internal/users`：`Submit` 幂等键 `import:<token>`，保留逐行错误、统计、邮件未知结果与回滚语义；取消按钮指向导入进度页。
- 系统备份 `internal/backupview`：`Submit` 幂等键 `backup:<token>`，保留单任务锁与审计语义；取消按钮指向备份页。
- 任务中心页面 `internal/tasksview`：
  - `GET /admin/tasks`：普通用户只显示自己的任务；超级管理员默认显示全部任务，可切换「全部任务 / 我的任务」并按操作者、任务状态、任务类型筛选；展示操作者与来源 IP；
  - `GET /admin/tasks/{id}`：任务详情与阶段事件（含来源 IP）；普通用户仅本人，超级管理员可只读查看他人任务；
  - `GET /admin/tasks/{id}/state`：`TaskSnapshot` JSON（`Cache-Control: no-store`）；
  - `GET /admin/tasks/{id}/events`：事件 JSON；
  - `POST /admin/tasks/{id}/cancel`：请求取消（CSRF、归属校验，只能取消自己的任务；`next` 仅允许 `/admin/` 站内路径）。
- 任务记录不提供人工物理删除入口，由系统设置「任务历史保留天数」（默认 30 天，范围 1–3650 天）自动清理；`platform/taskcenter` 的 `Delete` 仅作为底层 API 保留。
- 路由守卫在 `internal/app/routes.go` 统一声明：查看使用 `tasks:read`，取消使用 `tasks:write`；取消的归属仍由服务层按当前登录用户校验。备份页/导入页只有具备 `tasks:write` 时才显示请求取消按钮。

## 测试记录（2026-12-25 实际执行）

环境：Windows，Go 1.27.4（`go.mod` 要求 Go 1.26.0），`CGO_ENABLED=0`。

| 范围 | 命令 | 结果 |
| --- | --- | --- |
| 静态检查 | `go vet ./...` | 通过 |
| 任务中心单测 | `go test ./platform/taskcenter -count=1` | 通过 |
| 用户导入单测 | `go test ./internal/users -count=1` | 通过（导入测试已迁移到 taskcenter） |
| 备份单测 | `go test ./internal/backupview -count=1` | 通过 |
| 任务中心路由集成 | `go test ./tests -run TestTaskCenter -count=1` | 通过 |
| 全量测试 | `go test ./... -count=1` | 通过（含 `platform/taskcenter`、`internal/users`、`internal/backupview`、`tests`、`webui/components`、`webui/preview`、`webui/static` 全部 50 个包/条目） |
| `templ` 生成物 | `bin\templ.exe generate .\webui\components .\internal\users .\internal\tasksview` | 已生成并随源码提交 |
| `-race` / 跨平台 | 未执行 | 本机 `CGO_ENABLED=0`，未做 Windows/Linux 双平台实机验证 |

## 分阶段实施摘要

| 阶段 | 内容 | 验证 |
| --- | --- | --- |
| Phase 0 | 确认基线、状态机、表结构、公共 API 范围与迁移策略；`platform/taskcenter` 与 `00007_task_center.sql` 落地 | 单测覆盖状态/事件/取消/恢复/幂等/上限/级联删除 |
| Phase 1 | 公共 API 稳定化：`Manager`/`Handle`/`Runner`、取消原因区分、重启中断恢复、过期清理 | `go test ./platform/taskcenter -count=1` 通过 |
| Phase 2 | 迁移用户 CSV 导入到任务中心，保留幂等、并发上限、部分失败、邮件回滚语义 | `go test ./internal/users -count=1` 通过 |
| Phase 3 | 迁移系统备份到任务中心，保留单任务互斥与审计语义；扩展 `webui` TaskSnapshot/TaskProgress 兼容字段 | `go test ./internal/backupview ./webui/components -count=1` 通过 |
| Phase 4 | 任务历史/详情/事件/状态/取消/删除页面与路由、导航、文档、全量回归 | `go vet ./...`、`go test ./... -count=1` 通过；新增 `tests/task_center_test.go` |

## 已知限制与有意不做

- 不做自动重试、断点续跑、定时调度、跨实例协调。
- 任务历史默认保留 30 天，可在系统设置「任务历史保留天数」调整为 1–3650 天，终态任务由定期清理删除。
- 事件超过 200 条会丢弃最旧事件；错误明细超过 100 条只累计总数。
- 普通用户的任务页面只显示自己的任务；超级管理员可只读查看全部任务，但不能取消或删除他人任务。
- 旧 `platform/jobs` 仍保留但不再被用户导入/备份使用，新业务不要继续接入。
- 公共模块路径已统一为 `github.com/hezhengyue/go-web-base`（仓库当前为 Public）；当前可引用版本为 `v0.2.0`，发布与版本引用规则见 `BASE_COMPATIBILITY.md`。