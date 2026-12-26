# 通用任务执行中心（platform/taskcenter）

## 定位

`platform/taskcenter` 是 Base 的通用任务执行管理底座，负责**任务状态、进度、统计、阶段事件、取消、历史与持久化**。它管的是“已经提交的任务如何执行和记录”，**不是定时调度器**：

- 后台执行由应用注入的 `Runner`（通常是 `platform/worker.Group`）控制生命周期；任务中心不创建自己的 goroutine 池，也不引用 Base 的 `internal` 包。
- 不负责定时调度：业务项目自行决定何时提交任务（例如业务自己的定时计划调用 `Manager.Submit`）。
- 不做自动重试、断点续跑、跨实例协调或任务优先级队列；进程重启后遗留的 `queued` / `running` / `cancel_requested` 统一标记为 `interrupted`，不自动重跑。
- 不自动同步或映射业务记录表：任务中心不读写业务表，也不提供“业务记录 ↔ 任务”的双向同步或持久化映射；需要时由业务模块在自己的表中保存关联字段。
- Base 中 `task_center_tasks` / `task_center_events` 是 Base 核心表，由 Base 核心迁移创建；业务模块不得修改。独立使用 `platform/taskcenter` 包的应用需自行创建这两张表。

## 公共 API

实际导出符号以 `platform/taskcenter` 为准（已核对 v0.2.0）：

- 入口：`New(db, runner, Options)`、`Manager.Options()`。
- 任务：`Submit`、`Get`、`GetAny`、`List`、`RequestCancel`、`Delete`、`RecoverInterrupted`、`PurgeExpired`、`PurgeBefore`。
- 执行句柄：`Handle.ID()`、`Handle.Progress(done)`、`Handle.SetStats(stats)`、`Handle.AddError(line, message)`、`Handle.Stage(stage, message)`；这些更新方法在终态后返回 `ErrFinished`。
- 类型：`Manager`、`Handle`、`Runner`、`RunFunc`、`StartRequest`、`Snapshot`、`Stat`、`Entry`、`Event`、`ListFilter`、`Status`、`Options`。
- 公开错误变量：`ErrNotFound`、`ErrTooManyRunning`、`ErrFinished`、`ErrNotCancellable`、`ErrActive`、`ErrStopped`、`ErrInvalid`、`ErrCancelledByUser`。
- 事件类型常量：`EventCreated`、`EventStarted`、`EventStage`、`EventCancelRequested`、`EventSucceeded`、`EventFailed`、`EventCancelled`、`EventInterrupted`。

### 典型调用

```go
mgr, err := taskcenter.New(db, workers, taskcenter.Options{})
if err != nil {
    return err
}
// 进程启动时执行一次：清理上次进程遗留的活动任务，不重新执行
if _, err := mgr.RecoverInterrupted(ctx); err != nil {
    return err
}

snap, created, err := mgr.Submit(ctx, taskcenter.StartRequest{
    Module: "demoapp", Type: "items-import", Title: "导入数据",
    OwnerID: actorID, OwnerName: actorName, ClientIP: clientIP, Total: total,
    IdempotencyKey: "import:" + token,
}, func(ctx context.Context, h *taskcenter.Handle) error {
    if errors.Is(context.Cause(ctx), taskcenter.ErrCancelledByUser) {
        return context.Cause(ctx)
    }
    if err := h.Stage("parse", "开始解析 CSV"); err != nil {
        return err
    }
    if err := h.Progress(done); err != nil {
        return err
    }
    if err := h.SetStats([]taskcenter.Stat{{Key: "created", Label: "新增", Value: n}}); err != nil {
        return err
    }
    if err := h.AddError(line, message); err != nil {
        return err
    }
    return nil
})
if err != nil {
    return err
}
_ = created // created=false 表示命中幂等已有任务，没有重复启动执行体

snap, err = mgr.Get(ctx, snap.ID, actorID)
if err != nil {
    return err
}
items, total, err := mgr.List(ctx, taskcenter.ListFilter{
    OwnerID: actorID, Type: "items-import", Status: taskcenter.StatusFailed,
    Query: "导入", Limit: 20, Offset: 0,
})
if err != nil {
    return err
}
_, _ = items, total

events, err := mgr.Events(ctx, snap.ID, actorID)
if err != nil {
    return err
}
_ = events

// 超级管理员全局只读视图使用 GetAny / EventsAny，不参与取消、删除等写操作
snapAny, err := mgr.GetAny(ctx, snap.ID)
if err != nil {
    return err
}
eventsAny, err := mgr.EventsAny(ctx, snap.ID)
if err != nil {
    return err
}
_, _ = snapAny, eventsAny

// 取消只能取消自己的任务；重复取消已处于 cancel_requested 的任务是幂等的
cancelSnap, err := mgr.RequestCancel(ctx, snap.ID, actorID, "用户取消任务")
if err != nil && !errors.Is(err, taskcenter.ErrFinished) {
    return err
}
_ = cancelSnap

// 应用可按系统设置动态调用 PurgeBefore；只删除 cutoff 之前已进入终态的任务
deleted, err := mgr.PurgeBefore(ctx, time.Now().AddDate(0, 0, -days))
if err != nil {
    return err
}
_ = deleted
```

补充约束：

- **来源 IP**：`StartRequest.ClientIP` 随任务落库（为空时页面显示 `—`）；Base 页面从 `ctxutil.ClientIP(r.Context())` 取值。Base 的用户导入与系统备份任务已接入。
- **幂等**：`IdempotencyKey` 非空时按 `Module + OwnerID + IdempotencyKey` 命中已有任务，返回现有快照与 `created=false`，不重复执行；空 key 每次新建。幂等键仅在任务记录保留期内有效，任务被清理后可重新使用。
- **并发上限**：`Options.MaxRunning` 默认 `DefaultMaxRunning=8`；同时非终态任务达到上限后 `Submit` 返回 `ErrTooManyRunning`。
- **限制**：`Options.MaxErrors` 默认 `DefaultMaxErrors=100`，`Options.MaxEvents` 默认 `MaxEvents=200`；错误消息超过 `MaxErrorMessageRunes=1024`、事件消息超过 `MaxEventMessageRunes=512`、阶段名超过 `MaxEventStageRunes=64` 会被截断；事件超过上限丢弃最旧记录，错误明细超过上限只累计 `ErrorTotal`。
- **提交失败**：`runner` 为 `nil` 时 `Submit` 直接返回 `ErrStopped`，不会创建任务；已登记任务但 `Runner.Go` 返回 `false` 时任务落为 `interrupted` 并返回 `ErrStopped`；`run` 为 `nil` 或请求参数非法返回 `ErrInvalid`。`Submit` 的 `ctx` 只用于提交阶段的数据库读写，不决定后台任务生命周期；后台任务使用 `Runner` 提供的父 Context，服务停止时被取消。
- **错误映射**：`ErrNotFound`（不存在或非本人任务）、`ErrFinished`（终态不可更新/取消）、`ErrNotCancellable`、`ErrActive`（活动任务不可删除）、`ErrTooManyRunning`、`ErrStopped`、`ErrInvalid`；`ErrCancelledByUser` 是传给 worker Context 的取消原因，不作为 `RequestCancel` 的返回错误。

## 状态机与取消语义

### 状态

- 活动状态：`queued`、`running`、`cancel_requested`。
- 终态：`succeeded`、`failed`、`cancelled`、`interrupted`；终态不可被进度/统计/错误/阶段更新覆盖（返回 `ErrFinished`）。
- `Status.Valid()` 判断合法状态；`Status.Terminal()` 判断终态；`Status.CanCancel()` 仅对 `queued` / `running` 返回 true（`cancel_requested` 不可再次取消，但重复请求返回当前快照、不报错）。

```text
queued ──► running ──► succeeded
  │           ├──────► failed
  │           ├──────► cancelled
  │           └──────► interrupted
  ├──► interrupted            （Runner 拒绝启动 / 重启恢复）
  └──► cancel_requested ──► cancelled / succeeded / interrupted
```

### 最终状态语义（以实际实现为准）

- **`cancelled`（用户主动取消）**：`RequestCancel` 把 `queued` / `running` 推进到 `cancel_requested`，记录事件，并以 `ErrCancelledByUser` 取消任务 Context。若执行体因取消而退出（返回错误或观察到取消），最终落 `cancelled`；若执行体还没开始就已被取消，也落 `cancelled`。任务尚未登记取消上下文时收到取消，执行体启动前会处理 `cancel_requested` 并落 `cancelled`。
- **`interrupted`（服务停止/进程退出/非正常中断）**：worker 父 Context 被服务停止取消且不是用户取消，任务落 `interrupted`；`Runner.Go` 拒绝启动时也落 `interrupted`；进程重启后 `RecoverInterrupted` 把遗留的 `queued` / `running` / `cancel_requested` 统一标记为 `interrupted`，不自动续跑。
- **`failed`（任务执行真正失败）**：任务执行体返回非 nil 错误（或 panic，被 recovered 转成错误），且不是用户取消或服务停止导致时，落 `failed`，错误写入 `Errors` / `message`。
- **特殊规则**：执行体返回 `nil` 时，即使取消或关机同时发生，也按 `succeeded` 落盘（避免已完成的结果被误报为未完成）；这与“取消后执行体返回错误 -> `cancelled`”需区分。
- **取消幂等与终态**：`RequestCancel` 对 `cancel_requested` 重复调用返回当前快照和 `nil`；对终态返回 `ErrFinished`；任务不存在或不属于该 `ownerID` 返回 `ErrNotFound`。
- **`ErrCancelledByUser`**：真实导出的公开错误变量（`platform/taskcenter/types.go`），用作任务 Context 的取消原因；执行体可用 `errors.Is(context.Cause(ctx), taskcenter.ErrCancelledByUser)` 判断是否是用户取消。

注意：`cancel_requested` 不直接等于 `cancelled`；最终状态由 worker 退出或恢复流程落盘。若 worker 在取消后仍正常返回 `nil`，按上述特殊规则是 `succeeded`。

## 归属、权限与清理

- **数据层归属**：`Get`、`Events`、`RequestCancel`、`Delete` 都必须传入 `OwnerID`，不存在或不属于该用户统一返回 `ErrNotFound`；`List` 由调用方决定过滤范围，普通页面固定传入当前用户 ID。
- **全局只读**：`GetAny` / `EventsAny` 不校验 owner，仅供超级管理员只读查看；不能用于取消或删除。
- **删除**：`Delete` 仅允许删除本人终态任务（非终态 `ErrActive`），并级联清理事件；Base 页面**不提供人工物理删除入口**，只由保留期自动清理。
- **Base 页面权限（v0.2.0 实际语义）**：
  - `tasks:read`：访问 `/admin/tasks` 列表、详情、`/state`、`/events`。普通用户只能查看自己的任务；拥有超级管理员角色的账号可查看全部任务（默认全部，可切换“我的任务”），但只是只读视图。
  - `tasks:write`：访问 `POST /admin/tasks/{id}/cancel`，并且只能取消**本人**的任务；页面取消按钮同时要求 `tasks:write` 与 `任务.OwnerID == 当前用户 ID`。超级管理员也不能取消或删除他人任务。
  - 取消的归属校验在 `platform/taskcenter` 服务层执行，路由权限不能绕过；备份页、导入进度页只在具备 `tasks:write` 时显示取消按钮。
- **保留与清理**：终态任务默认保留 `DefaultRetention=30` 天；`PurgeExpired(ctx)` 使用 Manager 默认保留期，`PurgeBefore(ctx, cutoff)` 使用显式截止时间。Base 在启动时先按系统设置「任务历史保留天数」（默认 30 天，范围 1–3650 天）清理一次，之后每 24 小时重新读取设置并清理；实际删除记录时写 `system/taskcenter/purge` 审计。

## 数据库迁移

- 在 Base 中，`db/migrations/00007_task_center.sql` 创建 `task_center_tasks` / `task_center_events`，`00008_task_center_client_ip.sql` 为任务表增加 `client_ip` 列；它们是 **Base 核心迁移**，由 Base 单独维护，业务模块不得修改这两张表。
- 表结构要点：`task_center_tasks` 状态有 CHECK 约束，`(module, owner_id, idempotency_key)` 部分唯一索引（空 key 不参与）；`task_center_events` 通过 `task_id` 外键 `ON DELETE CASCADE`。
- 独立使用 `platform/taskcenter` 包（不经 `baseapp.Open`）的应用，必须自行用 Goose migration 创建对应表；业务模块不要重复创建或覆盖 Base 核心表。
- 迁移所有权、旧数据库接管 API 缺口与独立业务版本表规则统一见 [database-migrations.md](database-migrations.md)。

## Base 接入现状

- `baseapp.Open` 创建 `taskcenter.Manager`；启动时执行 `RecoverInterrupted`；`Runtime.Run` 启动先清理一次过期任务，之后每 24 小时清理一次。
- 用户 CSV 导入（`internal/users`）与系统备份（`internal/backupview`）通过 `Runtime.Tasks().Submit` 提交任务，分别使用幂等键 `import:<token>`、`backup:<token>`；取消请求入口与进度页/备份页已接入。
- 任务中心页面（`internal/tasksview`）：`GET /admin/tasks`、`GET /admin/tasks/{id}`、`GET /admin/tasks/{id}/state`、`GET /admin/tasks/{id}/events`（`tasks:read`），`POST /admin/tasks/{id}/cancel`（`tasks:write`）。
- 旧 `platform/jobs` 仍保留用于历史测试/兼容旧代码，新业务统一使用 `platform/taskcenter`；不要再新增 `jobs.Manager` 依赖。

## 验证与已知限制

当前已验证范围（v0.2.0 代码基线）：

- `platform/taskcenter` 单测覆盖：状态转换与终态保护、失败与 panic、消息截断、用户取消传播、取消发生在 worker 启动前、服务停止与用户取消区分、重启恢复 `interrupted`、幂等与并发上限、事件/错误上限与级联删除、活动任务不可删除、归属/搜索/分页、过期清理释放幂等键、`PurgeBefore` 截止时间、nil Runner 与参数校验。
- 任务中心路由集成测试在 `tests` 包；Base 具体运行结果见 `CHANGELOG.md` 发布记录，本次文档审计重新执行的结果见提交说明。

已知限制/有意不做：

- 不做自动重试、断点续跑、定时调度、跨实例协调。
- 不提供业务记录表与任务的自动同步或持久化映射。
- 不提供人工物理删除入口（保留期自动清理）。
- 不提供旧数据库接管 API；详见 [database-migrations.md](database-migrations.md)。