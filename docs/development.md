# Base 开发规范

这份文档只约束 `go-web-base` 的通用层。业务项目不要把业务表、业务 API 和特定业务策略塞回 Base。

## 后台任务：统一走 worker.Runner

`platform/worker` 管理后台 goroutine 的生命周期；`platform/taskcenter` 负责任务状态、进度、阶段事件、取消、历史与持久化。两者不要合并：

- `worker.Runner.Go(func(context.Context)) bool` 是业务模块唯一允许的后台任务入口。
- `platform/worker.Group` 由 `app` 创建并注入；`Go` 在服务停止后返回 `false`，调用方必须拒绝任务，不得退回裸 `go fn()`。
- 运行中的 worker 共享一个可取消 context；服务停止时取消，业务循环应检查 `ctx.Err()`。
- `Group.Wait()` 必须在 `Stop()` 之后调用，等待所有已接受的任务退出。

关机顺序固定为：停止接收 HTTP 新请求/新任务 → `Worker.Stop()` 拒绝新 worker → 取消运行中 worker → `Worker.Wait()` → 清理协程退出 → `Run` 返回 → 调用方关闭数据库。任何 worker 都不允许在数据库关闭后继续访问数据库。

业务模块注入方式：

```go
type Handler struct {
    workers worker.Runner
}

func (h *Handler) WithWorkers(w worker.Runner) *Handler {
    h.workers = w
    return h
}
```

`app.newHandler` 把同一个 `*worker.Group` 注入用户导入、备份等模块。新增模块时同样注入，不要各自建 goroutine 管理器。

## 任务中心（platform/taskcenter，新业务统一使用）

新业务模块的后台任务**必须**使用 `platform/taskcenter`，不要再接入 `platform/jobs`：

- `platform/taskcenter` 是公共包，只依赖 Go 标准库，不得引用 Base 的 `internal/...`、`store`、templ 页面、业务模块或 HTTP Handler。
- 任务主记录与阶段事件使用 `task_center_tasks` / `task_center_events`。在 Base 中它们是 Base 核心表，由 Base 核心迁移 `db/migrations/00007_task_center.sql` 与 `00008_task_center_client_ip.sql` 创建和维护，业务模块不得修改；独立使用 `platform/taskcenter` 包的应用需自行用 Goose migration 创建这两张表。迁移所有权与旧库接管边界见 [database-migrations.md](database-migrations.md)。
- 可选状态：`queued`、`running`、`succeeded`、`failed`、`cancel_requested`、`cancelled`、`interrupted`；终态不可被进度/统计覆盖。
- 创建只有 `Manager.Submit` 一个入口：带 `IdempotencyKey` 时按 `Module + OwnerID + Key` 幂等；并发上限 `MaxRunning`。`runner` 为 nil 时 `Submit` 直接返回 `ErrStopped` 且不创建任务；已登记任务但 `Runner.Go` 返回 false 时任务落为 `interrupted` 并返回 `ErrStopped`。
- 取消：`Manager.RequestCancel` 改状态为 `cancel_requested`，并以公开错误变量 `ErrCancelledByUser` 取消真实 worker Context；worker 因取消退出/返回错误后落 `cancelled`（重复取消 `cancel_requested` 是幂等的；已终态返回 `ErrFinished`）。服务停止由父 Context 取消并落 `interrupted`。执行体返回 `nil` 时即使取消/关机同时发生也按 `succeeded` 落盘；进程重启后遗留活动任务由 `RecoverInterrupted` 标 `interrupted`，不自动续跑。
- 任务执行体通过 `*taskcenter.Handle` 更新进度/统计/错误/阶段事件；终态后调用返回 `ErrFinished`。错误明细默认最多 100 条、事件最多 200 条（可由 `Options` 调整），消息与阶段名有字符上限。
- 任务查询/取消/删除必须带 `OwnerID`（非本人统一 `ErrNotFound`）；活动任务不可删除，删除终态任务会级联清理事件。Base 页面不提供人工删除入口，仅使用保留期自动清理；超级管理员全局查看使用只读的 `GetAny` / `EventsAny`，取消/删除仍只允许本人。
- 终态任务默认保留 30 天，由 `PurgeExpired` 清理；Base 通过系统设置「任务历史保留天数」（1–3650 天）调用 `PurgeBefore` 动态清理，启动先跑一次、之后每 24 小时一次。
- 页面/API 复用 `webui` 的 `TaskProgress`；任务历史页面按 `tasks:read` 查看、`tasks:write` 取消自己的任务，普通用户只看自己的任务，超级管理员可只读查看全部任务但只能取消自己的任务。完整语义见 [task-center.md](task-center.md)。
- 现有参考实现：用户 CSV 导入（`internal/users`）、系统备份（`internal/backupview`）、任务中心页面（`internal/tasksview`）。

### jobs.Manager 的能力边界（旧包，仅历史兼容）

`platform/jobs.Manager` 是**进程内**任务状态管理器：

- 能记录 running/succeeded/failed、进度、统计项和错误明细；
- 不能持久化，进程重启或崩溃后任务状态会丢失；
- 不负责断点续跑、重试、定时调度或跨实例协调；
- 不能保证“已经开始的事务/已消费的消息”在重启后自动恢复。

用户导入与系统备份已迁移到 `platform/taskcenter`；`platform/jobs` 目前只被历史测试引用，新业务不要再使用，也不要把它当持久化队列。

## 审计事件：先校验，再写库

`platform/audit` 提供事件类型和结果常量：

- 事件类型：`audit.EventAuthentication`、`EventAuthorization`、`EventDataChange`、`EventSecurity`、`EventSystem`；
- 结果：`audit.OutcomeSuccess`、`audit.OutcomeFailure`。

`Recorder.Record` 在执行 SQL 前调用 `Event.Validate()`。非法类型（例如 `"data"`）和非法结果会直接返回错误，不会被静默改写成合法值。数据库的 `CHECK` 约束保留，作为第二道保护。

业务代码必须用常量，不要手写字符串。审计明细只能使用 `security.detailKeys` 白名单里的字段；新增字段先改白名单并补测试。

## 导出：两段式审计

所有 CSV 导出（用户、审计日志以及以后新增的敏感导出）统一按两段写审计：

1. **发起**：查询、字段格式化、全部行预构造完成后，写响应头/文件内容之前，写 `authorization/<module>/export`，`detail.phase=started`，带筛选条件和条数。审计写失败时必须在响应开始前拒绝导出，返回 5xx。
2. **服务端写出结果**：CSV `Flush` 完成后，写 `export_result`，成功为 `outcome=success`、`detail.phase=written`；`Write`/`Flush` 失败为 `outcome=failure`、`detail.phase=write_failed`，并带 `error`。这一条是“尽力记录”，因为响应可能已经开始发送。

服务端 Write 成功只代表数据写进了连接，不代表客户端已经完整保存文件；审计文案不要写成“客户端已成功下载”。不要把密码、完整身份证号、签名 URL 等敏感参数放进 detail。

## 上传与品牌图片

- 品牌图片上传只接受 PNG、JPEG/WebP、ICO；不再接受新 SVG。只检查文件开头 `<` 不能证明 SVG 安全，Base 不维护自定义 SVG 白名单清理器。
- 已有历史 SVG 文件仍按 `image/svg+xml` 提供，并保留 `X-Content-Type-Options: nosniff` 与 `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'`，但这不是新上传的入口。
- 文件内容必须按魔数/解码检查，不能只信扩展名或客户端 MIME。

## 媒体文件与备份一致性

### 公共契约（使用媒体目录的业务模块必须遵守）

`platform/media.Coordinator` 是 `data/media` 变更与备份快照的进程级协调器。`app` 只创建一次，同时注入 `settingsview` 和 `platform/backup`。所有会写 `data/media/` 的业务模块必须接收并复用这个**同一个** `*media.Coordinator`，不得在业务模块里调用 `media.NewCoordinator()`，也不得自己建文件锁或直接删除媒体文件。

- 新文件先写入：随机名 + `O_EXCL`，不覆盖已有文件。
- 再更新数据库中的文件引用。
- 最后删除旧文件；失败时清理刚写入的新文件，保留旧文件和旧引用。
- 不允许原地修改已有媒体文件；备份可能在共享锁内硬链接当前文件。
- 备份持 `Snapshot` 共享锁期间，任何媒体写入都必须等待 `Mutate`，不能绕开协调器。
- 该契约面向单进程、单实例部署；多进程共享 `data/` 不在支持范围。

### 进程级运行时状态

由设置页下发的值（站点名、Logo/favicon、口令策略、flash Cookie 名）统一保存在 `platform/appstate` 的一份不可变快照里，一次原子发布，不再由 `applayout`、`security`、`flash` 各自持有可变全局。`settings.Store` 的订阅回调负责发布整份快照；`session.Manager` 的会话限制是实例级状态，不进快照。

Cookie 名带监听端口是为了同机多**进程**隔离；同一进程内的 `appstate` 快照与 worker、任务管理器、媒体协调器都是单例。`app.NewHandler` 每次调用都会重新绑定这份快照，因此不支持在同一进程里装配两个不同实例；装配本身串行化，检测到不同监听地址时会打警告。

`settingsview` 是 Base 内的参考实现：保存 Logo/favicon 时在 `Mutate` 内完成写文件、写数据库、删旧文件。业务模块接入时从 `app` 注入同一个 coordinator，不要复制这套锁。

媒体文件按不可变对象处理，更新顺序固定：

1. 在 `Coordinator.Mutate` 独占区内写入新文件（随机名 + `O_EXCL`，不覆盖旧文件）。
2. 更新数据库中的文件引用。
3. 删除旧文件。
4. 任一步失败时删除刚写入的新文件，保留旧文件和旧引用。

备份在 `Coordinator.Snapshot` 共享区内完成 `VACUUM INTO` 和媒体/证书暂存，之后才压缩。这样不会出现“数据库指向旧 Logo、ZIP 里只有新 Logo”的组合。不要在原文件上原地改写；需要替换时写新文件再切换引用。

备份是单任务操作：`Store.Create` 用 `TryLock` 拒绝并发，数据库快照和媒体暂存放在系统临时目录下的随机 staging 目录内（不在 `data/` 内，避免服务预检查看到临时硬链接），最终 ZIP 先写同目录随机临时文件再原子改名；结束后整体删除。媒体/证书目录里的符号链接、junction 或特殊文件会让备份失败，不能静默跳过；缺失的 `media/`、`certs/` 目录允许为空。

恢复步骤见 `docs/backup-restore.md`，尤其是必须清理 SQLite 的 `goweb.db-wal`、`goweb.db-shm`、`goweb.db-journal`。

备份审计跟随实际结果：创建成功并落盘后才写 `system/backup` 成功审计，审计失败只把警告挂到已完成任务上，不把备份改判为失败；删除先执行，再按实际结果写 `authorization/delete` 的成功或失败审计，审计失败不回滚已完成的删除，只保留日志。下载先打开文件，再写 `authorization/download` 的 `phase=started` 成功审计，审计失败不发送文件；打开失败写 `outcome=failure`、`phase=open_failed`。`download` 成功只表示服务端已通过审计并开始发送，不代表客户端已完整保存。

## 不要放进 Base

具体业务 API、业务表、业务数据清理、特定来源白名单以及文件命名和生命周期都属于业务项目。Base 只提供 `safepath`、上传限额、审计、任务状态、worker 生命周期等通用底座。

远程 URL 下载本身是合理业务需求；如果未来多个项目都需要，再单独设计可配置策略的通用 HTTP Fetcher，不要把单个项目的特定信任策略强塞进所有 Base 项目。
