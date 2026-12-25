# BASE_COMPATIBILITY.md（示例模板）

> 用途：下游项目（如 netbackup-go、baidu-face）记录自己使用的 Base 版本、兼容契约、公共 API 引用方式和 `internal/platform` 同步清单。本文件是示例，下游项目应各自维护一份，不要互相覆盖。

## 1. 基线信息

| 项目 | 值 |
| --- | --- |
| Base 模块路径 | `github.com/your-org/go-web-base`（占位，发布前替换） |
| Base 版本 / tag | 示例：`v0.2.0`（任务中心发布后） |
| 下游项目模块 | 示例：`github.com/example/netbackup-go` |
| 下游引用方式 | `require github.com/your-org/go-web-base v0.2.0` |
| 本地开发 replace | 示例：`replace github.com/your-org/go-web-base => ../go-web-base`（仅本地，不进正式构建/发布） |

## 2. 兼容契约

### 2.1 `webui.TaskSnapshot`

前六个字段保持不变：

- `status`（字符串）
- `total`（整数）
- `done`（整数）
- `stats`（数组，空值必须 `[]`）
- `errors`（数组，空值必须 `[]`）
- `error_total`（整数）

新增扩展字段均为可选（带 `omitempty`，旧消费方忽略未知字段即可）：

`id`、`module`、`type`、`title`、`owner_id`、`owner_name`、`message`、`cancel_reason`、`created_at`、`updated_at`、`started_at`、`finished_at`、`cancel_requested_at`。

`status` 在原有 `running` / `succeeded` / `failed` 基础上增加：
`queued`、`cancel_requested`、`cancelled`、`interrupted`。下游若自行判断状态，必须同时兼容终态集合
`{succeeded, failed, cancelled, interrupted}`。

`TaskProgressProps` 新增可选 `CancelURL`、`CancelCSRF`；不传时不渲染取消表单，旧调用方兼容。

### 2.2 `pkg/taskcenter` 公共 API

- 只依赖 Go 标准库，不得引用 Base 的 `internal/...`、`store`、templ 页面或 HTTP Handler。
- 迁移由应用自己的 Goose migration 管理，Base 提供 `db/migrations/00007_task_center.sql` 作为建表参考。
- 下游接入前需在自己的迁移中创建 `task_center_tasks` 与 `task_center_events`，并保证表结构兼容。
- 不使用自动重试 / 断点续跑 / 定时队列语义；进程重启后遗留活动任务只能由 `RecoverInterrupted` 标记为 `interrupted`。

## 3. 版本发布方式

1. 确认 `go.mod` 中的占位模块路径 `github.com/your-org/go-web-base` 的正式处理：替换为真实仓库地址，并同步替换仓库内全部导入路径。
2. 运行 `make check-release`，占位路径未替换会被拦截；同时运行 `go vet ./...`、`go test ./...` 与 templ/sqlc 生成物检查。
3. 在 Base 仓库打正式语义化版本 tag，例如 `v0.2.0`；后续兼容新增字段递增次版本，破坏兼容必须主版本升级并在本文件记录迁移步骤。
4. 业务项目通过正式版本引用公共包：`require github.com/your-org/go-web-base v0.2.0`；需要本地联调时只能用 `replace ... => ../go-web-base`，不得把 `replace ../go-web-base` 带入正式构建或发布。
5. 公共 `pkg/taskcenter` 发布后，业务项目通过正式版本引用，不得复制 `pkg/taskcenter` 源码到业务仓库。

## 4. NetBackup `internal/platform` 同步清单示例

> 本仓库不修改 `netbackup-go`；以下清单供下游项目落地时逐项核对。原则：**禁止整目录覆盖**，只同步清单明确允许的文件，并记录有意分叉。

| 路径（Base） | 同步策略 | 说明 / 有意分叉 |
| --- | --- | --- |
| `pkg/taskcenter/*.go` | 通过正式模块版本引用 | 不复制源码；下游只需自己的迁移 SQL 与业务适配 |
| `internal/platform/worker/*.go` | 允许按文件同步 | 下游必须与接线文档一致；有修改必须在此登记分叉原因 |
| `internal/platform/csvx/*.go` | 允许按文件同步 | 下游定制前先确认是否可回到 Base 公共层 |
| `internal/platform/csvschema/*.go` | 允许按文件同步 | 同上 |
| `internal/platform/safepath/*.go` | 允许按文件同步 | 安全关键，禁止本地弱化 |
| `internal/platform/media/*.go` | 按需同步 | Face 照片存储必须复用 Base `media.Coordinator` 语义，不另写媒体锁 |
| `internal/platform/audit/*.go` | 按需同步 | 事件类型/结果常量和白名单保持一致 |
| `internal/platform/jobs/*.go` | 不新增同步 | 旧包仅历史兼容，新任务改用 `pkg/taskcenter` |

### 有意分叉记录（示例）

| 文件 | 分叉内容 | 原因 | 计划 |
| --- | --- | --- | --- |
| `netbackup-go/internal/platform/worker/worker.go` | 无（示例：保持与 Base 一致） | — | 每次 Base 升级后 diff 复核 |
| `netbackup-go/internal/platform/media/coordinator.go` | 示例：无分叉，直接复用 Base 契约 | 统一媒体锁 | 后续如分叉需在此登记 |

## 5. 下游接入任务中心的检查表（示例）

- [ ] 在自己的 Goose migrations 中建 `task_center_tasks` / `task_center_events`（不覆盖业务表）。
- [ ] 用现有 `worker.Group` 作为 `taskcenter.Runner`，保持先 `Stop`、再 `Wait`、最后关库。
- [ ] 启动时调用 `Manager.RecoverInterrupted`，只标记不续跑。
- [ ] 保留原业务的任务所有权校验、幂等键、并发上限与部分失败语义。
- [ ] 页面复用 `webui` 的 `TaskProgress` 与统一样式，不另造一套 UI。
- [ ] 升级后运行本项目的单元、集成、安全与回归测试，并在 CHANGELOG 标注未执行的测试。