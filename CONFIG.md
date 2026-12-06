# CONFIG.md — 配置与目录

## 1. 设计原则

运行配置只保留三项，避免过期环境变量在升级后静默改变安全行为。数据库路径、Session 时长、超时、限流、请求体上限、可信代理全部固定在代码中，修改需要改代码并重新构建。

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

## 4. 固定参数

| 参数 | 固定值 |
| --- | --- |
| Session 总时限 | 默认 12 小时（系统设置可改，0 = 不设绝对时限；改小只影响新会话） |
| Session 空闲超时 | 默认 30 分钟（系统设置可改，0 = 关闭） |
| 单账号在线会话数 | 默认 0 不限制（系统设置可改，0–20，超出挤掉较早会话） |
| 口令长度/必含类别/有效期 | 默认 12 位、最长 32 位、必含大写+小写+数字（符号默认不强制）、90 天（系统设置可改：四类字符复选框，勾选即该类必须出现） |
| 新建账号强制改密 | 建号表单逐账号勾选，默认勾选 |
| 审计日志保留 | 默认 180 天（系统设置可设 180–3650；启动清一次，之后每 24 小时清理；旧值 0 启动时抬到 180） |
| 邮件服务 | 系统设置「邮件服务」组：SMTP 主机/端口/账号/密码、发件人地址与名称、站点访问地址；默认关闭，465 隐式 TLS、其它端口强制 STARTTLS |
| 连接/读 Header 超时 | 5 秒 |
| 单请求执行超时 | 10 秒 |
| 优雅关闭超时 | 10 秒 |
| 全站限流 | 20 rps，burst 40 |
| 登录限流 | 1 rps，burst 5 |
| 请求体上限 | 1 MiB |
| 可信代理 | `127.0.0.1/32`、`::1/128` |
| 初始管理员 | 账号 `admin`；首次初始化生成随机临时密码，登录后强制改密 |

这些值不读取 `.env`。需要调整时改 `internal/config/config.go` 的常量并重新构建。

可信代理只认回环地址：反向代理与程序同机时能拿到真实客户端 IP；代理在另一台机器时，需要把它的地址段加进 `DefaultTrustedProxyCIDRs` 后重新构建。程序不会信任任意请求自带的 `X-Forwarded-For`。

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

`.env` 留在应用目录根部，不放进 `data/`：它只保存 `APP_ENV`、`ADDR`、`TLS_MODE` 三项部署配置，**不保存业务凭据**。SMTP 密码等敏感设置存放在 `data/` 下的数据库里，备份 `data/` 时按敏感数据保护。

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
| 启动提示端口被占用 | 已有实例或别的程序占用 | 结束进程或修改 `ADDR` |
| 服务启动后立即退出 | `data/` 为空，服务模式拒绝自动初始化 | 先交互运行一次或执行 `service install` |
| 修改 `.env` 不生效 | 进程环境变量覆盖了文件 | 检查 `APP_ENV` / `ADDR` / `TLS_MODE` 是否已导出 |
