# SERVICE.md — Windows 服务与 Linux systemd

## 1. 同一套命令

程序内置 `github.com/kardianos/service v1.3.0`，不依赖 WinSW、`.bat` 安装脚本或 systemd 手写文件。

```text
server service install
server service uninstall
server service start
server service stop
server service restart
server service status
server reset-admin [用户名]
```

Windows 用管理员终端；Linux 用 `root` 或 `sudo`。

## 2. 安装前

1. 把整个应用目录放到服务账号可访问的位置：
   - Windows：`C:\GoWeb` 等，**不能**在 `%USERPROFILE%` 下；`D:\GoWeb` 只有先把盘符根目录的 `Authenticated Users` 写权限收紧后才可用。
   - Linux：`/opt/goweb`、`/srv/goweb`、`/usr/local/goweb` 等，**不能**在 `/home`、`/root` 下。
2. 二进制、`.env`、`data/` 放在同一目录。程序按可执行文件所在目录解析路径。
3. 确认端口 24443 未被占用。`service install` 会先初始化数据库/证书，再安装；如果初始化失败，不会留下半安装的服务。
4. Linux 不能放在 `/root`、`/home` 下；Windows 不能放在当前用户目录（如 `C:\Users\Administrator`）下。`service install` 会在初始化前直接报错，不会生成 `data/`。

首次安装会创建：

```text
<AppDir>/.env
<AppDir>/data/db/goweb.db
<AppDir>/data/certs/server.crt
<AppDir>/data/certs/server.key
```

如果是新库，安装命令会打印管理员账号 `admin` 和**随机临时密码**。这是唯一一次在终端显示该密码的机会；服务启动后不会重复打印。首次登录必须改密。

## 3. Windows

### 安装

管理员 PowerShell：

```powershell
cd C:\GoWeb
.\server.exe service install
```

安装程序先以禁用启动状态创建服务，随后通过 `sc.exe config` 切换到 `NT AUTHORITY\LocalService`，成功后才改为延迟自动启动并启动。这样绕开 Windows 对“创建时直接指定内置账号”返回 1115 的限制；最终运行账号仍是 LocalService。若切换账号失败，程序会先禁用自动启动，再停止并卸载刚创建的服务，不留下以 LocalSystem 自动启动的服务。若启动或 `/readyz` 就绪检查失败，同样会回滚卸载。

实际配置：

| 项 | 值 |
| --- | --- |
| 服务名 | `goweb` |
| 显示名 | `GoWeb` |
| 运行账号 | `NT AUTHORITY\LocalService` |
| 启动方式 | 自动，延迟启动 |
| 失败动作 | 5 秒后重启，60 秒重置计数 |

目录 ACL 由安装程序通过 `icacls` 设置：

- 应用目录：所有者设为 Administrators；先重置已有 DACL，再授予 SYSTEM / Administrators 完全控制，LocalService 读与执行。
- 可执行文件：预检查阶段（`app.Open()` 之前）先检查重解析点和硬链接，然后立即设置 SYSTEM / Administrators 完全控制、LocalService 读取和执行；`Prepare()` 再做一次最终确认。
- `data/`、`data/certs/`、`data/db/`、`data/media/`、`data/backups/`：递归把所有者设为 Administrators、重置已有 ACL 后，授予 SYSTEM / Administrators 完全控制，LocalService 修改（SQLite 需要写 WAL，备份目录需要创建 ZIP 和临时 staging）。安装会在读取 `.env` 和数据库之前先收紧它们的 ACL，避免高权限进程先读取不可信文件。
- 安装前会递归检查整个 `data/`：拒绝符号链接、Junction/重解析点、非普通文件和多硬链接文件；拒绝 UNC 路径和网络映射驱动器；同时检查上级目录所有者和 DACL，包括可继承到应用目录的危险 inherit-only ACE。普通用户或自定义组拥有删除/替换/改 ACL/改所有者等危险权限时拒绝安装；无法识别的允许 ACE 类型也会拒绝安装（不默认视为安全）。建议把应用目录放在 `C:\GoWeb` 这类由管理员控制的位置。
- `.env`：SYSTEM / Administrators 完全控制，LocalService 只读。
- `server.key`：SYSTEM / Administrators 完全控制，LocalService 可读写，生成者可读。

### 常用操作

```powershell
.\server.exe service status
.\server.exe service stop
.\server.exe service start
.\server.exe service restart
.\server.exe service uninstall
```

也可以配合系统工具查看：

```powershell
sc.exe query goweb
sc.exe qc goweb
```

### 日志

事件查看器 → `Windows 日志 → 应用程序`，来源 `goweb`。服务模式下 stdout/stderr 不保留；应用日志同时写入 `<AppDir>\data\logs\app-YYYYMMDD.log`，按天分割，旧日志保留 180 天。

如果服务在进入 HTTP 服务前就退出，最后一条启动错误会写到 `<AppDir>\data\service-error.log`；`service install/start` 也会在服务未保持运行时直接报出该错误。这个文件上限 256KB，单条记录上限 64KB，写满后整份截断重写，只保留最近的错误；错误文本里的换行会折叠成空格，保证一条错误占一行。读取最后一条错误时只读文件末尾 8KB，不会把整个文件读进内存。

### 卸载

```powershell
.\server.exe service uninstall
```

只停止并删除服务，保留 `.env`、`data/`、证书。需要彻底清理时再手工删除整个应用目录。

## 4. Linux（systemd）

### 安装

```bash
sudo /opt/goweb/server service install
```

实际配置：

| 项 | 值 |
| --- | --- |
| unit | `goweb.service` |
| 运行账号 | 系统用户/组 `goweb` |
| 启动方式 | `multi-user.target` |
| 重启策略 | `on-failure`，5 秒后 |
| 沙箱 | `NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=full`、`ProtectHome=true` |
| 可写路径 | `<AppDir>/data`（使用 `ReadWriteDirectories`，兼容 CentOS 7 的 systemd 219） |
| UMask | `0077` |

安装程序会：

1. 预检查安装目录（在初始化数据库和证书之前）：拒绝 `/home/**`、`/root/**`，拒绝应用目录、`data/`、`data/certs/`、`data/db/`、`data/media/`、`data/backups/`、`.env`、数据库文件、WAL/SHM/JOURNAL、证书、私钥和可执行文件的符号链接；可执行文件必须是普通文件且硬链接数为 1，并在这一步即设为 `root:root 0755`；`.env` 必须是普通文件，FIFO、设备文件等特殊文件会被拒绝；`data/` 必须与应用目录在同一本地文件系统，`data/` 本身及其下都不允许出现挂载点或 bind mount（需要独立数据盘时把整个应用目录放到该盘），安装前会读取 `/proc/self/mountinfo` 拒绝挂载，并检查数据目录不是 NFS/SMB/CIFS/SSHFS 等网络或 FUSE 文件系统；`chownTree` 递归拒绝 `data/` 内的符号链接、非普通文件和任何多硬链接文件，并在递归前再次检查挂载点；要求所有上级目录属于 `root:root` 且不允许组或其他用户写入，并先把应用目录设为 `root:root`。
2. 检查 root，并创建 `goweb` 系统组/用户（`nologin` 或 `/bin/false`，无家目录）。如果系统已有 `goweb` 账号，会检查其 Shell 是否为非登录 Shell、密码状态是否已锁定或无密码、主组是否为专用 `goweb` 组、是否加入其他附加组；普通登录账号、共享组或 `docker`/`sudo`/`wheel` 等附加组会被拒绝，不会静默复用。
3. 初始化数据库和证书；`database.Open()` 会在创建或修改数据目录前检查 `data/` 本身及嵌套挂载点，并拒绝网络文件系统；随后再次执行上述文件检查，避免 `chown`/`chmod` 跟随链接改到外部文件，也避免挂载点变化后写入外部卷。管理员账号只在证书和 Handler 初始化成功后才创建，避免失败时留下无人知道密码的管理员。
4. 创建并收紧 `data/`、`data/certs/`、`data/db/`、`data/media/`、`data/backups/`（`goweb:goweb`，0700）；每次创建后、改权限前都会再次确认 `data/` 本身不是挂载点，且其下没有嵌套挂载。
5. 把 `data/` 下已有文件（数据库、WAL、证书）改为 `goweb` 所有，文件 0600。
6. `.env` 设为 `root:goweb`、0640；二进制再次确认 `root:root`、0755；应用目录 `root:root`、0755。
7. 安装 unit 并启动；启动过程会等待端口真正监听成功，`service install/start/restart` 还会请求 `/readyz` 确认 HTTP 与数据库就绪。

> **首次部署请直接执行 `sudo ./server service install`**。不要先用普通用户运行 `./server` 生成 `.env` 和 `data/`，否则文件会属于该普通用户，严格的预检查会拒绝安装。若已经这样做了，先把整个应用目录移到 `/opt/goweb` 并删除旧的 `.env`、`data/` 后再安装。

### 常用操作

```bash
sudo /opt/goweb/server service status
sudo /opt/goweb/server service stop
sudo /opt/goweb/server service start
sudo /opt/goweb/server service restart
sudo /opt/goweb/server service uninstall
```

等价的 systemd 命令：

```bash
systemctl status goweb
systemctl restart goweb
journalctl -u goweb -f
```

### 日志

```bash
journalctl -u goweb -n 200 --no-pager
journalctl -u goweb -f
```

服务模式使用系统日志适配器，slog 输出进入 journal；同时写入 `<AppDir>/data/logs/app-YYYYMMDD.log`（按天分割，保留 180 天）。启动早期的错误在 `<AppDir>/data/service-error.log`。

### 卸载

```bash
sudo /opt/goweb/server service uninstall
```

保留 `.env`、`data/`、证书和 `goweb` 系统用户，方便重装。需要彻底清理时再手工删除目录和账号。

## 5. 升级

1. 停止服务。
2. 备份 `data/`。
3. 用新二进制替换旧文件（保持路径不变）。
4. 启动服务。数据库迁移在启动时由 Goose 自动执行。

```powershell
.\server.exe service stop
Copy-Item .\server-new.exe .\server.exe -Force
.\server.exe service start
```

Linux 同理。**不要**在服务运行时直接覆盖二进制；Windows 会因文件占用失败，Linux 可能替换成功但进程仍跑旧代码。

如果更换了二进制路径，需要 `service uninstall` 后重新 `service install`，因为服务配置里保存了可执行文件路径。

## 6. 重置管理员

不需要停止服务；`reset-admin` 只写数据库，不启动 TLS/HTTP。Windows 直接在管理员终端执行：

```powershell
.\server.exe reset-admin
```

Linux 建议用服务账号执行，避免 root 改动 WAL/SHM 文件属主：

```bash
sudo -u goweb /opt/goweb/server reset-admin
```

只生成随机临时密码（只在命令输出中显示一次），旧会话全部失效，下次登录强制改密；不支持自定义密码参数，避免固定密码进入命令历史。非超级管理员账号会被拒绝。

## 7. 故障排查

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `服务已经安装` | 同名服务存在 | 先 `service uninstall`，或 `service status` 确认 |
| Windows `Access is denied` | 没用管理员终端 | 以管理员身份打开 PowerShell |
| Linux `需要 root 权限` | 没用 sudo | `sudo ./server service install` |
| 安装成功但启动失败 | 端口占用、目录权限、数据库为空 | 看事件日志/journal；先前台运行一次定位 |
| `1115 A system shutdown is in progress` | Windows SCM 处于异常/关机状态，`sc create` 本身也会失败 | 重启 Windows 后重试；这不是应用目录或账号配置错误 |
| 服务启动后立即停止 | `data/` 为空且服务模式拒绝自动初始化 | 先运行一次 `server` 或重新 `service install` |
| 服务启动后立即停止，`service-error.log` 报 `Access is denied` | `data/` 或证书文件 DACL 为空，LocalService 读不到 | 重新 `service install` 触发 ACL 修复；不要手工清空 `data/` 的继承 |
| Linux 服务读不到私钥 | 旧安装或手工拷贝导致属主不对 | 重新 `service install`，或把 `data/` 全部 chown 给 `goweb` |
| Windows 服务读不到数据库 | `data/` ACL 没有 LocalService 修改权限 | 重新 `service install`，或检查 `icacls data` |
| 修改 `.env` 不生效 | 没重启服务 | `service restart` |
| `.env` 丢失或损坏，服务无法启动 | 启动/重启要读取 `ADDR`/`TLS_MODE` | `service status`、`service stop`、`service uninstall` 仍可执行；恢复 `.env` 后再 `service start` |
| 卸载后数据不见了 | 正常卸载不会删数据；检查是否手工删了目录 | 从备份恢复 `data/` |
