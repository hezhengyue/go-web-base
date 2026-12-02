# GoWeb — 生产级 Go Web 基础模板

纯标准库 `net/http` + SQLite（无 CGO）+ SQLC + Goose + templ + htmx 的单机 Web 基础仓库。依赖版本由 `go.mod` / `go.sum` 与 `Makefile` 固定，生成代码（sqlc、templ）和静态资源随仓库提交，构建结果可复现。

## 快速开始

```bash
make setup-tools     # 按固定版本安装 sqlc v1.31.1 / templ v0.3.1118 到 ./bin
make gen             # 校验 htmx SRI，运行 sqlc generate + templ generate
make build           # CGO_ENABLED=0，产出 bin/server
make test            # 有 C 编译器时 go test -race ./...，否则退回 go test ./...；随后 go vet ./...
make test-race       # 无条件执行 go test -race ./...（需要 gcc）
```

> `-race` 依赖 CGO 与 C 编译器。本机若无 `gcc`，`make test` 会自动降级并在输出中提示；带 gcc 的 CI 镜像会走 `-race` 分支。

### 关于“离线构建”

可复现，但不承诺全新环境完全离线：

- 本机已有 Go 模块缓存、且 `./bin` 里已有固定版本的 `sqlc` / `templ` 时，`make gen && make build && make test` 不需要网络。
- 全新环境首次构建仍要联网：`go mod download` 拉依赖，`make setup-tools` 通过 `go install` 安装 sqlc v1.31.1 / templ v0.3.1118。
- 仓库不提供 `vendor/`，也不把 sqlc、templ 二进制提交进版本库——它们体积大、平台相关，固定版本比塞进仓库更可靠。

### 本地开发（推荐）

```bash
cp .env.example .env      # 首次；仓库已 gitignore .env
$EDITOR .env              # 设置 ADMIN_INIT_PASSWORD（>=12 位）
```

之后直接运行二进制即可，不需要任何 shell 包装脚本、也不需要重编译：

```bash
./bin/server            # Windows: bin\server.exe（双击也可以）
```

启动时会在 `.env` 中补齐**未设置**的环境变量，规则如下：

- **查找顺序**：可执行文件所在目录 → 它的上一级 → 当前工作目录 → 它的上一级。仓库根目录的 `.env` 配 `bin/server` 正好命中第一条路径的上一级，所以从任何目录启动、甚至双击 exe 都能读到。
- **进程环境变量永远优先**。已经 `export` / `set` 的变量不会被 `.env` 覆盖，容器与 CI 的行为与以往完全一致；一次性覆盖直接写 `ADDR=127.0.0.1:9000 ./bin/server` 即可。
- **`APP_ENV=production` 时完全不读 `.env`**（比较前会 `TrimSpace`，`"production "` 也不会漏判）：生产仍走纯环境变量，一个误留的开发配置文件不会污染生产。
- **相对 `DB_PATH` 以 `.env` 所在目录为基准**。因此 `DB_PATH=./data/goweb.db` 无论从哪里启动都指向仓库的 `data/`，不会跑到 `bin/data/`。
- 找不到 `.env` 就静默跳过，回落到纯环境变量。
- `.env` 只在运行时读取，**绝不编进二进制**：改配置存盘重启即可，不必重新构建。

启动日志会打印实际加载的文件，便于确认配置来源：

```
level=INFO msg="loaded local configuration file" path=/repo/.env
```

首次启动时，管理员账号 `admin` 仅在 `users` 表为空时创建，并强制 `must_change_password=1`。`.env.example` 里没有默认口令，留空会直接启动失败。

> 管理员在「用户管理」里新建的账号同样拿到**临时密码**：`must_change_password=1`，首次登录会被引导到个人中心改密。与初始化管理员、管理员重置密码保持同一套规则。

首次登录（`must_change_password=1`）时，除中间件只放行个人中心外，页面顶部会用醒目的黄色提示条写明"请先设置新密码 / 你用的是临时密码 / 改完才能用其他功能"，避免用户直接落在个人中心却不知道要做什么。

「重置密码」页有一个**勾选框**「下次登录要求修改密码」：勾选则把新密码当临时密码（登录后必须先改密），不勾选则直接作为长期密码。两个分支都会踢掉该账号全部会话并写审计（`detail.must_change_password` 记录勾选结果）。

所有写操作（建号、改资料、启停、分配角色、重置密码、改自己的密码、角色增删改、系统设置保存）成功后都会在跳转回的页面顶部显示一次绿色提示条（如「用户创建成功。新账号首次登录需要先修改密码。」），提示放在 60 秒有效的一次性 Cookie 里，读完即清，刷新不会重复出现。

## 数据结构与升级

`db/migrations/` 以 `00001_init.sql` 为基线，后续只做增量迁移（当前为 `00002_login_guard.sql`，给 `users` 增加失败计数与锁定截止时间）。内置角色（超级管理员 / 业务管理员）和权限由 `Seed()` 写入，不在迁移里。

- 升级方式：保留 `data/` 下的数据库，启动时 Goose 自动应用未执行的增量迁移；`00002` 是纯加列，不破坏已有账号。
- 结构上仍保留两道硬约束：`user_roles.user_id` 是主键（一用户一角色），`roles.name` 是 `COLLATE NOCASE` 的唯一索引（名称唯一且忽略大小写）。

## 发布打包

**不要用“整个文件夹压缩”发版**。运行目录里的 `.env`、`data/*.db*`、`*.log` 都带着真实口令、密码哈希、会话和本机路径。

用仓库自带的脚本打包，它只收 `git` 跟踪的文件，天然排除 `.env`、`data/`、日志和 `bin/`：

```powershell
.\package.ps1              # 产出 dist/go-web-base-<日期>.zip
.\package.ps1 -Out D:\tmp\gw.zip
```

打包内容约定：

| 保留 | 排除 |
| --- | --- |
| 源码、`db/migrations`、`db/queries`、生成代码、静态资源、测试、`README`、`Makefile`、`.env.example`、`package.ps1` | `.env`、`data/`、`*.db`、`*.db-wal`、`*.db-shm`、`*.log`、`bin/`、`dist/` |

`.gitattributes` 里同时给这些路径加了 `export-ignore`，所以 `git archive` 也会得到干净包。**`.gitignore` 只影响提交，不影响压缩包**——发布前务必确认 zip 里没有运行数据。


> `.env` 只是本地便利文件：已在 `.gitignore` 里，**不要提交、也不要放进分发包/ZIP**。它通常含 `ADMIN_INIT_PASSWORD` 等敏感值。`DB_PATH` 若放在系统临时目录，建议使用独立子目录（如 `/tmp/goweb/smoke.db`）；启动时会跳过公共目录（`.`、文件系统根、`os.TempDir()`、`/tmp`）的权限收紧，只收紧专用数据目录。

`APP_ENV` **必须显式设置**（`dev` / `staging` / `production`），不再默认 `dev`：忘记配置时直接启动失败，避免生产环境静默关掉 Cookie Secure、启用 `.env` 与开发日志。其余数值参数（`SESSION_TTL_HOURS`、`*_TIMEOUT_SECONDS`、`RATE_LIMIT_*`、`MAX_BODY_BYTES`）都带上下限，`ADDR` 用 `net.SplitHostPort` 校验主机与 1–65535 端口，非法值同样启动失败。

## 忘记管理员密码

模板没有邮件 / 短信通道，因此**刻意不提供自助找回**：任何"点一下就能重置"的入口都等于省略身份验证。恢复走带外运维操作，由本机操作者执行：

```bash
./bin/server -reset-admin                  # 重置 admin
./bin/server -reset-admin -reset-user bob  # 重置指定账号
```

它会做三件事：把密码写回 `.env` 里的 `ADMIN_INIT_PASSWORD`、删除该账号全部会话（旧 Cookie 立即失效）、写一条 `security` 审计。随后下次登录会强制改密。重置前请先停掉正在运行的服务，并确保窗口/终端里能看到输出（`-reset-admin` 不打印密码本身，避免口令进入回滚缓冲区）。

想设成某个特定口令，就先改 `.env` 的 `ADMIN_INIT_PASSWORD`，再执行上面的命令。重置密码会同时清零失败计数与锁定时间，所以账号被锁时也能用它解锁。

## 登录安全

### IP 白名单

`系统设置 → 登录 IP 白名单` 是全局一份，支持 IPv4 / IPv6、单 IP 和 CIDR，每行一个或逗号分隔；留空表示不限制。登录时先校验来源 IP，不在名单内直接拒绝，**不计入密码错误次数**，避免有人从非法地址故意锁死账号。校验使用中间件解析出的 `ClientIP`，只有直连对端是可信代理时才采信 `X-Forwarded-For`。

保存白名单时必须包含**当前操作者自己的 IP**，否则整次保存被拒绝——防止一次误配把管理员自己锁在门外。

### 失败锁定

`登录失败锁定次数` 默认 5，`锁定时长（分钟）` 默认 15，都在系统设置里改，保存后立即生效；次数填 0 关闭锁定，时长填 0 表示永久锁定。

- 只统计**存在且启用**的账号的密码错误；未知用户名、已停用账号和白名单拦截都不计数。
- 达到阈值后用户列表显示「已锁定」，行内出现「解锁」按钮（`users:write`），解锁写一条 `security/unlock` 审计。
- 锁定到期自动清零，重新获得完整的尝试次数；登录成功也会清零。
- 管理员重置密码、命令行 `-reset-admin` 都会清空锁定，所以“重置密码”本身也是解锁手段。

### 密码强度

规则集中在 `security.ValidatePasswordStrength`，建号、管理员重置、个人改密和 `.env` 初始化管理员共用同一套：

- 至少 12 位，且不超过 bcrypt 的 72 字节上限；
- 大写字母、小写字母、数字、符号四类中至少包含三类；
- 不允许空格；
- 不能与用户名相同。

页面只负责显示提示，真正的拒绝发生在服务层，绕过前端直接提交也无效。

## 目录

| 路径 | 职责 |
| --- | --- |
| `cmd/server/main.go` | 极薄入口：加载校验配置、初始化日志、调用 `app.Run` |
| `db/migrations`, `db/queries`, `db/embed.go` | 纯 DDL Goose 迁移、分模块 SQLC 查询、embed.FS |
| `internal/store` | SQLC 生成代码（`bin/sqlc.exe generate`），**禁止手改**；不再有手写查询文件，新增查询只改 `db/queries/*.sql` |
| `internal/config` | 严格配置校验（任何非法值启动失败） |
| `internal/platform/{ctxutil,logger,database,security,session,audit,dberr,rbac,settings}` | 横切基础设施：权限目录、可编辑配置 |
| `internal/web/{httpx,middleware,layouts,components,static}` | 缓冲渲染、中间件链、布局组件、内嵌静态资源 |
| `internal/auth`, `internal/users`, `internal/auditview`, `internal/settingsview` | 垂直模块：登录、用户/个人中心/角色、审计、系统设置，各自持有 Handler 与 `.templ` |
| `tests` | 跨模块集成测试与 HTTP 安全端到端测试 |

## 路由与分层

| 路径 | 权限 | 说明 |
| --- | --- | --- |
| `/login`、`POST /login` | 公开 | 登录 |
| `/account`、`POST /account/password` | 仅需登录 | 个人中心：基本信息、当前角色（显示角色名称）、最近 5 次登录（时间/IP/结果/客户端）、修改密码；登录后默认落地这里 |
| `/admin/users` | `users:read` | 用户列表（行内操作在 `users:write` 下才渲染） |
| `GET /admin/users/new`、`POST /admin/users` | `users:write` | 建号；可同时指定一个角色，该角色必须能被操作者分配 |
| `GET/POST /admin/users/{id}/edit` | `users:write` | 修改资料（显示名）；不能动超级管理员账号，也不能动权限高于自己的账号 |
| `POST /admin/users/{id}/status` | `users:write` | 启用/停用；不能停用超级管理员，最后一个启用的管理员受保护 |
| `POST /admin/users/{id}/password` | `users:write` | 重置密码；不能重置超级管理员密码；同时清零失败计数与锁定 |
| `POST /admin/users/{id}/unlock` | `users:write` | 解除登录锁定，不改密码；写 `security/unlock` 审计 |
| `GET/POST /admin/users/{id}/roles` | `users:write` | 下拉选择唯一角色；不能分配 admin、不能分配超出自己权限的角色、不能改自己的角色 |
| `/admin/roles`、`/admin/roles/new`、`POST /admin/roles`、`/admin/roles/{id}` | 仅超级管理员 | 角色与权限配置：模块三态（无/只读/管理）、改说明与权限、删除；名称创建后不可改、不可重名；不注册 roles:* 权限点 |
| `/admin/audit` | `audit:read` | 审计日志（只读） |
| `/admin/settings`、`POST /admin/settings`、`POST /admin/settings/reset` | `settings:read` / `settings:write` | 系统设置：一页表单直接改站点名称、登录 IP 白名单、失败锁定次数与时长；支持恢复默认；保存立即生效 |

约定：业务路由占根路径（`/orders`、`/projects`…），系统内置模块统一收口到 `/admin/*`。导航由 `internal/web/layouts/nav.go` 的 `NavItem` 表驱动 —— `Group` 决定归入「业务」还是「系统管理」分组，`Permission` 为空表示所有已登录用户可见，`AdminOnly` 表示只对超级管理员渲染；渲染时按 session 权限过滤并按当前路径加 `active` 高亮。

### RBAC：模块三态 + 单角色 + 角色配置只归超管

三层概念必须分清：

| 操作 | 是什么 | 归谁 |
| --- | --- | --- |
| 给用户分配角色 | 用户管理的一项操作 | `users:write` |
| 给角色配置模块权限 | 系统安全配置 | 只有超级管理员（路由层 `RequireAdmin`） |
| 用户实际有什么权限 | 由角色决定，不单独维护 | 自动生效，每次请求实时解析 |

模型只有三个概念：**用户 → 一个角色 → 模块权限（无 / 只读 / 管理）**。

- **每个模块三个状态**：无权限、只读、管理；「管理」包含「只读」，服务端写入时自动补 read。界面就是一行三选一，不存在几十个复选框。
- **不按按钮拆权限**：用户管理下的建号、改资料、启停、重置密码、分配角色统一归 `users:write`；新增模块只需注册一对 read/write，角色页自动多一行三态控件。
- **一个用户一个角色**：`user_roles` 上有 `user_id` 唯一索引，`AssignUserRole` 是 upsert，接口是下拉框单选。
- **角色配置不可授予**：目录里没有 `roles:read` / `roles:write`。能改角色权限的人就能给自己造一个全权限角色，所以这扇门只对超级管理员开。
- **分配范围规则**：普通管理员只能分配"现有且每个模块级别都不高于自己"的角色（`rbac.Covers`）；`admin` 角色只有超级管理员能分配；普通用户不能改自己的角色。
- **固定硬规则**（写在服务层，不只是隐藏按钮）：
  1. 角色名称创建后不可修改、不能与现有角色重名（`roles.name` 唯一索引 + 服务层预检）；
  2. `admin` 角色不可改名、不可改权限、不可删除；
  3. 非超级管理员不能操作超级管理员账号（改资料/启停/重置密码/改角色一律 403）；
  4. 不能停用或降级最后一个启用的超级管理员；
  5. 仍被账号使用的角色不能删除（要换名先解除分配再删）；
  6. 提交未知级别、或给只读模块提交「管理」直接 400。
- 权限是**每次请求实时解析**的：`session.GetSession` 每次都从库里取角色权限，改完刷新页面即生效，无需重新登录。
- 角色变更的审计记录 `previous_role` / `new_role`（存角色**名称**），权限变更记录 `previous_permissions` / `permissions`。
- 暂不引入 Casbin：当前只有「用户 → 角色 → 模块权限」，几十行代码就能覆盖；等真出现数据范围、多租户或权限继承再考虑。

出厂两个角色，其余由管理员自建。角色在界面上只有一个「角色名称」：创建后**不可修改**、**不能重名**，要换名只能删除后重建；内部代码（`role_xxxxxxxxxx`）由系统自动生成，只用于数据库与内置角色判断，页面上不出现。

| 角色名称 | 内部代码 | 默认权限 | 说明 |
| --- | --- | --- | --- |
| 超级管理员 | `admin` | 代码注册的全部权限点（自动） | 固定角色：不能改名、改权限、删除；唯一能进角色配置的人 |
| 业务管理员 | `operator` | 用户管理=管理，审计日志=只读 | 起步模板，管理员可随时调整说明与权限 |

需要只读账号时，在「角色与权限」里新建一个角色，各模块只选「只读」即可，不用改代码。角色名称有唯一索引兜底，同名（忽略大小写与首尾空白）在建角色时就会被拒绝。

目录一共 5 个权限点：`users:read`、`users:write`、`audit:read`、`settings:read`、`settings:write`。个人中心登录即可访问，不设额外权限点。

> 审计日志只注册了 `audit:read`，角色页的「管理」格对它是禁用的：模板里没有修改或删除审计的操作，注册一个永远不被检查的 `audit:write` 只会让人误以为可以改日志。

### 系统设置：键由代码登记，值存数据库

`/admin/settings` 放**改完立即生效的配置**，并且同样遵守「代码定键、数据库存值」：

| 配置键 | 作用 |
| --- | --- |
| `site_name` | 导航左上角与浏览器标题的站点名称（进程内缓存，保存后立刻换） |
| `login_ip_whitelist` | 登录 IP 白名单，单 IP / CIDR，一行一个；留空不限制 |
| `login_lock_threshold` | 连续密码错误多少次锁定账号，默认 5，0 关闭 |
| `login_lock_minutes` | 锁定时长（分钟），默认 15，0 表示永久锁定 |

- 页面是一张表单：所有字段直接编辑，点「保存设置」提交；校验失败会保留刚填的内容并提示原因，不再走弹框。
- 「恢复默认配置」会删除 `app_settings` 中所有已登记键，让值回到代码里的默认值（而不是写回一份旧默认值），并写一条 `settings/reset` 审计。
- 提交未登记的键、超长文本、越界数值、非法 IP/CIDR 都会被拒绝，事务回滚，库里保持原值；站点名称**留空表示恢复默认的 `GoWeb`**，白名单留空表示不限制。
- 保存白名单时会检查是否包含当前操作者 IP，不包含直接拒绝，避免自锁。
- 保存只有真正发生变化的键才落库并写一条 `settings/update` 审计（`changed` 列出改动的键）；无变化的保存不产生审计噪声。
- 端口、Cookie、限流、数据库路径这类**改了要重启甚至会让服务起不来**的参数刻意不放进网页，仍然只在 `.env` 里。
- 新增一项配置：在 `internal/platform/settings/settings.go` 的 `definitions` 里加一行即可，页面与校验自动跟上。

### 新增一个业务模块

1. 新建 `internal/<domain>`，Handler 里用 `layouts.Layout(标题, r.URL.Path, s, 视图)` 渲染，页面自然继承导航与当前页高亮。
2. 在 `internal/app/app.go` 的 `business` mux 上挂路由：需要权限就套 `need("xxx:read", ...)`，否则用 `authOnly`。
3. 在 `nav.go` 的 `navItems` 加一行。**菜单的 `Permission` 必须和路由一致**，否则会出现“能看到菜单、点进去 403”：
   `{Label: "项目管理", Href: "/projects", Permission: "projects:read", Group: GroupMain}`；只有所有登录用户都能看的页面才留空字符串。
4. 需要权限点就在 `internal/platform/rbac/rbac.go` 的 `modules` 里登记一对（例如 `projects:read` / `projects:write`）；登记后「角色与权限」页会自动多出一行「项目模块 × 无/只读/管理」，已有角色不会自动获得，需要超级管理员配置。

登录成功后默认落在 `/account` 个人中心；业务首页要从这里接手，就把登录跳转目标改到主业务路由。

## 配置要点

配置来源是进程环境变量；`dev` / `staging` 下程序启动时会用 `.env` 补全未设置的变量（查找规则见上）。完整变量见 `.env.example`。

- `APP_ENV=production` 时 `COOKIE_SECURE` 必须为 `true`，否则拒绝启动。
- `ADMIN_INIT_PASSWORD` 至少 12 字符、不超过 72 字节，且满足密码复杂度（大小写/数字/符号至少三类、无空格、不等于用户名）。
- `RATE_LIMIT_RPS`、`RATE_LIMIT_BURST`、`MAX_BODY_BYTES` 必须大于 0。
- `TRUSTED_ORIGINS` 逐条交给 `http.NewCrossOriginProtection().AddTrustedOrigin` 校验，非法即启动失败。
- `TRUSTED_PROXY_CIDRS` 默认为 `127.0.0.1/32,::1/128`。只有直连 IP 落在可信网段时才解析 `X-Forwarded-For` / `X-Real-Ip`，客户端 IP 从右向左按可信边界解析。
- `X-Request-ID` 默认由服务端密码学随机数生成；仅可信代理提供的、长度不超过 64 且只含 `[A-Za-z0-9_-]` 的值才允许透传。随机数生成失败会记录错误并使用安全回退 ID。

**连接超时 vs 路由级执行超时**：`CONN_TIMEOUT_SECONDS` 作用于 `http.Server` 的 `ReadHeaderTimeout` / `ReadTimeout` 和数据库 Ping；`IdleTimeout` 固定为 60s（Keep-Alive 空闲时间，与请求执行耗时无关）；`REQUEST_TIMEOUT_SECONDS` 是每条请求 context 的执行上限（中间件 `RequestTimeout`），`WriteTimeout = RequestTimeout + ConnTimeout`。

## 安全设计

- **Cookie / CSRF**：生产 Session Cookie 使用 `__Host-` 前缀（`Path=/`、`HttpOnly`、`SameSite=Lax`、`Secure`、无 `Domain`）。外层为标准库跨源保护，内层为与 Session 绑定的 CSRF Token（`X-CSRF-Token` 头或 `_csrf` 表单字段）。主布局通过 `hx-headers` 全局注入该请求头。登录页另发匿名双提交 Token。
- **错误边界**：`session.Manager.GetSession` 返回 `(SessionInfo, error)`，严格区分 `ErrSessionNotFound` 与数据库故障；仅前者或用户 `disabled` 才清 Cookie，数据库故障返回 503 且保留 Cookie。
- **事务**：创建用户（users + user_roles + audit_logs）、启停用户（users + sessions + audit_logs）、重置密码、改密换 Session、**退出登录**（sessions 撤销 + audit_logs）均在单个 `sql.Tx` 中提交或整体回滚。`-reset-admin` 命令行重置也复用 `users.ResetPasswordTx`，不另写一套 SQL。
- **审计**：detail 字段有白名单 + 敏感键脱敏 + 长度上限，绝不记录密码 / Session token / CSRF token。`actor_name`、`target_id` 各截断到 128 字符，`user_agent` 256、`ip` / `request_id` 64，事件/模块/动作等代码字段 32，避免超长请求头把行撑大。列表排序 `created_at DESC, id DESC` 并有匹配复合索引。
- **登录入口**：先 `ValidateUsername`（3–64 字符、仅字母数字与 `._-`）再进限流，格式不合法直接 422 且不查库、不写审计，避免超长用户名污染限流键或绕过针对真实账号的计数。限流前先查 IP 白名单；通过后检查锁定状态；密码错误达到阈值才累加并锁定，锁定与解锁分别写 `security/lock`、`security/unlock` 审计。
- **退出登录**：先撤销会话，成功后才在与撤销同一事务里写 `logout/success`；撤销失败只写 `failure` 并保留 Cookie，绝不出现“审计说已退出、会话其实还活着”。
- **RBAC 管理**：角色与权限配置**只对超级管理员开放**（路由 `RequireAdmin` + 服务层 `ErrForbidden` 双保险），普通管理员只能在用户管理里分配「现有且不高于自己」的角色；角色创建、改权限、删除与用户角色分配都在单个 `sql.Tx` 内完成并写审计（含改动前后角色与权限集）；提交未知级别或给只读模块提「管理」直接 400。内置 `admin` 角色不能改名/改权限/删除；非管理员不能操作超级管理员账号、也不能改自己的角色；停用、降级时若会导致「没有启用的管理员」则整体拒绝。
- **系统设置**：只接受代码登记过的键，按类型校验（文本长度、整数范围、IP/CIDR 列表），保存与审计同事务；读取走进程内缓存（单实例 SQLite 前提下成立），保存后刷新，无需重启。
- **限流**：全局与登录防爆破均使用有界 LRU + 空闲淘汰的令牌桶，防止随机源 IP 耗尽内存。登录限流键为 `ClientIP|username`。`/healthz`、`/readyz`、`/static/` 独立挂载，不进入业务限流。
- **渲染**：`httpx.Render` 先渲染到 `bytes.Buffer`，成功后才写 Content-Type、状态码和字节流。`statusRecorder` 实现 `Unwrap`，`Recover` 仅在响应未提交时写 500。
- **SQLite 适用边界**：SQLite 仅适用于**单机单实例、本地磁盘**。严禁在 NFS / SMB 等网络文件系统上共享数据库或 WAL 文件，也严禁多实例共享同一库。连接池限制为单连接以降低写锁竞争；`StrictPragmas(true)` 已启用，DSN 显式设置 `journal_mode=WAL` + `busy_timeout=5000` + `foreign_keys=1`。数据目录与数据库文件在启动时被收紧为 0700 / 0600（对已存在的目录同样生效）。

## 验收命令

```bash
make setup-tools && make gen && make build && make test
```

### `bin/` 里的两个生成器

它们只在**改代码时**用，运行 `bin/server` 时完全不需要：

| 工具 | 作用 | 什么时候必须跑 |
| --- | --- | --- |
| `bin/sqlc.exe` | 读 `db/queries/*.sql`，生成 `internal/store`（参数与行结构的 Go 代码） | 新增/修改任何 SQL 查询后：`.\bin\sqlc.exe generate` |
| `bin/templ.exe` | 把 `.templ` 模板编译成 `*_templ.go`（Go 代码） | 改任何页面模板后：`.\bin\templ.exe generate` |

生成的 `*_templ.go` 与 `internal/store/*.go` 都**提交进仓库**，所以只改业务逻辑时不跑也没关系；`make gen` 会把两者一起重跑。版本由 `Makefile` 的 `SQLC_VERSION` / `TEMPL_VERSION` 锁定，`make setup-tools` 按这两个版本重装。

