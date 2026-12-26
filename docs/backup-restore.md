# 备份恢复步骤

备份 ZIP 的顶层结构是：

```
manifest.json
db/goweb.db
media/...
certs/...
```

不是 `data/db/`、`data/media/`。恢复只能停服务后手工做，不要直接在运行中的服务上覆盖文件。

1. 停止服务：Windows 服务管理器，或 Linux `systemctl stop goweb`（`goweb` 是 Base 默认服务名；业务项目使用 `baseapp.ServiceMetadata` 派生的服务名，例如 `systemctl stop <meta.Name>`）。
2. 把当前整个 `data/` 复制到应用目录外，保留回滚副本。
3. 整体移走或删除旧的 `data/db/`，不要只覆盖 `goweb.db`。SQLite 的 `goweb.db-wal`、`goweb.db-shm`、`goweb.db-journal` 必须一起清理；残留的 WAL 可能把旧事务带回新库。
4. 解压 ZIP 到临时目录。复制前先把现有的 `data/db/`、`data/media/`、`data/certs/` 整体移走（至少必须移走 `data/db/` 并清理伴生文件），再把 ZIP 中的 `db/`、`media/`、`certs/` 复制到 `<AppDir>/data/` 下；`manifest.json` 只用于识别备份，可忽略。整体替换而不是覆盖同名文件，避免旧媒体或旧证书残留。
5. 检查目录权限：Windows 服务账号是 `NT AUTHORITY\LocalService`，Linux 默认账号是 `goweb`（业务项目为 `meta.LinuxUser`）；`data/` 及其子目录必须可写。重新安装服务时运行 `server service install` 会补齐 ACL/owner，但恢复后仍应确认。
6. 确认 `.env` 的 `APP_ENV`、`ADDR`、`TLS_MODE` 与当前环境一致；证书路径和域名不匹配时先修配置再启动。
7. 启动服务，验证管理员登录、站点 Logo/favicon、业务上传的媒体文件等能正常显示，TLS 证书链正确。
8. 如需回滚，停服务后把第 2 步保存的 `data/` 放回。

注意：备份是单机单实例场景，`data/` 不要放在 NFS/SMB 或多实例共享目录。备份创建时数据库快照和媒体集合在同一把媒体协调锁内完成；媒体文件按“写新文件 → 更新数据库 → 删除旧文件”的顺序更新，不要在业务模块里原地改写已有图片或照片。

每次备份都是完整快照，不会覆盖或自动清理旧备份；备份数量越多占用空间越大。备份里包含完整的 SQLite 数据库（含审计日志、任务历史等），所以即使业务数据没变，后续备份的文件大小也可能略微增加；请按需在备份列表删除旧备份（支持勾选多个备份批量删除，每个文件单独写审计）。
