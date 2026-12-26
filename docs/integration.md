# Base 外部项目接入指南

本文面向需要接入 `go-web-base` 的独立业务项目，说明如何通过正式 Go Module 依赖使用 Base 公共能力。

## 0. 当前发布状态

- 当前正式版本：`v0.2.0`（Tag 指向发布提交），已推送到 GitHub。
- 历史版本：`v0.1.1`（Tag 指向提交 `7e80d5d`）、`v0.1.0`（Tag 指向提交 `f3f6cbe`）保留不变。
- `v0.2.0` 包含 `v0.1.1` 之后的公共 UI 架构治理、真实业务页面 UI 标准化、即时搜索无匹配状态与无障碍提示、导入进度浏览器回归等 UI 基线改进，正式接入请引用 `v0.2.0`。
- 模块路径：`github.com/hezhengyue/go-web-base`，仓库当前为 Public；可直接通过 Go Proxy/Git 拉取，不需要 `GOPRIVATE` 或私有仓库凭据。
- **`v0.2.0` 已通过正式 Go Module 消费验证**：无本地 `replace` 的独立临时模块拉取 `github.com/hezhengyue/go-web-base@v0.2.0` 后 `go vet` / `go test` / `go build` 通过；GitHub Actions `external-consumer` 工作流已成功运行（`workflow_dispatch`，基于 `v0.2.0` 发布提交 `9ef5a2d`，结论 `success`）。验证命令与说明见第 7 节。
- 业务项目直接在 `go.mod` 中引用 `v0.2.0`（后续版本按实际发布 Tag 替换），不要依赖 Base 仓库本地路径。

## 1. 依赖方式

正式模块路径：

```text
github.com/hezhengyue/go-web-base
```

业务项目 `go.mod`：

```go
module example.com/yourapp

go 1.26.0

require github.com/hezhengyue/go-web-base v0.2.0
```

`vX.Y.Z` 必须是 Base 实际发布的 Git Tag；当前正式版本为 `v0.2.0`。后续升级以实际发布的新 Tag 替换版本号。

仓库当前为 Public，无需配置私有仓库凭据即可拉取：

```bash
go get github.com/hezhengyue/go-web-base@vX.Y.Z
```

如果网络环境无法访问默认代理，可配置 `GOPROXY` 或 `GOPRIVATE=github.com/hezhengyue/*` 走直连；如果以后仓库改回私有，再配置 SSH/HTTPS 只读凭据或 CI 的只读 deploy key。若 `proxy.golang.org` 在当前网络 TLS 超时，可临时使用 `GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn` 后执行同一验证命令（这是网络代理选择，不改变正式版本拉取和校验流程，也不要使用 `replace`）。

> `replace github.com/hezhengyue/go-web-base => ../go-web-base` 只允许本地联调，不能提交到正式分支或发布配置。业务程序运行时不得依赖 Base 仓库目录。

## 2. 最小初始化

```go
cfg, err := config.Load()
if err != nil {
    return err
}

app, err := baseapp.Open(cfg, baseapp.Options{
    AppID:       "demo-app",
    DisplayName: "Demo App",
    Modules:     Modules(), // 本项目模块定义
})
if err != nil {
    return err
}
defer app.Close()

if app.Bootstrapped() {
    fmt.Println("initial administrator password:", app.InitialAdminPassword())
}
return app.Run(ctx)
```

`baseapp.Open` 会自动完成：

- 打开 `<AppDir>/data/db/goweb.db`；
- 执行 Base 核心迁移，再执行各业务模块迁移；
- 初始化任务中心并回收上次进程遗留的中断任务；
- 装配登录、退出、Session、用户管理、角色/RBAC、审计日志、系统设置、系统备份、任务中心和公共 UI；
- 挂载业务路由并统一套用鉴权/权限/CSRF/安全中间件；
- 合并业务菜单并按当前账号权限过滤；
- 初始化已注册业务设置项与审计 detail 允许字段；
- 首次运行生成一次性管理员密码（`DisableBootstrap: true` 时禁止首次初始化，用于服务模式）。

Base 独立运行的 `cmd/server` 仍保持原有行为；业务项目只调用 `baseapp.Open`，不复制 Base 页面或功能实现。

## 3. 注册业务模块

```go
//go:embed migrations/*.sql
var migrationFS embed.FS

func Modules() []baseapp.Module {
    return []baseapp.Module{{
        Name:        "demoapp",
        Permissions: []rbac.Module{
            rbac.ReadWriteModule("devices", "设备管理"),
        },
        Menus: []baseapp.Menu{{
            Label: "设备管理", Href: "/admin/devices", Permission: "devices:read", Group: "admin",
        }},
        Routes: []baseapp.Route{
            {Pattern: "GET /admin/devices", Guard: baseapp.GuardPermission, Permission: "devices:read", Handler: http.HandlerFunc(devicesPage)},
            {Pattern: "POST /admin/devices/sync", Guard: baseapp.GuardPermission, Permission: "devices:write", Handler: http.HandlerFunc(devicesSync)},
        },
        Migrations: []database.Migration{{Name: "demoapp", FS: migrationFS, Dir: "migrations"}},
        Settings: []settings.Definition{{
            Key: "demoapp.device_timeout", Label: "设备超时（秒）", Kind: settings.KindInt,
            Min: 1, Max: 300, Default: "30", Group: "业务设置",
        }},
        AuditDetailKeys: []string{"device_id", "job_name"},
    }}
}
```

规则：

- `Permissions` 使用 `rbac.ReadWriteModule` 或 `rbac.ReadOnlyModule`，权限代码必须为 `<key>:read` / `<key>:write`，与内置权限重名或重复会在启动时报错。
- `Menus` 分组只允许 `main`（默认）或 `admin`；重复 `Href` 启动报错。
- `Routes` 使用 Go 1.22 `ServeMux` 语法；`Guard` 可用 `public`、`auth`、`permission`、`admin`，省略等价于 `auth`。权限路由的 `Permission` 必须已在 Base 或业务模块注册，否则 fail-closed 启动失败。
- `Migrations` 的 `Name` 仅允许小写字母、数字、下划线且以字母开头；每个模块使用独立的 `goose_<name>_db_version` 版本表。Base 核心表、核心迁移和 `goose_db_version` 归 Base 所有，业务迁移只能创建/修改自己的业务表；迁移边界见 [database-migrations.md](database-migrations.md)。
- 业务权限通过 `Permissions` 注册并由 Base 管理分配，不要通过业务迁移直接写 Base 的 `role_permissions` 等核心表。
- 任务中心权限语义：`tasks:read` 可查看任务（普通用户只看到自己的任务，超级管理员可只读查看全部任务）；`tasks:write` 只允许取消**本人**的任务（超级管理员也不能取消他人任务）；该权限不赋予任务调度能力。完整边界见 [task-center.md](task-center.md)。
- `Settings` 键建议带模块前缀；Base 设置页会自动显示并管理这些配置项。
- `AuditDetailKeys` 只能扩展非敏感字段；`password`、`token`、`secret` 等敏感字段会被拒绝或被脱敏。

## 4. 业务 Handler 中访问 Base 能力

`baseapp` 会把当前 Runtime 注入请求上下文：

```go
func devicesSync(w http.ResponseWriter, r *http.Request) {
    app := baseapp.FromContext(r.Context())
    s := ctxutil.Session(r.Context())

    task, _, err := app.Tasks().Submit(r.Context(), taskcenter.StartRequest{
        Module: "demoapp", Type: "device_sync", Title: "同步设备",
        OwnerID: s.UserID, OwnerName: s.Username, ClientIP: ctxutil.ClientIP(r.Context()), Total: 1,
    }, func(ctx context.Context, h *taskcenter.Handle) error {
        if err := h.Stage("sync", "开始同步"); err != nil {
            return err
        }
        // 复用 Base 的数据库连接执行本模块业务 SQL/迁移表。
        // _, err := app.DB().ExecContext(ctx, ...)
        return h.Progress(1)
    })
    if err != nil {
        http.Error(w, "提交任务失败", http.StatusInternalServerError)
        return
    }
    _ = app.Audit().Record(r.Context(), audit.Event{
        EventType: audit.EventDataChange, Module: "demoapp", Action: "sync",
        Outcome: audit.OutcomeSuccess, ActorID: s.UserID, ActorName: s.Username,
        TargetType: "task", TargetID: task.ID,
        Detail: map[string]any{"device_id": "sw-1", "job_name": task.Title},
    })
    http.Redirect(w, r, "/admin/tasks", http.StatusSeeOther)
}
```

`Runtime` 方法：`DB()`、`Tasks()`、`Audit()`、`Settings()`、`Handler()`、`Run(ctx)`、`WaitReady(ctx)`、`Close()`、`Config()`、`Options()`、`Bootstrapped()`、`InitialAdminPassword()`。

业务页面使用 Base 公共 Shell：

```go
body := templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
    _, err := io.WriteString(w, `<section><h1>设备管理</h1></section>`)
    return err
})
page := applayout.Page("设备管理", "/admin/devices", ctxutil.Session(r.Context()), body)
_ = page.Render(r.Context(), w)
```

公共页面（登录、用户、角色、审计、设置、备份、任务中心）由 Base 自动挂载，业务项目不要复制模板或重写相同页面。

## 5. 数据库边界

权威说明见 [database-migrations.md](database-migrations.md)。接入时必须遵守：

- 每个项目运行独立进程、使用自己应用目录下的 SQLite 数据库文件，不与其他产品共用数据库。
- Base 核心表（`users`、`roles`、`role_permissions`、`user_roles`、`sessions`、`audit_logs`、`app_settings`、`task_center_tasks`、`task_center_events`）和 Base 迁移历史表 `goose_db_version` 由 Base 独占维护；业务模块不得 `ALTER/DROP` 这些表，也不得修改或删除 `goose_db_version` 记录。
- 业务表只由业务迁移创建和修改，使用模块前缀，例如 `demoapp_devices`、`demoapp_jobs`、`demoapp_records`；业务迁移的独立版本表为 `goose_<module>_db_version`（例如 `goose_demoapp_db_version`）。
- Base 核心迁移位于 Base 的 `db/migrations/`（当前为 `00001`–`00008`），归属由模块、表所有权和 `baseapp.Open`/`database.MigrateAll` 执行入口决定，不是按编号范围划分。
- 业务迁移不得 `ALTER/DROP` Base 核心表；业务表不要用外键直接引用 `users` 等核心表，避免 Base 删除用户时被阻塞，可保存操作者 ID/名称快照。
- 业务模块必须复用 `Runtime.DB()` 的同一个连接池，不要自己打开第二个 SQLite 连接池。
- `v0.2.0` 不提供旧数据库接管（Legacy Migration / Database Adoption）公开 API；下游不得自行修改 Base 核心迁移历史，`database.LegacyDatabaseFiles` 只用于检测旧布局并拒绝启动。

## 6. 系统服务与不同产品身份

业务项目可用 `baseapp.ServiceMetadata(opts)` 从 `AppID/DisplayName` 派生独立服务名和 Linux 服务账号：

```go
meta, err := baseapp.ServiceMetadata(opts)
// demo-app -> 服务名 demo-app, Linux 账号 demo_app
osCfg := service.OSConfigFor(cfg, meta)
```

服务模式启动时设置 `DisableBootstrap: true`，并通过 `service.NewProgramWith` 注入 `baseapp.Open`：

```go
prog := service.NewProgramWith(cfg, log, func(c config.Config, l *slog.Logger, allowBootstrap bool) (service.Runner, error) {
    opts.DisableBootstrap = !allowBootstrap
    opts.Logger = l
    return baseapp.Open(c, opts)
})
```

安装服务时使用 `service.PreflightInstallPathFor`、`service.PrepareFor`、`service.AfterInstallFor`、`service.RollbackInstallFor`：`PreflightInstallPathFor(appDir, meta.LinuxUser)` 在 Linux 检查服务账号，Windows 忽略第二个参数；`AfterInstallFor` 与 `DisableAutoStartFor` 接收 `meta.Name`；`RollbackInstallFor(service, meta.Name)` 同时接收 kardianos service 实例和服务名。

## 7. 外部消费示例

`examples/externalapp` 是一个独立 Go Module 的最小外部消费者：

- 独立 `go.mod`，不导入 Base `internal`；
- 注册权限、菜单、路由、业务迁移、设置项、审计 detail 字段；
- 通过 `baseapp.Open` 自动获得 Base 核心页面；
- 提交业务任务并在 `/admin/tasks` 展示；
- 写入业务审计并进入 `/admin/audit`；
- `smoke_test.go` 实际验证未登录跳转、安全响应头、登录与改密、Base 核心页面、业务列表/表单页面、业务设置保存、CSRF 拒绝、独立业务迁移版本表 `goose_externalapp_db_version`、任务提交与成功落盘、审计 detail 和系统备份流程。

示例中的业务表名 `external_devices` 用于演示“带模块归属前缀”的命名；正式项目建议直接用模块名作为前缀，例如模块 `demoapp` 使用 `demoapp_devices`。

本地运行：

```bash
make test-external
# 或
cd examples/externalapp && go test ./... -count=1
```

示例中的 `replace => ../..` 仅用于仓库内离线验证；真实业务项目必须改用正式版本号依赖（当前为 `v0.2.0`），不依赖 Base 本地目录。

正式版本消费验收（复制示例到临时独立模块，移除 `replace`，通过 Go Proxy 拉取实际 Tag 并运行测试/编译；`v0.2.0` 已验证通过，`v0.1.1` 历史验证通过）：

```bash
make verify-external-release VERSION=v0.2.0
# 或
bash scripts/verify-external-version.sh v0.2.0
```

`external-consumer` GitHub Actions 工作流（`.github/workflows/external-consumer.yml`）支持 `workflow_dispatch` 输入 `version`，并在 GitHub Release 发布时自动使用发布 Tag 执行同一脚本；脚本会检查无 `replace`、无 Base `internal` 导入，再运行 `go vet`、`go test`、`go build`。工作流存在不等于已通过，必须以实际运行记录为准；当前 `v0.2.0` 的手动触发运行已成功（基于提交 `9ef5a2d`）。