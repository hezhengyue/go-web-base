# Base 开发规范

这份文档只约束 `go-web-base` 的通用层。业务项目（人员档案、百度人脸、照片下载等）不要把业务表、业务 API 和特定网络信任策略塞回 Base。

## 后台任务：统一走 worker.Runner

`internal/platform/worker` 管理后台 goroutine 的生命周期；`platform/jobs.Manager` 只管理任务进度和结果。两者不要合并：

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

## jobs.Manager 的能力边界

`platform/jobs.Manager` 是**进程内**任务状态管理器：

- 能记录 running/succeeded/failed、进度、统计项和错误明细；
- 不能持久化，进程重启或崩溃后任务状态会丢失；
- 不负责断点续跑、重试、定时调度或跨实例协调；
- 不能保证“已经开始的事务/已消费的消息”在重启后自动恢复。

重要业务如果需要重启后恢复，必须由业务模块自己建数据库任务表或 Outbox，记录任务 ID、输入、进度、结果和错误摘要；jobs 只作为前端进度展示的轻量适配层，不要为了通用 Base 默认引入重量级任务引擎。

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

## 不要放进 Base

百度人脸 API、人员档案表、人脸库清理、`source_image_url` 的特定来源白名单、照片命名和生命周期都属于业务项目。Base 只提供 `safepath`、上传限额、审计、任务状态、worker 生命周期等通用底座。

远程 URL 下载本身是合理业务需求；如果未来多个项目都需要，再单独设计可配置策略的通用 HTTP Fetcher，本次不要为单个项目把特定网络信任策略强塞进所有 Base 项目。
