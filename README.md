# GoWeb

单文件 Go Web 基础平台：`net/http` + SQLite（无 CGO）+ SQLC + Goose + templ + htmx。一个程序同时承担前台运行、Windows 服务、Linux systemd 服务和离线管理命令，不再依赖 WinSW、安装脚本或外部证书工具。

## 作为公共基础平台使用

`go-web-base` 也可以作为独立 Go Module `github.com/hezhengyue/go-web-base` 被其他独立业务项目引用。业务项目只需要调用 `platform/baseapp.Open` 并注册自己的权限、菜单、路由、设置和数据库迁移，即可复用 Base 的登录、Session、用户、角色/RBAC、审计、设置、系统备份、任务中心、CSV、TLS、邮件和公共 UI。

- 接入方式与示例：`docs/integration.md`
- 公共 API 清单：`docs/api.md`
- 版本与自动更新：`docs/upgrading.md`
- 外部独立模块示例：`examples/externalapp`
- 下游兼容契约：`BASE_COMPATIBILITY.md`

Base 独立运行方式（`cmd/server`、`make build`、服务安装等）保持不变。

## 一分钟运行

Windows 双击 `server.exe`，或在终端执行：

```powershell
.\server.exe
```

Linux：

```bash
chmod +x server
./server
```

首次运行会在**程序所在目录**自动生成：

```text
.env
data/db/goweb.db
data/certs/server.crt
data/certs/server.key
```

控制台会打印：

```text
管理员账号：admin
临时密码：<随机生成>
临时密码只显示这一次；首次登录必须修改密码。
```

浏览器会自动打开 `https://127.0.0.1:24443`。自签证书会触发一次浏览器警告，确认继续即可；这是本地加密，不代表受信任的公共证书。

> 首次初始化不再使用固定密码。临时密码只在初始化终端输出一次；如果错过了，不用停服务，直接执行 `reset-admin` 重新生成即可。

## 三个配置项

应用根目录的 `.env` 只保留三项基础配置，其他参数固定在代码里；反向代理部署另有两个可选且严格校验的高级项（`TRUSTED_ORIGINS`、`TRUSTED_PROXY_CIDRS`，见 [CONFIG.md](CONFIG.md) 3.4）：

| 键 | 默认值 | 说明 |
| --- | --- | --- |
| `APP_ENV` | `production` | `dev` 或 `production`；只影响 Cookie Secure 矩阵与日志格式/级别 |
| `ADDR` | `0.0.0.0:24443` | 只接受 `IP:端口`；主机名（如 `example.com`）会启动失败 |
| `TLS_MODE` | `true` | `true` 自动生成证书并启用 HTTPS；`false` 使用普通 HTTP |

`.env` 不存在时自动生成，存在时**绝不覆盖**；`.env` 必须是应用目录内的普通文件，符号链接、目录等一律拒绝，新文件以独占方式创建。操作系统环境变量优先于 `.env`。修改后重启程序或服务生效，不支持热加载。

`APP_ENV` 的边界很清楚：

- `dev + TLS_MODE=true`：HTTPS，Secure Cookie。
- `dev + TLS_MODE=false`：HTTP，允许非 Secure Cookie，适合本机开发。
- `production + TLS_MODE=true`：HTTPS，Secure Cookie。
- `production + TLS_MODE=false`：仍强制 Secure Cookie，必须放在 HTTPS 反向代理之后。

## 目录与数据

所有路径都以**应用目录**为锚点，不依赖启动时的工作目录：

| 路径 | 内容 |
| --- | --- |
| `<AppDir>/.env` | 三项运行配置 |
| `<AppDir>/data/db/goweb.db` | SQLite 数据库（含 WAL/SHM） |
| `<AppDir>/data/media/branding/` | 站点 Logo 与浏览器图标 |
| `<AppDir>/data/media/` | **全部媒体文件的根**：图片、照片等一律按用途建子目录（例如业务上传的图片放 `data/media/uploads/`），不再散落到 `data/` 根 |
| `<AppDir>/data/logs/` | 应用日志（按天分割） |
| `<AppDir>/data/certs/server.crt` | 自签证书 |
| `<AppDir>/data/certs/server.key` | 私钥，Linux 0600；Windows 仅 SYSTEM / Administrators / LocalService 可读写，生成者可读 |

运行时目录树（升级只替换 `server`/`server.exe`，`.env` 与 `data/` 原地不动）：

```text
server.exe
.env
data/
  db/goweb.db
  media/branding/
  media/uploads/      以后放业务上传的图片等媒体文件，需要时新建
  logs/
  certs/
```

从旧布局（`data/goweb.db`、`data/branding/`）升级**不再自动搬迁**：主库和 WAL 必须作为一个整体移动，中途失败会留下"新库 + 旧 WAL"的半迁移状态。启动时若检测到旧文件会直接报错并列出路径，删除旧文件（测试数据可直接删）或手工整体移动后即可正常启动。

手工迁移前先停服务、备份整个 `data/`。三个坑必须先避开：`mv` 会静默覆盖同名文件（四个 SQLite 文件里任何一个在目标已存在都不行，不只是主库）；`mv data/branding data/media/branding` 在目标已存在时会把源目录塞进目标**里面**，变成 `data/media/branding/branding/`，程序就再也读不到原来的 Logo；`data/goweb.db*` 会连 `data/goweb.db.bak` 之类的备份一起搬走。

Linux / macOS：

```bash
cp -a data "data.bak-$(date +%Y%m%d%H%M)"          # 1. 先备份
for f in goweb.db goweb.db-wal goweb.db-shm goweb.db-journal; do   # 2. 四个目标都要空
  if [ -e "data/db/$f" ] || [ -L "data/db/$f" ]; then
    echo "目标文件已存在：data/db/$f，请先人工确认，禁止自动覆盖"; exit 1; fi
done
if [ -e data/media/branding ] || [ -L data/media/branding ]; then
  echo "目标目录已存在：data/media/branding，请先人工比对合并"; exit 1; fi
mkdir -p data/db data/media
for f in goweb.db goweb.db-wal goweb.db-shm goweb.db-journal; do   # 3. 只搬这四个文件
  [ -e "data/$f" ] && mv "data/$f" data/db/
done
[ -d data/branding ] && mv data/branding data/media/branding      # 4. 目标不存在才改名
```

Windows PowerShell：

```powershell
Copy-Item data "data.bak-$(Get-Date -f yyyyMMddHHmm)" -Recurse
$files = 'goweb.db','goweb.db-wal','goweb.db-shm','goweb.db-journal'
foreach ($f in $files) {                    # 四个目标文件都要空
  if (Test-Path "data\db\$f") { throw "目标文件已存在：data\db\$f，请先人工确认，禁止自动覆盖" } }
if (Test-Path data\media\branding) { throw '目标目录已存在：data\media\branding，请先人工比对合并' }
New-Item -ItemType Directory -Force data\db,data\media | Out-Null
foreach ($f in $files) {
  if (Test-Path "data\$f") { Move-Item "data\$f" data\db\ } }
if (Test-Path data\branding) { Move-Item data\branding data\media\branding }
```

迁移后核对：`data/db/` 下没有残留的旧主库、`data/media/branding/` 里的文件是平铺的（不是再套一层 `branding/`），再启动服务。

- 编译后的程序：`AppDir` 是 `os.Executable()` 解析软链接后的所在目录。
- `go run`：如果可执行文件位于临时 `go-build` 目录且当前目录有 `go.mod`，`AppDir` 使用项目根目录，避免把数据写进临时目录。

备份：超级管理员可在「系统管理 → 备份」点「立即备份」，后台在 `data/backups/` 生成 `backup-YYYYMMDD-HHMMSS.zip`（SQLite `VACUUM INTO` 一致性快照 + `media/` + `certs/`，不含日志与历史备份），可下载、删除。同一时间只允许一个备份任务；数据库快照和媒体集合在同一个媒体协调锁内完成。恢复第一版仍是停服务后手工解压，步骤见 [docs/backup-restore.md](docs/backup-restore.md)，不要直接把 ZIP 解压到应用根目录。SQLite 只适用于**单机单实例、本地磁盘**，不要把 `data/` 放到 NFS/SMB 或多实例共享。

启动顺序是固定的：加载配置 → 检查 `data/`（真实目录、非挂载点、本地文件系统）→ 打开日志文件 → 初始化数据库 → 生成 TLS 证书 → 启动 HTTP。文件日志是启动过程中第一个落盘的东西，所以 `data/` 的挂载点与文件系统检查必须在它之前完成，否则放在 NFS/SMB 上的目录里已经多出一份日志了。

`data/`、`data/db/`、`data/logs/`、`data/media/`、`data/media/branding/`、`data/certs/` 都必须是真实目录；数据库、日志、品牌图片、证书、私钥、`service-error.log` 都必须是普通文件且只有一个硬链接。符号链接、Windows 目录联接（junction）、Reparse Point 一律拒绝：`MkdirAll`、`OpenFile`、`Chmod` 都会跟随链接，一旦被指到外部路径，0700 权限和写入就会落到别人的目录里。这层检查由 `platform/safepath` 统一提供，前台启动、`reset-admin`、服务模式和运行期上传都走同一套，不依赖服务安装预检查。

`safepath.Dir` / `safepath.File` 是**整条路径**逐级检查，并且返回规范化后的路径；调用方必须用返回值去做 `MkdirAll`、`Chmod`、`Remove`、`OpenFile`，检查的对象和实际操作的对象才是同一个。**路径里出现 `..` 组件直接拒绝**：`filepath.Clean` 会把 `link/../branding` 折成 `branding`，而内核解析时会先跟随 `link` 再处理 `..`，两者不是同一个位置，这种输入没有正当用途。

打开文件也做了句柄级保护：Unix 带 `O_NOFOLLOW`；Windows 用 `CreateFile` + `FILE_FLAG_OPEN_REPARSE_POINT` 打开，再查已打开句柄的属性，是 Reparse Point、目录或多硬链接就关掉拒绝，检查与打开之间不再留"被换成链接"的窗口。

仍有的残余风险（已知且接受）：`data/` 的各级目录如果在"检查之后、打开之前"被有写权限的人换成链接，最终文件本身仍是普通文件，句柄层面看不出来。SQLite 驱动按路径名自行打开数据库、证书写入用"临时文件 + 重命名"，也都属于这一类。挡住这条的前提是 `data/` 的 ACL 只有 SYSTEM/Administrators 可写（服务安装会收紧），因此普通前台运行时请确保应用目录不放在其他用户可写的路径下。

## 系统服务

服务名 `goweb`，显示名 `GoWeb`。

Windows（管理员终端）：

```powershell
.\server.exe service install
.\server.exe service status
.\server.exe service stop
.\server.exe service start
.\server.exe service restart
.\server.exe service uninstall
```

Linux（root / sudo）：

```bash
sudo ./server service install
sudo ./server service status
sudo ./server service stop
sudo ./server service start
sudo ./server service restart
sudo ./server service uninstall
```

`service install` 的顺序是：检查并保护安装目录（含符号链接/目录联接、数据文件链接和上级目录权限）→ 检查是否已安装 → 初始化数据库与证书 → 打印随机临时密码（仅新库）→ 准备目录/账号权限 → 安装 → 启动。启动时会等待 TCP 端口真正监听成功，并请求 `/readyz` 确认 HTTP 与数据库就绪，避免出现“服务 Running 但网页打不开”。Windows 若切换 LocalService、启动或就绪检查失败，会禁用自动启动并卸载刚创建的服务，不会留下以 LocalSystem 自动运行的服务。`service uninstall` 只停止并卸载服务，**保留** `.env`、`data/` 和证书。

- Windows 服务账号：`NT AUTHORITY\LocalService`；创建时先禁用启动，切换账号成功后才设为延迟自动启动，失败会回滚并卸载。
- Linux 服务账号：系统用户 `goweb`，systemd 重启策略 `on-failure`。
- Linux 应用目录不能放在 `/home`、`/root` 下；Windows 不能放在 `%USERPROFILE%` 下。Windows 建议直接使用 `C:\GoWeb`（其父目录 `C:\` 默认不允许普通用户删除子项）；Linux 建议 `/opt/goweb`、`/srv/goweb`。
- Linux 安装会拒绝应用目录、`data/`、`data/certs/`、`.env`、数据库/WAL/证书文件和可执行文件的符号链接；`.env` 必须是普通文件；`chownTree` 递归拒绝 `data/` 内的符号链接、非普通文件和任何多硬链接文件；`data/` 必须与应用目录位于同一本地文件系统，`data/` 本身及其下都不允许出现挂载点或 bind mount；需要独立数据盘时，把整个应用目录放到该盘，而不是单独挂载 `data/`。安装前和递归改权限时都会用 `/proc/self/mountinfo` 检查，并拒绝 NFS/SMB/CIFS/SSHFS 等网络或 FUSE 文件系统；可执行文件在预检查阶段即设为 `root:root 0755`。要求所有上级目录属于 `root:root` 且不允许组/其他用户写入；应用目录会设为 `root:root`。已有 `goweb` 账号必须是 `nologin`/`false` Shell、密码已锁定或无密码、使用专用 `goweb` 主组且没有附加组。
- Windows 安装会拒绝应用目录、`data/`、`data/certs/`、`.env`、数据库/WAL/证书文件和可执行文件的符号链接、目录联接和重解析点；递归检查整个 `data/` 的文件类型和硬链接；拒绝 UNC 路径和网络映射驱动器；在 `app.Open()` 之前先把可执行文件的 ACL 收紧为 SYSTEM/Administrators 完全控制、LocalService 读取和执行，并在读取 `.env`/数据库之前收紧其 ACL；递归把文件所有者设为 Administrators，并检查上级目录所有者、普通用户/自定义组的危险写权限以及可继承的危险 ACE；无法识别的允许 ACE 类型会拒绝安装。
- 服务模式启动时数据库必须已初始化；空库会直接报错，不会静默创建一个没人知道密码的管理员。

详见 [SERVICE.md](SERVICE.md)。

## 忘记密码 / 重置管理员

**不需要停服务**：`reset-admin` 只打开数据库写用户与会话表，不启动 TLS/HTTP；服务下一次请求就会读到新密码哈希。Linux 建议用服务账号执行，避免 root 改动 WAL/SHM 属主：

```powershell
.\server.exe reset-admin
.\server.exe reset-admin 用户名
```

Linux：

```bash
sudo -u goweb /opt/goweb/server reset-admin admin
```

默认生成随机临时密码，撤销该账号全部旧会话，下次登录强制改密。临时密码只在命令输出中显示一次；`reset-admin` 不接受自定义密码参数，避免固定密码进入命令历史或进程列表。非超级管理员账号会被拒绝。

## 构建与测试

```bash
make gen       # 首次会自动把 sqlc/templ 安装到 ./bin，再生成代码（改代码后）
make build     # CGO_ENABLED=0，产出 bin/server
make test      # go test ./...；有 C 编译器时优先 -race，随后 go vet + 生成物漂移检查
make check-generated  # 重新生成 SQL/templ 代码，若与提交版本不一致则失败
make check-release     # 发布检查：模块路径、外部导入边界、禁止占位路径残留
```

`sqlc` / `templ` 生成物（`internal/store/*.sql.go`、`*_templ.go`）随源码提交；`make test` 在工具可用时会重新生成一次并比较内容，防止源文件改了、生成物没跟上。`webui/preview` 的 Playwright 用例当前共 32 条（`preview.spec.js` 23 条 + `base-pages.spec.js` 9 条），不在 `make test` 链里（需要 Node 与浏览器），先在 `webui/preview` 执行 `npm ci`，再用 `make test-ui` 单独运行；GitHub Actions 的 `ui-test` job 使用 Ubuntu Chromium 执行同一组用例。

Base 正式模块路径已统一为 `github.com/hezhengyue/go-web-base`，全仓导入路径同步完成。`make check-release` 会校验 `go.mod` 模块路径正确、全仓无旧占位路径残留，并检查外部示例没有导入 Base 的 `internal` 包。当前正式版本为 `v0.2.0`，包含 `v0.1.1` 之后的公共 UI 架构治理、真实业务页面 UI 标准化、即时搜索无匹配状态与无障碍提示、导入进度浏览器回归等 UI 基线改进；`v0.1.1`、`v0.1.0` 保持原 Tag 不变。业务项目使用 `require github.com/hezhengyue/go-web-base v0.2.0` 引用，后续版本按实际发布 Tag 升级。不要用 `master` 提交号替代正式版本依赖。

> Windows 上若 `go test` 报 `fork/exec ...\xxx.test.exe: Access is denied`，
> 是系统策略禁止执行 `%TEMP%` 下刚生成的测试程序，与代码无关。把 Go 的临时
> 目录放进项目内即可：`make test GOTMPDIR=./.gotmp`（Make 会把它转成绝对
> 路径并自动创建，`.gotmp/` 已在 `.gitignore` 中）。等价的手工方式：
> `mkdir .gotmp; $env:GOTMPDIR = "$PWD\.gotmp"; go test ./...`。
>
> 本机 `CGO_ENABLED=0` 且没有 C 编译器时 `make test` 会自动降级为普通
> `go test`；带 gcc 的 CI 会走 `go test -race`。

直接构建：

```bash
CGO_ENABLED=0 go build -o bin/server ./cmd/server
```

Windows PowerShell：

```powershell
$env:CGO_ENABLED = "0"
go build -o .\bin\server.exe .\cmd\server
```

交叉编译：

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"; $env:GOARCH = "amd64"
go build -o .\dist\goweb-linux-amd64 .\cmd\server

$env:GOARCH = "arm64"
go build -o .\dist\goweb-linux-arm64 .\cmd\server
```

发布包用 `.\package.ps1` 生成 Windows/Linux 两套二进制包，包内只有程序、`.env.example` 和文档，不含 `.env`、`data/`、证书或日志。

## 业务与安全要点

- 管理员只在 `users` 表为空时创建；重复启动不会重置已有密码。
- 用户首次登录、管理员重置密码、`reset-admin` 都通过 `must_change_password` 强制改密；管理员新建账号时在「新建用户」表单里按账号勾选/取消「首次登录必须修改密码」（默认勾选，取消后新账号用管理员设的初始密码直接进入）。
- 用户名规则：2–64 个字符，大小写敏感，允许**汉字**、拉丁字母、数字和 `.` `_` `-`；不允许空格、全角字符、组合重音符，也挡掉了西里尔/希腊这类与拉丁字母同形的书写系统（避免 `аdmin` 冒充 `admin`）。中文用户名在数据库里按 UTF-8 原样存储、精确匹配，审计日志和 CSV 导出都能正常显示。显示名不限字符集，1–128 个字符。
- 密码策略：默认至少 12 位、最多 32 位（按字符计，且不得超过 bcrypt 的 72 字节）、必须包含大写字母、小写字母、数字（符号默认不强制）、无空格、不能等于用户名；**最短长度、必须包含的字符类别（大写/小写/数字/符号四个复选框，勾选即该类必须出现）、有效期天数**都可在「系统设置」里调整，保存后立即生效。首次管理员使用随机临时密码，不再有固定出厂密码。
- 口令到期后登录仍会成功，但账号会被标记为「必须先改密」，除个人中心外一律跳回 `/account`，并写一条 `password_expired` 安全审计；如果这个标记写库失败，登录直接失败，不会发出普通会话。
- 登录失败锁定、登录 IP 白名单、全站与登录限流、CSRF、跨源保护、审计日志均保留。
- 会话有两道时限：**总时限**默认 12 小时（可设 0–24，0 表示不设绝对截止），到点必须重新登录，改小只影响新会话；**无操作自动退出**默认 30 分钟（可设 0–1440，0 表示关闭），超过阈值没有请求即注销并删除会话行。两者同时生效，谁先到算谁。活动续期在启用空闲超时时取超时的一半（最多 1 分钟）；过期判定和每小时的后台清理都额外容忍一个续期间隔，弥补数据库时间最多滞后一个间隔的问题（1 分钟配置实际最长约 90 秒），不会把不规则访问的活跃用户误注销。关闭超时时仍按 1 分钟续期，重新开启不会把一直活跃的会话立刻注销。
- 单账号同时在线会话数默认不限制（可设 0–20）；设置上限后，新登录会在同一事务里裁掉较早的会话再插入本次会话，清理或写入失败就整体回滚，不会悄悄超出上限；同一秒创建的会话按插入顺序判断新旧。
- 审计日志默认保留 **180 天（半年）**，可在「审计日志」组设 180–3650 天；启动先清一次、之后每 24 小时清理一次过期记录。删除过期记录和写 `system/audit/purge` 审计在同一个事务里，写审计失败会回滚删除。旧版本的 `0`（永久保留）会在启动时自动抬到 180 天。
- 用户账号可填邮箱（`users.email`，可空；非空时全局唯一、保存时统一小写去空白）。「邮件服务」组配置 SMTP（465 走隐式 TLS，其它端口强制 STARTTLS，不降级明文），设置页底部提供「测试发信」；密码只保存不回显，数据库文件本身是凭据边界。
- 「用户 → 导入」按 CSV 批量开通账号：正式表头是 `用户名,显示名,邮箱,角色`，也兼容旧模板的 `username,display_name,email,role`；列顺序任意，大小写与首尾空白不影响识别。显示名留空时用用户名，`role` 填**角色名称**（即「角色与权限」页面上显示的名称，不是内部 code；名称里的逗号、分号都是合法字符），留空不分配；状态不能经 CSV 修改，导入的账号一律启用 + 首次登录强制改密。单次最多 2000 行，只有表头也允许（空导入，`total=0`）。编码与分隔符默认自动识别：按**整份文件**判定，UTF-8 / GBK / UTF-16、逗号或 Tab 都能直接上传；无 BOM 且 UTF-8 与 GBK 都能解释的文件（例如 GBK 的「隆」）会提示编码无法可靠判断，可在上传页「文件编码」里手动选择 UTF-8 / GBK / UTF-16LE / UTF-16BE，避免中文姓名被静默解错；分隔符按第一条逻辑记录嗅探，裸 CR 换行的老式文件也能正确识别。无 BOM 文件如果末尾出现不完整 UTF-8 序列、且整份文件仍能按 GBK 完整解码，会提示编码无法可靠判断并让用户手动选择；只有 GBK 也解不通时才提示文件可能不完整，两种编码都解不通则提示另存为 UTF-8；带 UTF-8 BOM 的文件也会校验 BOM 之后的内容。UTF-16 在解码前会校验字节长度与代理项，孤立代理项/奇数长度直接拒绝，不会以「�」入库；UTF-8/GBK 文本里混入 NUL 也会直接拒绝。`.csv` 与 Excel 的「Unicode 文本」`.txt` 都能直接选，上传 Excel 工作簿（xlsx/xls）会被按文件头拦住并提示另存为；页面提供「示例」下载，示例只说明字段格式（邮箱故意留空），上传前要替换成真实用户信息和可正常收信的邮箱。CSV 解析错误带「第 N 行第 M 列」。每行独立建号并发送含**随机初始密码**的开通邮件（首次登录强制改密）；发信明确失败（包括发信实现 panic、服务停止导致的中断）会回滚该行账号并记入任务错误列表，不会留下收不到密码的账号。若结束标记已提交、但没拿到服务器最终确认（断连/超时/停服），按**投递结果未知**处理：保留账号、统计单列「待确认」，任务标失败并提示检查收件情况后人工处理，避免邮件已到而账号被删。导入使用任务中心 `platform/taskcenter` 持久化任务与阶段事件，按 `import:<token>` 幂等去重，后台由 worker 执行；服务停止时等待任务退出再关库，未注入 worker 或任务中心时入口直接 503，不会降级成裸 goroutine。进度页可看已开通/失败数与逐行错误，也可请求取消；进程重启后遗留任务标记为「已中断」，不会自动续跑，历史在「任务中心」可查。表头与字段规则见 [docs/csv-schema.md](docs/csv-schema.md)。
- 「用户 → 导出」按当前列表的搜索词与状态筛选导出（ID、用户名、显示名、邮箱、角色、状态、创建时间，单次最多 20000 条，全量含超管与无邮箱账号）；只带业务字段（不含密码哈希或会话），角色列显示角色名称，并按两段写审计：`export`（发起）+ `export_result`（服务端写出结果/失败）。表头与导入共用同一份字段定义；每行都有邮箱时导出文件可以直接传回导入页（ID、状态、创建时间会被忽略并在进度页提示）；把整份报表回导会因用户名已存在而逐行失败（常用法是删掉已有行、只留新增行），只要有一行没有邮箱，整份文件会在创建任务之前被拒绝。
- 审计日志页支持按关键词、事件类型、结果、起止日期筛选，并可**导出 CSV**（UTF-8 BOM，Excel 直接打开不乱码；单次最多最近 20000 条，超出用日期缩小范围）；导出只读权限即可，单元格做了 Excel 公式注入防护。导出分两段写审计：响应开始前写 `authorization/audit/export`（`phase=started`），CSV 写完后写 `export_result`（成功 `phase=written` / 失败 `phase=write_failed`），记录筛选条件、条数、操作者与请求 ID；发起审计失败时拒绝导出。
- 应用日志写入 `data/logs/app-YYYYMMDD.log`：按天自动切新文件，旧日志保留 180 天；不再按大小切段或压缩。
- 系统设置页按功能分为「站点与品牌 / 登录防护 / 口令策略 / 会话安全 / 审计日志 / 任务中心 / 邮件服务」七组，按单列分组卡片展示，每项按“左侧标签、右侧控件、说明在控件下方”排版，底部是保存条；可改站点名称、站点 Logo、浏览器图标（favicon）、登录白名单、失败锁定次数与时长、口令长度与必含类别、口令有效期、无操作自动退出时长、会话总时限、单账号会话数、审计日志保留天数（180–3650）、任务历史保留天数（1–3650，默认 30）、SMTP 服务器/端口/账号/密码/发件人与站点访问地址；文字和图片统一点「保存设置」后生效。新建账号是否强制首次改密不在这里，而是建号表单里的逐账号选项。
- RBAC 仍是「用户 → 一个角色 → 模块权限（无/只读/管理）」，可分配模块包括用户管理、审计日志、系统设置、任务中心；角色与权限配置、系统备份属于最高信任级别，仅超级管理员可访问，不进入可分配权限目录。普通账号管理用户时通过 `users:write` 分配已有角色，且不能分配超出自身权限的角色；内置超级管理员角色受保护。角色名称创建后不可修改；重名判断使用独立的 `name_key` + 唯一索引，键按 Unicode 简单折叠（与 `strings.EqualFold` 同一套规则）计算，`Å`/`å`、`Σ`/`ς` 这类变体在并发创建时也只会成功一个。升级旧库时先整体检测新的重名冲突；若旧数据里同时存在 `Σ` 和 `ς`，启动会指出冲突角色 ID/名称，Go 回填不改任何角色行，按提示直接改数据库中的角色名称再重启即可。
- Logo 与浏览器图标在设置页选择文件或勾选清除后，随整张设置表单一起提交；文件存 `<AppDir>/data/media/branding/`，数据库只记文件名；保存成功后旧文件自动删除。新上传只接受 PNG / JPEG / WebP / ICO，SVG 不再接收（历史 SVG 文件仍可正常显示）；媒体文件统一放在 `data/media/` 下，以后新增图片类型按用途建子目录。
- 后台任务统一通过 `platform/worker` 的 `Runner` 注入：服务停止后 `Go` 返回 false，运行中的任务收到取消 context，`Stop` 后 `Wait` 等全部退出再关数据库。业务任务统一使用 `platform/taskcenter` 持久化状态、进度、阶段事件、取消与历史（表 `task_center_tasks` / `task_center_events`，迁移 `00007_task_center.sql`、`00008_task_center_client_ip.sql`）；它不做自动重试或断点续跑，进程重启后遗留活动任务标记 `interrupted`。旧 `platform/jobs.Manager` 仅保留历史兼容，不再用于新任务。任务中心页面按 `tasks:read` / `tasks:write` 控制查看与取消：普通用户只能查看、取消自己的任务；超级管理员默认查看全部任务和只读详情/事件，但只能取消自己的任务，页面不提供人工物理删除，由系统设置「任务历史保留天数」（默认 30 天，范围 1–3650 天）自动清理。列表展示操作者与提交时的来源 IP，并支持按范围、操作者、状态与任务类型筛选。详见 [docs/task-center.md](docs/task-center.md)。
- 「系统管理 → 备份」仅超级管理员可访问：点「立即备份」后后台生成 `data/backups/backup-*.zip`（SQLite `VACUUM INTO` 一致性快照、`media/`、`certs/`，不含日志与历史备份），页面可看进度、请求取消、下载、删除，列表支持多选批量删除；任务状态由任务中心持久化。创建/下载/删除都写审计（批量删除按每个文件分别记录），下载用 `safepath.OpenFile` 做句柄级校验、删除用 `safepath.File` 复核整条路径链。备份单任务运行，临时文件放在独立 staging 目录；恢复步骤见 [docs/backup-restore.md](docs/backup-restore.md)。
- `/healthz`、`/readyz`、`/webui/static/`、`/app-static/`、`/branding/` 不进入业务限流，但仍走公共中间件链（客户端 IP、请求 ID、访问日志、panic 兜底、安全响应头）；`/readyz` 会 Ping 数据库。反向代理部署的可信 origin / 代理网段见 [CONFIG.md](CONFIG.md) 3.4。

## 文档

- [CONFIG.md](CONFIG.md)：配置来源、校验规则、目录解析与固定参数。
- [TLS.md](TLS.md)：证书生成、SAN、重签、信任与反向代理。
- [SERVICE.md](SERVICE.md)：Windows 服务与 Linux systemd 的安装、权限、日志与卸载。
- [docs/csv-schema.md](docs/csv-schema.md)：CSV 数据交换规范（字段定义、表头与别名、方向、模板），新增导入导出必须遵守。
- [docs/import-export.md](docs/import-export.md)：CSV 导入导出与后台任务的基础能力、接线清单。
- [docs/integration.md](docs/integration.md)：外部业务项目接入方式、`baseapp` 模块注册与运行示例。
- [docs/api.md](docs/api.md)：Base 公共包与稳定 API 清单。
- [docs/database-migrations.md](docs/database-migrations.md)：数据库迁移所有权、独立业务版本表、旧布局检测与旧数据库接管 API 缺口（v0.2.0 不提供接管 API）。
- [docs/upgrading.md](docs/upgrading.md)：版本发布、依赖升级、Dependabot/CI 与安全更新流程。
- [docs/task-center.md](docs/task-center.md)：通用任务执行中心（`platform/taskcenter`）公共 API、状态机、取消与权限语义、迁移、Base 接入与限制。
- [BASE_COMPATIBILITY.md](BASE_COMPATIBILITY.md)：独立 Git / 正式 Go Module 依赖下的下游兼容契约与发布检查表。
- [docs/development.md](docs/development.md)：Base 开发规范（Worker 注入、任务中心边界、审计常量、导出两段式、上传策略）。
- [docs/backup-restore.md](docs/backup-restore.md)：备份 ZIP 结构、停服务恢复步骤与 SQLite WAL 清理。
- [webui/docs/README.md](webui/docs/README.md)：唯一公共 UI（webui）目录、Shell 自动资源、组件约定、TaskSnapshot 协议、调用示例与测试方法。

## 许可证

本项目采用 MIT License，详见 [LICENSE](LICENSE)。
