# CONFIG.md — 配置与目录

## 1. 设计原则

运行配置只保留三项基础设置，避免过期环境变量在升级后静默改变安全行为。数据库路径、Session 时长、超时、限流、请求体上限全部固定在代码中，修改需要改代码并重新构建。反向代理部署另有两个**可选且严格校验**的高级项（见 3.4），缺省即"同源 + 只信任回环代理"。

```dotenv
APP_ENV=production
ADDR=0.0.0.0:24443
TLS_MODE=true
```

## 2. 加载顺序

1. `ResolveAppDir()` 确定应用目录：
   - 编译后的程序：`os.Executable()` → `EvalSymlinks()` → 所在目录。
   - `go run`：可执行文件位于临时 `go-build` 目录，且当前工作目录有 `go.mod` 时，用当前工作目录。
2. `EnsureDotEnv(appDir, goRun)`：
   - `.env` 不存在：创建，权限 `0600`。编译程序写入 `APP_ENV=production`；`go run` 写入 `APP_ENV=dev`。
   - `.env` 已存在：原样返回，不修改、不补齐、不覆盖。
   - `.env` 是目录：直接报错。
3. `loadDotEnv()` 解析 `.env`，只填充**尚未存在**的环境变量；已存在的进程环境变量优先。
4. `LoadFrom(os.Getenv)` 校验三项，派生 `CookieSecure`、超时、限流、数据库/证书路径等。

`.env` 解析容忍 UTF-8 BOM、CRLF、空行、整行 `#` 注释、`export KEY=VALUE`、首尾空白和成对引号。格式错误的行会被跳过，不会让程序崩溃；真正非法的配置值会在校验阶段报错。

## 3. 三项配置

### APP_ENV

- 允许：`dev`、`production`，大小写不敏感，会先 `TrimSpace`。
- 缺省：`production`。
- 非法：启动失败；`staging` 已删除。
- 只影响：
  - Cookie Secure：`TLS_MODE=true` 时始终 `true`；`TLS_MODE=false` 时，`dev` 为 `false`，`production` 为 `true`。
  - 日志：`production` 使用 JSON，`dev` 使用文本并降低到 Debug 级别。

### ADDR

- 格式：`IP:端口`，例如 `0.0.0.0:24443`、`127.0.0.1:24443`、`[::]:24443`。
- 只接受 IP，不接受 `example.com:24443`、`localhost:24443`。
- 端口范围：1–65535。
- 缺省：`0.0.0.0:24443`。
- 监听范围是部署安全边界：`0.0.0.0` 会监听所有 IPv4 网卡，主机防火墙放行后同网段即可访问管理后台。只经本机反向代理访问时建议改成 `127.0.0.1:24443`；开启 HTTPS 不能替代主机防火墙和访问控制。
- 端口小于 1024 在 Linux 需要额外权限；推荐保持 24443。

### TLS_MODE

- 只接受字面量 `true` / `false`（大小写不敏感，会 `TrimSpace`）。
- 缺省：`true`。
- `true`：启动时检查/生成 `<AppDir>/data/certs/server.crt|server.key`，HTTP 服务使用 `ServeTLS`。
- `false`：不生成证书，直接 HTTP。`production` 下 Cookie 仍为 Secure，必须由 HTTPS 反向代理终结 TLS。

### 3.4 反向代理专用可选项（默认关闭）

只在程序位于反向代理之后、且代理会改写 `Host` 或改写 `Origin`/`Sec-Fetch-Site` 时才需要配置。**不写这两项时行为与旧版本完全一致**：只信任同源请求，只信任回环代理提供的转发头。

```dotenv
TRUSTED_ORIGINS=https://gw.example.com,https://admin.example.com:8443
TRUSTED_PROXY_CIDRS=10.0.0.0/8,2001:db8::/32
```

| 项 | 校验 | 作用 |
| --- | --- | --- |
| `TRUSTED_ORIGINS` | 逗号分隔的完整 origin（`https://host[:port]`），不得带路径、查询、片段或用户信息；生产/非回环地址必须 HTTPS，仅 `dev` 回环允许 HTTP；交给 `http.CrossOriginProtection.AddTrustedOrigin` 复核 | 加入跨源保护白名单。浏览器看到的 origin 与后端 `Host` 不一致时，POST 原本会返回 403「拒绝访问：跨站请求」 |
| `TRUSTED_PROXY_CIDRS` | 逗号分隔的合法 CIDR | **追加**到默认 `127.0.0.1/32,::1/128` 之后，不会移除回环默认值。决定哪些直连对端可以提供 `X-Forwarded-For` 等转发头 |

非法值会让启动失败，不会静默忽略。系统设置里的 `site_base_url` 只用于邀请邮件中的链接，**不参与跨源判定**；把它填成 `https://gw.example.com` 并不会自动信任该 origin，仍需配置 `TRUSTED_ORIGINS`。

典型失败路径：`production + TLS_MODE=false` 放在另一台机器的 HTTPS 反代之后，若未配置 `TRUSTED_ORIGINS`，所有非安全方法的请求都会被跨源保护以 403 拒绝；若未配置 `TRUSTED_PROXY_CIDRS`，审计日志里的客户端 IP 会记成代理地址，登录保护也按代理地址限流。

## 4. 固定参数

| 参数 | 固定值 |
| --- | --- |
| Session 总时限 | 默认 12 小时（系统设置可改，0 = 不设绝对时限；改小只影响新会话） |
| Session 空闲超时 | 默认 30 分钟（系统设置可改，0 = 关闭） |
| Session 最长寿命 | 30 天（硬上限，不可配置）。两项超时都设为 0 时，活跃会话仍以 `created_at` 为界回收，请求路径同步判定失效，避免 `sessions` 表无限堆积 |
| 单账号在线会话数 | 默认 0 不限制（系统设置可改，0–20，超出挤掉较早会话） |
| 口令长度/必含类别/有效期 | 默认 12 位、最长 32 位、必含大写+小写+数字（符号默认不强制）、90 天（系统设置可改：四类字符复选框，勾选即该类必须出现） |
| 新建账号强制改密 | 建号表单逐账号勾选，默认勾选 |
| 审计日志保留 | 默认 180 天（系统设置可设 180–3650；启动清一次，之后每 24 小时清理；旧值 0 启动时抬到 180） |
| 任务历史保留 | 默认 30 天（系统设置可设 1–3650；启动清一次，之后每 24 小时按最新设置清理；只清理终态任务及事件，清理写系统审计） |
| 邮件服务 | 系统设置「邮件服务」组：SMTP 主机/端口/账号/密码、发件人地址与名称、站点访问地址；默认关闭，465 隐式 TLS、其它端口强制 STARTTLS |
| 连接/读 Header 超时 | 5 秒 |
| 单请求执行超时 | 10 秒 |
| 优雅关闭超时 | 10 秒 |
| 全站限流 | 20 rps，burst 40 |
| 登录限流 | 1 rps，burst 5 |
| 请求体上限 | 1 MiB |
| 可信代理 | 默认 `127.0.0.1/32`、`::1/128`；可用 `TRUSTED_PROXY_CIDRS` 追加（见 3.4） |
| 初始管理员 | 账号 `admin`；首次初始化生成随机临时密码，登录后强制改密 |

这些固定值不读取 `.env`。其中明确标注“系统设置可改”的参数在后台「系统设置」页面保存并立即生效；其余固定值需要修改 `platform/config/config.go` 或对应模块代码后重新构建。可信代理网段 `TRUSTED_PROXY_CIDRS` 属于 `.env` 配置（见 3.4），修改后重启即可，不必重新构建。

可信代理默认只认回环地址：反向代理与程序同机时能拿到真实客户端 IP；代理在另一台机器时，在 `.env` 里追加 `TRUSTED_PROXY_CIDRS=<代理网段>` 后重启即可，不必改代码重新构建。程序不会信任任意请求自带的 `X-Forwarded-For`。

## 5. 路径

`SetAppDir(dir)` 会设置：

```text
DataDir  = <dir>/data                          # 备份与权限检查的唯一边界
DBPath   = <dir>/data/db/goweb.db
DBDSN    = file:...?..._pragma=busy_timeout(5000)&foreign_keys(1)&journal_mode(WAL)
CertFile = <dir>/data/certs/server.crt
KeyFile  = <dir>/data/certs/server.key
Media    = <dir>/data/media/                   # 全部媒体文件；新增类型建子目录
Branding = <dir>/data/media/branding/          # 管理员上传的站点 Logo 与浏览器图标
Backups  = <dir>/data/backups/                 # 页面创建的全站备份 ZIP（不参与再次打包）
Logs     = <dir>/data/logs/app-YYYYMMDD.log（按天分割，保留 180 天）
```

`.env` 留在应用目录根部，不放进 `data/`：它只保存 `APP_ENV`、`ADDR`、`TLS_MODE` 三项部署配置以及可选的 `TRUSTED_ORIGINS` / `TRUSTED_PROXY_CIDRS`，**不保存业务凭据**。SMTP 密码等敏感设置存放在 `data/` 下的数据库里，备份 `data/` 时按敏感数据保护。

SQLite DSN 对 Windows 路径和特殊字符做 URL 转义，并使用 `file:` URI。数据库只支持本地磁盘；WAL 不能放在 NFS/SMB，也不能多实例共享。启动时会检查数据目录所在文件系统：Linux 拒绝 NFS、CIFS/SMB、AFS、Ceph、9P、FUSE（含 SSHFS/rclone）等，并拒绝 `data/` 本身或嵌套挂载点；Windows 拒绝 UNC 路径和网络映射驱动器。

## 6. 修改配置

```text
停止服务 → 编辑 <AppDir>/.env → 启动服务
```

没有热加载。`service install` 之前也可以先手工放好 `.env`，安装过程会读取它；如果 `.env` 不存在，安装会先生成默认文件。

## 7. 常见错误

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `APP_ENV must be dev or production` | 写了 `staging`、拼写错误 | 改成 `dev` 或 `production` |
| `ADDR host must be an IP address` | 写了域名或 `localhost` | 改成 IP；本机用 `127.0.0.1` |
| `TLS_MODE must be true or false` | 写了 `1`、`yes`、`on` | 改成 `true` / `false` |
| POST 返回 403「拒绝访问：跨站请求」 | 反代改写了 `Host`/`Origin`，但未声明可信 origin | 在 `.env` 配置 `TRUSTED_ORIGINS=https://浏览器看到的域名` 后重启 |
| `TRUSTED_ORIGINS ...` 启动报错 | 带了路径/用户信息，或生产环境使用了 `http://` | 改成完整 HTTPS origin，例如 `https://gw.example.com` |
| `TRUSTED_PROXY_CIDRS ...` 启动报错 | CIDR 格式非法 | 改成 `10.0.0.0/8` 这类网段 |
| 启动提示端口被占用 | 已有实例或别的程序占用 | 结束进程或修改 `ADDR` |
| 服务启动后立即退出 | `data/` 为空，服务模式拒绝自动初始化 | 先交互运行一次或执行 `service install` |
| 修改 `.env` 不生效 | 进程环境变量覆盖了文件 | 检查 `APP_ENV` / `ADDR` / `TLS_MODE` 是否已导出 |
