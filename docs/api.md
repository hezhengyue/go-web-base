# Base 公共 API 说明

模块路径：`github.com/hezhengyue/go-web-base`。业务项目只能导入 `platform/...` 与 `webui/...` 等公开路径，**禁止导入 `internal/...`**。

## 1. 入口与编排

| 包 | 主要 API | 说明 |
| --- | --- | --- |
| `platform/baseapp` | `Open(cfg, Options)`、`Module`、`Menu`、`Route`、`Guard*`、`FromContext`、`Runtime.*`、`ServiceMetadata` | 唯一推荐初始化入口；自动装配 Base 核心能力并合并业务模块注册 |
| `platform/config` | `Load`、`LoadExisting`、`LoadDefaults`、`LoadFrom`、`Config.SetAppDir` | 三项运行配置与派生路径；业务只传 `AppID/DisplayName` 到 baseapp |
| `platform/service` | `Metadata`、`OSConfigFor`、`NewProgramWith`、`PrepareFor`、`AfterInstallFor`、`DisableAutoStartFor`、`RollbackInstallFor`、`PreflightInstallPathFor` | 参数化 OS 服务安装/运行；`NewProgram` 保留 Base 默认身份 |

`baseapp.Options`：

- `AppID`：必填，小写字母开头，仅含小写字母、数字、下划线、连字符；用于服务和业务身份。
- `DisplayName`：站点默认名称与展示名；留空回退 `AppID`。
- `Logger`：可选；默认 `slog.Default()`。
- `Modules`：业务模块列表。
- `DisableBootstrap`：服务模式置 `true`，数据库未初始化时拒绝启动。

`Runtime`：`DB()`、`Tasks()`、`Audit()`、`Settings()`、`Handler()`、`Run(ctx)`、`WaitReady(ctx)`、`Close()`、`Config()`、`Bootstrapped()`、`InitialAdminPassword()`、`Options()`。

## 2. 核心公共包

| 包 | 说明 |
| --- | --- |
| `platform/rbac` | 权限目录、`ReadWriteModule` / `ReadOnlyModule`、`Configure`/`ResetCatalog`、`EffectivePermissions`、`Allows`、`ValidatePermissions` |
| `platform/audit` | `Recorder`、`Event`、常量；`New(db, log)`、`NewTx(tx, log)`、`Record(ctx, event)` |
| `platform/session` | Session 管理；`New(db, ttl, secure, addr)`、`WithTx(tx)`、Cookie/CSRF/限制 |
| `platform/settings` | `Definition`、`Configure`、`Definitions`、`Store.Get`、`Update(ctx, db, log, values, actor)`、`ResetDefaults` |
| `platform/security` | 口令策略、用户名/邮箱/角色名校验、Token、`ConfigureDetailKeys`、`BuildDetail` |
| `platform/database` | `Open`、`Migrate`、`MigrateModule`、`MigrateAll`、`Seed*`、`CheckDataRoot/CheckDataMounts`、`Migration`、`LegacyDatabaseFiles` | 核心迁移与业务迁移边界见 [database-migrations.md](database-migrations.md)；`LegacyDatabaseFiles` 只检测旧布局并拒绝启动，不是旧库接管 API |
| `platform/taskcenter` | `Manager`、`Handle`、`Runner`、`StartRequest`、`Snapshot`、`Event`、`Options`、`ErrCancelledByUser` 等错误变量；`Submit`/`Get`/`GetAny`/`List`/`Events`/`EventsAny`/`RequestCancel`/`Delete`/`RecoverInterrupted`/`PurgeExpired`/`PurgeBefore` | 通用任务状态/进度/事件/取消/历史；完整语义见 [task-center.md](task-center.md) |
| `platform/worker` | 后台 worker 生命周期与 `Runner` 实现 |
| `platform/backup` | 系统级备份存储、数据库/媒体快照与备份文件查询/删除；**不提供自动恢复**，恢复按 `docs/backup-restore.md` 人工执行（与业务备份概念分离） |
| `platform/media` | 媒体协调器（业务模块写入公共媒体目录时应复用同一语义） |
| `platform/mail` | SMTP 配置与发送；`platform/mail/mailtest` 为测试替身 |
| `platform/csvx` / `platform/csvschema` | CSV 文件处理层与字段定义层 |
| `platform/safepath` | 安全路径/文件打开校验 |
| `platform/tlsutil` | 自签名证书生成与访问地址 |
| `platform/logger` | 日志初始化与滚动 |
| `platform/appstate` / `platform/dberr` / `platform/timeouts` / `platform/ctxutil` | 进程级 UI 状态快照与通用工具 |
| `platform/jobs` | 旧后台任务管理器，仅历史兼容；新业务统一使用 `platform/taskcenter` |
| `platform/web/applayout` | 公共页面 Shell；`Page(title, currentPath, session, body)` |
| `platform/web/httpx` | Render/Error/Toast/表单解析 |
| `platform/web/appnav` | 菜单分组与权限过滤；业务通常通过 `baseapp.Menu` 注册 |
| `platform/web/middleware` | 统一安全中间件链（Base 内部使用，业务路由由 baseapp 自动包装） |
| `platform/web/flash` / `branding` / `appstatic` / `routes` / `taskview` / `labels` | Web 适配、公共资源与标签文案 |

## 3. Web UI

`webui/components`、`webui/layouts`、`webui/static`、`webui/assets` 保持独立，只依赖标准库与 `templ`，可被业务页面直接复用。业务页面必须使用 `applayout.Page` 或 `webui/layouts.Shell`，不得另建一套相同布局。

## 4. 兼容约定

- 公共 API 的导出签名不得出现 `internal/*` 类型。
- `platform/...` 的公开包内部可以复用 Base 实现，但外部项目不应依赖实现细节。
- 配置、审计 detail、权限、菜单同名冲突一律启动期 fail-closed。
- 旧 `platform/jobs` 仅为历史兼容，新业务统一使用 `platform/taskcenter`。
- 数据库迁移边界以 [database-migrations.md](database-migrations.md) 为准：Base 核心表、核心迁移与 `goose_db_version` 归 Base；业务模块只用 `goose_<name>_db_version` 管理自己的表；v0.2.0 没有 Legacy Migration / Database Adoption 公开 API，业务不得修改 Base 核心迁移历史或直接写 `role_permissions` 做权限迁移。
- `platform/backup` 的公开 API 只负责创建/查询/删除备份，不提供自动恢复函数；`docs/backup-restore.md` 是人工恢复流程说明。