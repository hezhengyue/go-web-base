# BASE_COMPATIBILITY.md

> 接入 Base 的独立业务项目应各自维护一份兼容记录，引用 Base 正式版本；不要在业务仓库复制 Base 公共代码。本文件中的 Base 模块与兼容契约由 `go-web-base` 维护。

## 1. 基线信息

| 项目 | 值 |
| --- | --- |
| Base 模块路径 | `github.com/hezhengyue/go-web-base` |
| 当前发布版本 | `v0.2.0`（公共 UI 架构治理、真实业务页面 UI 标准化、即时搜索无匹配状态与无障碍提示、导入进度浏览器回归） |
| 历史发布版本 | `v0.1.1`（Tag 指向提交 `7e80d5d`）、`v0.1.0`（Tag 指向提交 `f3f6cbe`），均保留不变 |
| 下游项目模块 | 示例：`example.com/yourapp` |
| 下游引用方式 | `require github.com/hezhengyue/go-web-base v0.2.0`；后续按实际发布的新 Tag 升级 |
| 本地开发 replace | 仅限 `replace github.com/hezhengyue/go-web-base => ../go-web-base`，不得进入正式构建或发布 |
| 外部接入文档 | `docs/integration.md` |
| 公共 API 清单 | `docs/api.md` |
| 数据库迁移边界 | `docs/database-migrations.md`（权威说明，含旧库接管 API 缺口） |
| 升级与自动更新 | `docs/upgrading.md` |

## 2. 平台公共契约

### 2.1 初始化入口

- 业务项目唯一初始化入口：`platform/baseapp.Open(cfg, baseapp.Options{...})`。
- Base 自动提供：登录/退出、Session、用户、角色与 RBAC、路由权限与安全中间件、审计日志、系统设置、公共 UI/布局/菜单、系统备份、任务中心、CSV、邮件、TLS、系统服务。
- 业务项目只注册自己的 `baseapp.Module`：权限、菜单、路由、设置项、数据库迁移、审计 detail 扩展字段。
- 业务项目禁止导入 `github.com/hezhengyue/go-web-base/internal/...`。
- 公共页面由 Base 统一提供，业务项目不得复制登录、用户、角色、审计、设置、任务中心等模板。

### 2.2 公共包路径

- `platform/baseapp`、`platform/config`、`platform/database`、`platform/rbac`、`platform/audit`、`platform/session`、`platform/settings`、`platform/security`、`platform/service`、`platform/taskcenter`、`platform/worker`、`platform/backup`、`platform/media`、`platform/mail`、`platform/csvx`、`platform/csvschema`、`platform/safepath`、`platform/tlsutil`、`platform/logger`、`platform/ctxutil`、`platform/timeouts`、`platform/dberr`。
- `platform/web/...`：公共页面 Shell、httpx、导航、Flash、中间件、路由、品牌资源、任务视图适配。
- `webui/...`：公共 UI 组件、布局、静态资源。
- `platform/taskcenter` 由原 `pkg/taskcenter` 迁入，不再保留 `pkg/taskcenter` 双入口。
- 原 `internal/platform/*` 与 `internal/config` 迁移到 `platform/*`、`platform/config`；旧 `internal/web/*` 通用包迁移到 `platform/web/*`，`cmd/server` 与 Base 内部页面继续保留。

### 2.3 任务中心兼容

`taskcenter.Snapshot` 前六字段保持不变：

- `status`、`total`、`done`、`stats`、`errors`、`error_total`。

扩展字段（`id`、`module`、`type`、`title`、`owner_id`、`owner_name`、`message`、`cancel_reason`、`created_at`、`updated_at`、`started_at`、`finished_at`、`cancel_requested_at`）向后兼容。

状态：`queued`、`running`、`succeeded`、`failed`、`cancel_requested`、`cancelled`、`interrupted`；终态集合 `{succeeded, failed, cancelled, interrupted}`。

### 2.4 数据库与迁移边界

权威说明见 `docs/database-migrations.md`，要点：

- 每个业务产品独立部署、独立 SQLite 数据库；不是多个产品共享一个库。
- Base 核心表：`users`、`roles`、`role_permissions`、`user_roles`、`sessions`、`audit_logs`、`app_settings`、`task_center_tasks`、`task_center_events`，以及 Base 核心迁移版本表 `goose_db_version`。这些表及 Base 核心迁移历史由 Base 独占维护，业务模块不得 `ALTER/DROP` 或直接写入迁移历史记录。
- Base 核心迁移全部位于 Base 的 `db/migrations/`（当前包含 `00001_init.sql` 至 `00008_task_center_client_ip.sql`）；归属按模块、表所有权和 `baseapp.Open`/`database.MigrateAll` 执行入口判定，不按文件编号范围判定。
- 业务迁移由 `database.Migration{Name, FS, Dir}` 注册，使用独立版本表 `goose_<name>_db_version`（例如 `goose_demoapp_db_version`），只能创建/修改自己的业务表。
- 下游项目不得通过删除 Base 的 `goose_db_version` 记录解决迁移冲突；业务权限与角色迁移不得通过直接写 Base 的 `role_permissions` 等核心表完成。
- 业务表建议加模块前缀，不对 `users` 等核心表建外键。
- `v0.2.0` **不提供**旧数据库的 Legacy Migration / Database Adoption 公共 API；`database.LegacyDatabaseFiles` 只检测旧布局并拒绝启动。当前不支持下游自行修改或接管 Base 核心迁移历史，设计与缺口见 `docs/database-migrations.md`。

### 2.5 事件/审计/设置/权限扩展

- RBAC：`rbac.ReadWriteModule` / `rbac.ReadOnlyModule` 注册 `key:read` / `key:write`；重复或与内置重名启动失败；内置超管自动拥有全部已注册权限。
- 菜单：`baseapp.Menu` 注册到 `main`/`admin` 分组，重复 `Href` 启动失败，按当前账号有效权限过滤。
- 设置：`settings.Definition` 注册到 Base 设置系统，键重复启动失败；业务 Key 建议带模块前缀；设置页按注册定义统一渲染和校验。
- 审计：业务通过 `Runtime.Audit().Record` 写入统一 `audit_logs`；扩展 detail 字段通过 `Module.AuditDetailKeys` 注册，敏感字段名（password/token/secret 等）会被拒绝或脱敏。
- 任务中心权限：`tasks:read` 允许查看任务（普通用户只看自己的，超级管理员可只读全部）；`tasks:write` 只允许取消本人任务，不能取消他人任务；任务中心是执行记录管理，不提供定时调度或业务记录双向同步。完整语义见 `docs/task-center.md`。

## 3. 版本发布方式

1. 确认 `go.mod` 模块路径为 `github.com/hezhengyue/go-web-base`，运行 `make check-release`。
2. 运行 `gofmt`、`go vet ./...`、`go test ./...`、`go build ./...`、`make check-generated`、`make test-external`。
3. 在 Base 仓库打语义化版本 Tag（后续版本例如 `v0.2.1`，已有已推送的 Tag 不得移动）并通过 GitHub Release 说明变更与安全修复。
4. 业务项目通过 `require github.com/hezhengyue/go-web-base vX.Y.Z` 引用；Dependabot/CI 按 `docs/upgrading.md` 配置。
5. Base 更新不会自动改变已编译业务程序；必须升级模块版本、重新编译、测试并部署。

## 4. 业务项目接入检查表

- [ ] 独立 Git 仓库、独立 Go Module，按正式版本引用 `github.com/hezhengyue/go-web-base`。
- [ ] 只导入 `platform/...` 与 `webui/...`，不导入 Base `internal/...`。
- [ ] 使用 `baseapp.Open` 初始化，不复制登录/用户/角色/审计/设置/任务中心/公共布局。
- [ ] 业务权限、菜单、路由、设置、迁移、审计 detail 字段通过 `baseapp.Module` 注册。
- [ ] 数据库迁移只用本模块迁移集与独立版本表，不修改 Base 核心表，不修改/删除 Base 的 `goose_db_version` 记录。
- [ ] 不依赖尚未提供的旧数据库接管 API；旧库处理方式见 `docs/database-migrations.md`。
- [ ] 业务任务通过 `Runtime.Tasks().Submit` 提交，任务页面由 Base `/admin/tasks` 提供。
- [ ] 业务页面使用 `applayout.Page` 或 `webui/layouts.Shell`，不另做相同布局。
- [ ] 仓库当前为 Public，可直接通过 Go Module 拉取，无需 `GOPRIVATE` 或私有凭据；若以后改回私有，再配置 `GOPRIVATE=github.com/hezhengyue/*` 与只读凭据。`replace` 仅限本地且不提交。
- [ ] 升级 Base 后运行编译、单元/集成/权限/迁移回归、`gofmt`、`go vet`、`govulncheck` 与独立构建。