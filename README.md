# GoWeb — 生产级 Go Web 基础模板

纯标准库 `net/http` + SQLite（无 CGO）+ SQLC + Goose + templ + htmx 的单机 Web 基础仓库。所有生成代码、静态资源和依赖版本都锁定在仓库中，可离线 / CI 复现构建。

## 快速开始

```bash
make setup-tools     # 按固定版本安装 sqlc v1.31.1 / templ v0.3.1118 到 ./bin
make gen             # 校验 htmx SRI，运行 sqlc generate + templ generate
make build           # CGO_ENABLED=0，产出 bin/server
make test            # 有 C 编译器时 go test -race ./...，否则退回 go test ./...；随后 go vet ./...
make test-race       # 无条件执行 go test -race ./...（需要 gcc）
```

> `-race` 依赖 CGO 与 C 编译器。本机若无 `gcc`，`make test` 会自动降级并在输出中提示；带 gcc 的 CI 镜像会走 `-race` 分支。

### 本地开发（推荐）

程序本身刻意不加载 `.env`（12-Factor 原则：配置只来自进程环境，dev 与容器行为一致）。加载发生在外层启动脚本里：

```bash
cp .env.example .env      # 首次；仓库已 gitignore .env
$EDITOR .env              # 设置 ADMIN_INIT_PASSWORD（>=12 位）
./scripts/dev.sh          # source .env 后启动；一条命令
# 或者：make run          # gen + build + dev.sh
```

之后每次开发只需要 `./scripts/dev.sh`。`scripts/dev.sh` 会把 `.env` 的键值对导出到当前 shell 再运行二进制，等价于手动 `export`，但不会把口令提交进仓库。

也可以完全不用 `.env`，手工显式注入（适合一次性验证）：

```bash
APP_ENV=dev DB_PATH=./data/goweb.db ADMIN_INIT_PASSWORD='a-strong-password-12+' \
  COOKIE_SECURE=false ./bin/server
```

首次启动时，管理员账号 `admin` 仅在 `users` 表为空时创建，并强制 `must_change_password=1`。`.env.example` 里没有默认口令，留空会直接启动失败。

> 当前仓库已附带一份本地 `.env`（test 用 `127.0.0.1:18080` / `/tmp/goweb-smoke.db`），仅供开发，切勿改成生产配置提交。`DB_PATH` 若放在系统临时目录，建议使用独立子目录（如 `/tmp/goweb/smoke.db`）；启动时会跳过公共目录（`.`、文件系统根、`os.TempDir()`、`/tmp`）的权限收紧，只收紧专用数据目录。

## 目录

| 路径 | 职责 |
| --- | --- |
| `cmd/server/main.go` | 极薄入口：加载校验配置、初始化日志、调用 `app.Run` |
| `db/migrations`, `db/queries`, `db/embed.go` | 纯 DDL Goose 迁移、分模块 SQLC 查询、embed.FS |
| `internal/store` | SQLC 生成代码，**禁止手改** |
| `internal/config` | 严格配置校验（任何非法值启动失败） |
| `internal/platform/{ctxutil,logger,database,security,session,audit,dberr}` | 横切基础设施 |
| `internal/web/{httpx,middleware,layouts,components,static}` | 缓冲渲染、中间件链、布局组件、内嵌静态资源 |
| `internal/auth`, `internal/dashboard`, `internal/users`, `internal/auditview` | 垂直业务模块，各自持有 Handler 与 `.templ` |
| `tests` | 跨模块集成测试与 HTTP 安全端到端测试 |

## 配置要点

完整变量见 `.env.example`。

- `APP_ENV=production` 时 `COOKIE_SECURE` 必须为 `true`，否则拒绝启动。
- `ADMIN_INIT_PASSWORD` 至少 12 字符且不超过 72 字节（bcrypt 上限）。
- `RATE_LIMIT_RPS`、`RATE_LIMIT_BURST`、`MAX_BODY_BYTES` 必须大于 0。
- `TRUSTED_ORIGINS` 逐条交给 `http.NewCrossOriginProtection().AddTrustedOrigin` 校验，非法即启动失败。
- `TRUSTED_PROXY_CIDRS` 默认为 `127.0.0.1/32,::1/128`。只有直连 IP 落在可信网段时才解析 `X-Forwarded-For` / `X-Real-Ip`，客户端 IP 从右向左按可信边界解析。
- `X-Request-ID` 默认由服务端密码学随机数生成；仅可信代理提供的、长度不超过 64 且只含 `[A-Za-z0-9_-]` 的值才允许透传。随机数生成失败会记录错误并使用安全回退 ID。

**连接超时 vs 路由级执行超时**：`CONN_TIMEOUT_SECONDS` 作用于 `http.Server` 的 `ReadHeaderTimeout` / `ReadTimeout` 和数据库 Ping；`IdleTimeout` 固定为 60s（Keep-Alive 空闲时间，与请求执行耗时无关）；`REQUEST_TIMEOUT_SECONDS` 是每条请求 context 的执行上限（中间件 `RequestTimeout`），`WriteTimeout = RequestTimeout + ConnTimeout`。

## 安全设计

- **Cookie / CSRF**：生产 Session Cookie 使用 `__Host-` 前缀（`Path=/`、`HttpOnly`、`SameSite=Lax`、`Secure`、无 `Domain`）。外层为标准库跨源保护，内层为与 Session 绑定的 CSRF Token（`X-CSRF-Token` 头或 `_csrf` 表单字段）。主布局通过 `hx-headers` 全局注入该请求头。登录页另发匿名双提交 Token。
- **错误边界**：`session.Manager.GetSession` 返回 `(SessionInfo, error)`，严格区分 `ErrSessionNotFound` 与数据库故障；仅前者或用户 `disabled` 才清 Cookie，数据库故障返回 503 且保留 Cookie。
- **事务**：创建用户（users + user_roles + audit_logs）、启停用户（users + sessions + audit_logs）、重置密码、改密换 Session 均在单个 `sql.Tx` 中提交或整体回滚。
- **审计**：detail 字段有白名单 + 敏感键脱敏 + 长度上限，绝不记录密码 / Session token / CSRF token。列表排序 `created_at DESC, id DESC` 并有匹配复合索引。
- **限流**：全局与登录防爆破均使用有界 LRU + 空闲淘汰的令牌桶，防止随机源 IP 耗尽内存。登录限流键为 `ClientIP|username`。`/healthz`、`/readyz`、`/static/` 独立挂载，不进入业务限流。
- **渲染**：`httpx.Render` 先渲染到 `bytes.Buffer`，成功后才写 Content-Type、状态码和字节流。`statusRecorder` 实现 `Unwrap`，`Recover` 仅在响应未提交时写 500。
- **SQLite 适用边界**：SQLite 仅适用于**单机单实例、本地磁盘**。严禁在 NFS / SMB 等网络文件系统上共享数据库或 WAL 文件，也严禁多实例共享同一库。连接池限制为单连接以降低写锁竞争；`StrictPragmas(true)` 已启用，DSN 显式设置 `journal_mode=WAL` + `busy_timeout=5000` + `foreign_keys=1`。数据目录与数据库文件在启动时被收紧为 0700 / 0600（对已存在的目录同样生效）。

## 验收命令

```bash
make setup-tools && make gen && make build && make test
```
