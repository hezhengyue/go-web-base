# 数据库迁移边界与旧库接管 API 缺口（v0.2.0）

本文是 Base 数据库迁移所有权、执行边界和旧库接管的唯一权威说明。其他文档只引用本文，不重复维护规则。

## 1. 结论

- **Base 核心迁移由 Base 独占维护**：核心表、核心迁移 SQL 和 `goose_db_version` 都归 Base 所有；归属按模块、表所有权和启动执行入口判定，不按迁移文件编号范围判定。
- **业务模块只拥有自己的业务表和 `goose_<name>_db_version`**：业务迁移由 `database.Migration{Name, FS, Dir}` 声明，通过 `baseapp.Module.Migrations` 注册，只能创建/修改自己的业务表。
- **业务项目不得修改或删除 Base 的 `goose_db_version` 记录**，不得通过删除迁移版本记录解决迁移冲突，也不得直接写入或修改 Base 的 `roles`、`role_permissions`、`user_roles` 等核心表来迁移权限。
- **v0.2.0 不提供旧数据库的 Legacy Migration / Database Adoption 公共 API**：当前不支持下游项目自行接管或修改 Base 核心迁移历史。`database.LegacyDatabaseFiles` 只检测旧版 `data/goweb.db` 布局并拒绝启动，不是接管 API。

## 2. 当前代码实际行为（已实现并测试）

| 能力 | 公开入口 | 实际行为 | 测试 |
| --- | --- | --- | --- |
| Base 核心迁移 | `database.Migrate(db)`；通常由 `baseapp.Open` 调用 | 使用内嵌的 Base 核心迁移集执行 goose 迁移并生成/维护 `goose_db_version`；当前 Base 代码包含 `db/migrations/00001_init.sql` 至 `00008_task_center_client_ip.sql`。 | `platform/database/migrate_test.go`、`internal/app` 集成测试 |
| 业务模块迁移 | `database.MigrateModule(db, migration)`；由 `baseapp.Module.Migrations` 注册 | 每个 `Name` 使用独立版本表 `goose_<name>_db_version`，并设置 `WithDisableGlobalRegistry(true)`，不写 Base 的 `goose_db_version`。 | `TestMigrateAllIsolatesBusinessVersionTableAndIsIdempotent` |
| 统一执行入口 | `database.MigrateAll(db, modules)`；`baseapp.Open` 自动调用 | 先校验业务迁移集（名称合法性、重复注册），再执行 Base 核心迁移，最后按模块注册顺序执行各业务迁移。 | `TestMigrateAllRejectsDuplicateModulesBeforeCoreMigration`、`TestMigrateAllIsolatesBusinessVersionTableAndIsIdempotent` |
| 旧布局检测 | `database.LegacyDatabaseFiles(dataRoot)` | 检测旧版 `data/goweb.db` 等布局，启动时给出路径并拒绝继续；不搬迁、不改写、不接管迁移历史。 | `platform/database/layout_test.go` |

### 2.1 表与迁移历史所有权

| 所有权 | 表/文件 | 说明 |
| --- | --- | --- |
| Base 核心 | 核心表：`users`、`roles`、`role_permissions`、`user_roles`、`sessions`、`audit_logs`、`app_settings`、`task_center_tasks`、`task_center_events` 等 Base 自有表 | 由 Base 核心迁移创建和维护；`task_center_tasks` / `task_center_events` 属于 Base 核心表，对应 `db/migrations/00007_task_center.sql`、`00008_task_center_client_ip.sql`。 |
| Base 核心 | `goose_db_version` | Base 核心迁移历史。业务项目不得手工增删改记录，也不得用它记录业务迁移版本。 |
| 业务模块 | 业务表，建议使用模块前缀（例如 `demoapp_devices`） | 只由该业务模块的迁移创建和修改。 |
| 业务模块 | `goose_<module>_db_version`（例如 `goose_demoapp_db_version`） | 业务迁移历史，由 `database.MigrateModule` 管理。 |

### 2.2 下游项目必须遵守

1. 只通过 `baseapp.Open` 或 `database.MigrateAll` 触发迁移，不自行启动另一套针对 Base 核心表的迁移器。
2. 业务迁移不得 `CREATE/ALTER/DROP` Base 核心表，也不要把 Base 核心表当作业务迁移的版本表。
3. 业务表不要用外键直接引用 `users` 等核心表；保存操作者 ID/名称快照，避免 Base 删除用户时被阻塞。
4. 业务权限通过 `baseapp.Module.Permissions` 注册；权限和角色分配通过 Base 提供的角色/用户管理页面或服务完成，**不得通过业务迁移直接写入 Base 的 `role_permissions` 等表**。
5. 业务迁移与 Base 核心迁移的冲突不能靠删除 `goose_db_version` 或 `goose_<module>_db_version` 中的记录来“修复”。应修正业务迁移本身，或升级到 Base 正式发布并提供迁移方案的版本。

### 2.3 事务、重复执行与失败恢复边界

- `Migrate` / `MigrateModule` 基于 goose 版本表：已经记录的版本会跳过，重复启动不会重复执行已成功版本。
- `MigrateAll` 执行前的校验发生在 Base 核心迁移之前；但整个启动迁移**不是跨模块的单一事务**。
- 某个业务迁移失败时，之前已经完成的 Base 核心迁移或其他模块迁移不会自动回滚；修正 SQL 后重新启动，未完成的版本会继续执行。升级前应备份数据库。
- 当前没有“把旧数据库的 Base 核心迁移历史整体接管/改写”的公开 API，也没有与此相关的失败恢复 API。

## 3. 旧数据库接管 API 缺口报告（v0.2.0）

### 3.1 检查结论

| 检查项 | v0.2.0 结论 |
| --- | --- |
| 是否存在公开的 Legacy Migration / Database Adoption API | **否**。`platform/database` 没有导出接管旧数据库核心迁移历史的函数、类型或选项。 |
| 准确导出名称和参数 | **不存在**，不得在文档或业务代码中引用或假设。 |
| 是否经过事务保护 | 不适用（无此 API）。 |
| 是否支持重复执行 | 不适用（无此 API）。 |
| 是否有失败恢复机制 | 不适用（无此 API）。 |
| 是否有对应测试 | 不适用（无此 API）；现有 `platform/database/layout_test.go` 只测试旧布局拒绝启动。 |
| 是否允许下游业务项目直接修改 Base 核心迁移记录 | **不允许**。直接改 `goose_db_version` 或 Base 核心表没有公开契约、没有兼容性保证，可能造成启动迁移跳过或结构不一致。 |

`database.LegacyDatabaseFiles(dataRoot string) ([]string, error)` 只返回旧布局文件列表（如旧 `data/goweb.db`），用于拒绝启动并提示人工处理；它不识别旧数据库里的 Base 版本，也不会写入迁移历史。

### 3.2 当前正确做法

- 新项目：使用 Base `v0.2.0` 创建新库，由 Base 核心迁移建立核心表，业务模块只管理自己的表与 `goose_<module>_db_version`。
- 已有业务库：可以保留业务表结构，把 Base 作为基础平台重新接入；业务数据搬迁由业务项目自行设计和验证，但**不要**把旧库中的 Base 版本记录直接抄入或删除。
- 旧数据库需要由 Base 接管核心迁移历史时：当前不支持；等待 Base 在后续版本发布正式的接管 API、明确支持矩阵和验收测试后再实施。

### 3.3 建议后续版本提供的 Base 管理接管 API（未实现，规划中）

> 以下仅是设计建议，版本尚未实现、未导出、没有可调用示例；下游项目不得在 v0.2.0 中依赖。

建议由 Base 在 `platform/database` 提供 Base 自己管理的接管能力（示意名称：`AdoptLegacyCore`），输入显式的旧库识别信息和迁移计划，由 Base 校验并写入 Base 核心迁移历史。设计最低要求：

1. **显式计划与 fail-closed**：只接受受支持的旧版本身份/版本清单；遇到未知表、未知列、重复版本、部分已应用或与目标 Base 结构不一致时拒绝执行并给出可操作报告，不猜测、不自动改业务表。
2. **事务与锁**：接管写操作必须在同一个数据库事务内完成（或提供等价的原子失败语义）；执行期间持有进程级/数据库写锁，拒绝并发迁移；要求服务已停止并先完成数据库备份。
3. **可重复执行**：已成功接管的数据库再次执行应返回“已接管/无变化”报告，不重复写版本、不破坏数据。
4. **失败恢复**：任何校验或写库失败时回滚，旧库保持调用前状态；返回检测到的版本、表结构和失败原因，不静默清理旧记录。
5. **边界清晰**：只负责 Base 核心表的迁移历史接管与核心结构校验；业务表及业务数据迁移仍由业务项目自己的迁移负责。
6. **测试与发布**：必须提供自动化测试覆盖成功接管、重复调用幂等、冲突/未知结构拒绝、事务失败回滚、并发锁和接管后 `MigrateAll` 正常升级；随正式版本发布并更新 `CHANGELOG.md`、`BASE_COMPATIBILITY.md` 和 `docs/upgrading.md` 后才算可用。

在此之前，v0.2.0 的正式能力边界就是：**Base 核心迁移由 Base 独占管理；业务迁移独立版本表；无旧库核心迁移接管 API。**