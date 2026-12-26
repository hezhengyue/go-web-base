# 变更记录

## 未发布

- v0.2.0 发布后文档审计与外部接入边界完善（不修改已发布的 API、数据库结构、任务/权限语义与 v0.2.0 Tag）：
  - 新增 `docs/database-migrations.md`：以模块、表所有权和启动入口（`baseapp.Open` → `database.MigrateAll`）明确 Base 核心迁移与业务迁移边界；明确 `goose_db_version` 归 Base、业务使用 `goose_<name>_db_version`、不得删除迁移记录或直接写 `role_permissions`；记录 v0.2.0 不提供旧数据库 Legacy Migration / Database Adoption 公开 API（`LegacyDatabaseFiles` 只检测旧布局），并给出后续版本由 Base 管理的接管 API 设计建议与验收要求。
  - 修正 `BASE_COMPATIBILITY.md`：核心迁移说明从过期的 `00001–00007` 改为当前实际 `00001`–`00008` 并按所有权判定；补充不修改 `goose_db_version`、无旧库接管 API 与接入检查表；`docs/api.md` 修正 `platform/backup` “不提供自动恢复”，补充 `database`/`taskcenter` 边界引用。
  - 重写 `docs/task-center.md` 为当前实际语义：补齐 `Options`/公开错误变量（含真实存在的 `ErrCancelledByUser`）、状态机、`cancelled`/`interrupted`/`failed` 边界、执行体返回 `nil` 按 `succeeded` 落盘、取消幂等与归属、`tasks:read`/`tasks:write`/超级管理员只读边界、非调度器与非业务双向同步定位、迁移所有权；移除过时的测试包数与阶段记录。
  - 同步 `docs/development.md`、`docs/integration.md`、`docs/upgrading.md`、`docs/backup-restore.md`、`CONFIG.md`、`README.md`、`AGENTS.md`、`webui/docs/README.md`：修正任务中心提交/取消细节、系统服务预检参数、固定参数与后台设置的说明矛盾、Playwright 用例总数（32 条）与文件清单、文档索引；记录 `v0.2.0` 正式外部消费验证结果与 Go 代理网络参数提示。
  - 文档代码示例通过独立临时模块（本地 `replace`）编译验证；实际执行 `go vet ./...`、`go test ./... -count=1`（52 个包，无失败）、生成物哈希校验（44 个文件一致）、`make check-release`、`make test-external`、Playwright 32/32、`make verify-external-release VERSION=v0.2.0`（WSL Go，使用 `GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn` 时通过；默认代理本机 TLS 超时）以及 GitHub Actions `external-consumer` 工作流手动触发（基于 `9ef5a2d`，结论 `success`）。

## 2026-12-26 · v0.2.0

- 即时搜索无匹配提示无障碍收尾：动态生成的紧凑 `EmptyState` 提示区域增加 `role="status"` 与 `aria-live="polite"`（图标保持 `aria-hidden="true"`），Playwright 增加对应无障碍属性断言；文档明确动态空状态类名/结构/文案与公共 `EmptyState` 的同步约束。视觉样式未改动。
- 阶段 4 UI 收尾与回归补强：
  - 即时搜索零匹配统一状态：`list-filter.js` 在 `data-ui-list-search` 表格零匹配时插入公共紧凑 `EmptyState` 行（“没有找到匹配的数据 / 请检查搜索内容，或清空搜索条件。”，`colspan` 取自表头列数），清空输入恢复行并同步批量全选/已选数量/提交按钮；文档明确即时过滤仅作用于当前页已加载行，Enter/提交筛选表单才执行服务端查询；列表卡片空行悬停背景保持透明。
  - `.page-mid` 规范与实现对齐：`ui-standards.md` 说明 `Shell.main.wrap` 负责全站宽度，`.page-mid` 仅 `width:100%; margin:0 auto`，表单/详情/导入进度页使用，列表页可直接挂载工具栏与列表卡片；标准列表示例移除多余 `.page-mid` 包装，Base 列表页不强制补 DOM 包装。
  - 导入进度页浏览器与组件覆盖：新增 `ImportJob` 组件测试（运行中/完成态、取消入口与 `tasks:write` 权限、`FormFooter` 与链接）；`tests/uitestserver` 增加仅 `users:read/users:write` 的测试账号与运行中导入任务，新增真实浏览器用例覆盖 390/375/320px 吸底、按钮排列、长页面不遮挡、再导入/返回链接及无权限时隐藏取消表单。
  - 弹窗失败路径与注释修正：新增重置密码（弱密码 422）与修改角色（不存在的角色 422）失败用例，验证只替换 `#form-errors`、弹窗保持打开、输入/选择保留且取消可关闭，随后成功提交不受影响；修正 `ResetPasswordDialog` 过时 `#dialog-errors` 注释。
  - Playwright 用例总数 32 条（Preview 23 + 真实 Base 9）。
- 阶段 4 真实业务页面 UI 标准化整改：
  - 角色管理：列表移除旧 `.actions` 包装；新建/编辑页改为 `PageHeader` + 卡片外 `FormFooter`、`FormSection`（基本信息/模块权限）+ `FormField` + `.ui-form-grid`，不可修改的角色名称改为 disabled 输入并在 `Hint` 说明原因；权限矩阵继续使用 `DataTable`（`ColumnCount:4`）并补齐 `data-ui-row`；删除表单保留在保存栏前且系统角色保持只读无删除入口。
  - 用户管理：新建/编辑资料/分配角色/重置密码页面迁移到 `.page-mid` + `FormSection` + `FormField` + `.ui-form-grid`，保留字段 `name`/`id`、校验、CSRF、HTMX 与权限显示；重置密码与修改角色弹窗迁移到 `DialogProps.Actions` + `FormLayout` + `FormField`，删除 Body 内 `.modal-acts` 与旧 `#dialog-errors`，统一使用 `#form-errors`；用户列表补 `data-ui-list-search="users"` 与 `data-ui-filter-text`。
  - 任务中心：修复 `FilterBar.Left` 内重复嵌套 `.ui-toolbar-left`；列表行补 `data-ui-row` 与筛选文本并接入即时搜索；详情信息卡补“基本信息”标题，事件卡空状态改用 `EmptyState{Compact:true}`，长结果/取消原因/事件说明加 `.detail` 换行约束，保持信息表贴齐卡片的设计。
  - 个人中心、审计日志与导入进度：个人中心修改密码字段迁移到 `FormField`；审计列表补 `data-ui-list-search="audit-logs"` 与 `data-ui-filter-text`；导入进度页改用 `.page-mid` + 卡片外 `FormFooter`（“再导入一个文件”为 Extra，“返回用户列表”为取消操作），移除旧 `.narrow-lg` 与底部文本链接。
  - 新增真实业务页面 Go 结构测试与 4 条真实 Base Playwright 用例（角色、用户表单与弹窗、任务中心、个人中心/审计），`tests/uitestserver` 补测试角色/用户/任务种子；`ui-standards.md` 更新 `.narrow`/弹窗兼容说明并登记“表单内嵌权限矩阵”例外；`README.md` 同步浏览器用例清单（共 30 条）。
- 卡片圆角统一：普通 `.ui-card` 与 `.ui-card.ui-list-card` 共用卡片专用变量 `--card-radius`（桌面 `9px`、`<=760px` 为 `10px`），不改全局 `--radius`，边框、阴影、背景与间距保持不变。
- Shell 短页面多余滚动修复：`body` 增加 `display:flow-root` 阻止 `.wrap` 顶部外边距与 `min-height:100vh` 发生 margin collapse，短页面不再额外产生 56px 文档高度；固定顶栏与 FormFooter sticky 行为不变。
- 标准弹窗示例改用公共 `FormField`，并为 `Dialog`（`Title` 非空时）与 `confirm.js` 确认弹窗补充 `aria-labelledby` 标题关联；新增键盘焦点与 Escape 关闭浏览器用例。
- 备份页统一公共 UI：顶部「立即备份」继续直接放在页面上，改用 `.ui-toolbar/.ui-toolbar-left` 布局；空列表在 `DataTable` 内使用 `EmptyState{Compact:true}`；行内下载/删除改为 `.ui-link-btn`/`.ui-link-btn--danger`，保留 `DataTable`、`ListFooter` 批量操作/分页与删除确认，不改业务逻辑、路由权限与数据结构。
- 删除 `body:has(.ui-list-footer) .wrap.wrap` 额外 48px 底部内边距覆盖并修正注释：`ListFooter` 是卡片内静态布局，移动端列表页 `.wrap` 底部留白与普通页面一致（28px）。
- `ui-standards.md` 补充按钮尺寸等级（普通 36px、工具栏 32px、批量 30px、表单底部 38px、行内链接按钮随文本行高）与弹窗无障碍说明；修正表头颜色描述为浅蓝表头。
- GitHub Actions `ui-test` 补充 Playwright 失败截图/报告 artifact 上传；Playwright 配置改为自动启动 Preview 与真实 Base 测试服务（`tests/uitestserver`），默认使用自带 Chromium，新增备份页、系统设置冻结回归、ListFooter/Shell 滚动与无障碍/圆角浏览器用例（共 26 条）。
- 权限收敛：角色与权限模块、系统备份模块仅超级管理员可访问，不进入可分配权限目录；普通账号仍通过 `users:write` 分配已有且不高于自身的角色。
- 备份页「立即备份」按钮直接放在页面上（去掉外层卡片背景）；备份仍仅超级管理员可查看、下载、创建和删除。
- 任务中心新增「任务中心」模块权限（`tasks:read` 查看、`tasks:write` 取消自己的任务）；普通用户只能查看自己的任务，超级管理员默认查看全部任务，并支持「全部任务 / 我的任务 / 按操作者 / 按任务状态 / 按任务类型」筛选。
- 超级管理员可只读查看他人任务详情、状态与事件，但不能取消或删除他人任务；任务详情和列表按任务所有权决定是否显示取消按钮。
- 任务中心移除工具栏显示列右侧的「重置」按钮与「仅显示当前账号的任务」提示；新增「操作者」「来源 IP」列、显示列开关与详情展示，新增迁移 `00008_task_center_client_ip.sql` 记录任务提交来源 IP。
- 移除任务中心页面的人工物理删除入口，任务记录由系统设置「任务历史保留天数」自动清理（默认 30 天，范围 1–3650 天，启动时与每 24 小时读设置清理）；用户导入与备份进度页仅在具备 `tasks:write` 时显示请求取消入口。
- 系统设置新增「任务中心」分组与「任务历史保留天数」（默认 30 天，范围 1–3650 天；每天清理并写一条系统审计），并新增 `taskcenter.Manager.PurgeBefore` 供应用按设置截止时间清理终态任务。
- 列表页卡片视觉统一：列表卡片恢复与普通卡片一致的圆角、边框和轻阴影并裁切表格；表头改为浅蓝底、轻分隔线，行悬停与选中态使用更柔和的浅蓝。
- UI 细节修正：任务详情信息表去掉卡片顶部白色空带，阶段事件卡片增加规范标题栏与数量标签；系统设置宽度与其它后台页面一致铺满；列表工具栏去掉横向内边距，新建/筛选等操作与下方卡片左右对齐。
- 备份列表新增多选框与底部批量删除栏（每文件分别写审计）；任务详情去掉重复的页头任务标题和底部「返回任务中心」文字，改用吸底操作栏中的「返回列表」按钮。
- 任务详情吸底操作栏补齐左侧说明文字并通过 `margin-left:auto` 将「返回列表」固定在右侧；手动创建备份的审计记录补齐来源 IP、User-Agent 与请求 ID，与任务中心记录的来源 IP 保持一致。
- `webui/preview` 新增 FormFooter 标准验证页 `/standards/form?variant=short|long` 与浏览器用例，验证卡片外保存栏长短表单流内/吸底、1440/1024/390/375/320px 响应式、末尾不遮挡及外部表单提交关联。
- 新增根目录 `AGENTS.md` 强制开发规则与 `webui/docs/ui-standards.md` 唯一 UI 设计规范，明确列表工具栏按需使用 `FilterBar`、弹窗统一 `DialogProps.Actions` + `form` 属性、FormFooter 方式 B 与系统设置冻结例外。
- `webui/preview` 新增标准列表页 `/standards/list`、标准详情页 `/standards/detail`、标准弹窗页 `/standards/dialog` 及 4 条 Playwright 用例（共 20 条）；修复 `webui/docs/README.md` 中 `FormFooter`、`DataTable.ColumnCount`、分页、`popover.js` 与兼容组件定位的文档冲突，补齐 `ui-standards.md` 引用。
- `examples/externalapp` 改用公共组件实现标准列表页与标准表单页（`/admin/devices`、`/admin/devices/sync`），保持独立 Go Module 且不导入 Base `internal`。

## 2026-12-25 · v0.1.1

- 修复外部业务模块注册非法或冲突路由 pattern 时启动 panic，改为返回启动错误并回滚注册表。
- 业务迁移在核心迁移之前完成预校验并检测去空白后的重复模块名，补充迁移隔离、幂等和重复检测测试。
- 强化 `examples/externalapp` smoke test：验证业务设置项可通过 Base 设置页保存并立即生效。
- 新增 MIT `LICENSE`。
- 修正 `webui/preview/e2e/preview.spec.js` 响应式测试的表格滚动容器断言，并在 GitHub Actions 增加 `ui-test` job（Chromium）。
- 更新版本状态、API 与 UI 文档说明。

---

## 2026-12-25 · 公共基础平台化改造（v0.1.0）

### 新增

- 模块路径正式改为 `github.com/hezhengyue/go-web-base`，全仓导入同步更新。
- 新增 `platform/baseapp` 公共初始化入口：`Open(cfg, Options)`、模块注册（权限/菜单/路由/设置/迁移/审计 detail 字段）、请求上下文 `FromContext`、`Runtime` 共享服务访问、`ServiceMetadata` 独立服务身份派生。
- 新增 `platform/database.Migration`、`MigrateModule`、`MigrateAll`：Base 核心迁移与业务模块迁移分表版本跟踪（`goose_<name>_db_version`），业务模块迁移按注册顺序统一调度。
- 新增业务路由统一挂载：业务路由与 Base 核心路由共用鉴权/权限/CSRF/安全中间件链，并在启动期做 fail-closed 校验。
- 新增业务菜单注册与权限过滤、业务设置项注册与设置页自动渲染、审计 detail 扩展字段白名单注册。
- 新增 `docs/integration.md`、`docs/api.md`、`docs/upgrading.md`、`.github/workflows/ci.yml`。
- 新增独立 Go Module 示例 `examples/externalapp`：不导入 Base `internal`，验证核心页面、业务菜单/路由/权限、迁移、设置、任务中心、审计与独立构建。
- 新增 `baseapp` 注册冲突/元数据单元测试。

### 变更

- 原 `internal/platform/*` 公共包迁移至 `platform/*`，原 `internal/config` 迁移至 `platform/config`。
- 原 `internal/web/*` 通用 Web 包迁移至 `platform/web/*`。
- `pkg/taskcenter` 迁移至 `platform/taskcenter`，不再保留双路径。
- `platform/audit.New/NewTx`、`platform/session.New/WithTx`、`platform/settings.New/EnsureDefaults/Update/ResetDefaults` 改为 `*sql.DB`/`*sql.Tx` 公开参数，导出签名不再暴露 `internal/store` 类型。
- `platform/rbac` 由写死目录改为 Base 内置目录 + 业务模块启动期注册；角色页与超管有效权限自动包含业务权限。
- `platform/settings`、`platform/web/appnav`、`platform/security` 支持启动期注册业务设置、菜单与审计 detail 字段；重复冲突 fail-closed。
- `platform/service` 服务名称、显示名、描述、Linux 服务账号改为 `Metadata` 参数化，新增 `OSConfigFor`、`PrepareFor`、`AfterInstallFor`、`DisableAutoStartFor`、`RollbackInstallFor`、`NewProgramWith`；原有 `goweb` 默认接口保留。
- `platform/baseapp.Open` 将 `DisplayName` 作为首次初始化站点名默认值，不覆盖已有配置。
- `cmd/server` 与 Base 原有独立运行方式、核心页面和既有功能保持兼容。

### 修复/说明

- 修复外部项目无法引用 Base 的模块路径占位问题。
- `BASE_COMPATIBILITY.md` 更新为“独立 Git + 正式 Go Module 版本引用”契约，移除整目录同步旧说明。
- 既有 `webui/preview/e2e/preview.spec.js` 未提交改动保持原样，不纳入本次改造提交。

### 发布前验收修复（包含在 v0.1.0）

- 修复 Linux CI `make check-generated` 失败：`.gitattributes` 固定 `*.templ`、`*_templ.go`（及 `*.sh`）为 LF，并重新生成含跨行注释的两个 templ 输出，避免 Windows CRLF 源文件造成生成物哈希跨平台漂移。
- 修复 `vulncheck` CI 失败：GitHub Actions 改用 `go 1.26.x` 最新补丁版本（`check-latest: true`）而非 `go.mod` 中的 `1.26.0`，消除 Go 标准库已知漏洞告警。
- 修正 README、BASE_COMPATIBILITY、integration、upgrading、task-center、development、import-export、csv-schema、webui 文档中的旧包路径、占位模块路径与“私有仓库”过期说明；正式版本号使用实际 Tag 或 `vX.Y.Z` 占位。
- 扩展外部模块端到端测试：验证安全响应头、缺失 CSRF 拒绝、系统备份创建与落盘、退出后会话失效，以及 `Runtime.Close()` 释放数据库。
- 新增 `scripts/verify-external-version.sh`、`make verify-external-release VERSION=...` 和 `external-consumer` 手动/Release 工作流，用于 Base 正式发布后在不使用本地 `replace` 的情况下验证正式版本消费。

### v0.1.0 后验收收尾（包含在 v0.1.1）

- 业务路由注册将 `http.ServeMux.Handle` 对非法或冲突 pattern 的 panic 转为启动错误，避免外部模块路由配置错误导致进程崩溃。
- 业务迁移在核心迁移之前完成校验并检测去空白后的重复模块名，避免无效注册留下已升级的核心库。
- 强化 `examples/externalapp` smoke test：验证业务设置项可通过 Base 设置页保存并立即生效。
- 新增 MIT `LICENSE`。
- 修正响应式预览测试的表格滚动容器断言，并在 GitHub Actions 增加 `ui-test` job。
- 修正发布状态与 API 文档中的过期表述、旧包路径和 UI 用例数量；补充外部模块与文档说明。
- `.gitignore` 增加本地 `.env.*`（保留 `.env.example`）和 `node_modules/` 忽略项。

---

## 2026-12-25 · 通用任务执行中心（任务中心）

### 新增

- `pkg/taskcenter`：跨项目复用的任务执行中心公共 API，只依赖 Go 标准库。
  - 状态机：`queued`、`running`、`succeeded`、`failed`、`cancel_requested`、`cancelled`、`interrupted`；终态不可被后续进度/统计覆盖。
  - 持久化：任务主记录与阶段事件；应用自己的 Goose migration `db/migrations/00007_task_center.sql` 建表，包内不自动建表。
  - 取消：用户取消把 `ErrCancelledByUser` 传入真实 worker Context；服务停止由 worker Context 取消并落 `interrupted`；进程重启时遗留活动任务统一标记 `interrupted`，不自动续跑。
  - 事件/错误上限：单任务最多保留 200 条事件、100 条错误明细；错误消息 1024 字符、事件消息 512 字符、阶段名 64 字符；终态任务保留 30 天后由 `PurgeExpired` 清理。
  - 删除终态任务时显式级联清理事件；活动任务拒绝删除。
  - `TaskSnapshot` 原有六字段 `status/total/done/stats/errors/error_total` 完全兼容，扩展字段向后兼容。
- `internal/tasksview`：任务中心页面与接口（`/admin/tasks` 列表/详情/状态/事件/取消/删除），只允许查看和操作当前登录用户自己的任务。
- 导航新增「任务中心」入口。
- `tests/task_center_test.go`：任务中心路由的归属隔离、筛选分页、事件、级联删除、CSRF 与安全跳转测试。

### 变更

- 用户 CSV 导入迁移到 `pkg/taskcenter`：保留原任务所有权、幂等键（`import:<token>`）、并发上限、部分失败语义与后台 worker 生命周期；重启后任务不再依赖内存。
- 系统备份迁移到 `pkg/taskcenter`：保留单任务互斥、审计语义（备份成功后审计失败只记警告）、下载与删除行为。
- `webui` 的 `TaskSnapshot` / `TaskProgress` / `task-progress.js` 支持新增状态、取消入口与终态刷新；旧六字段调用方无需改动。
- `internal/web/taskview` 适配器改为从 `taskcenter.Snapshot` 转换。
- 原有 `internal/platform/jobs` 保留为旧轻量任务包（仅历史测试引用），新业务任务统一使用 `pkg/taskcenter`。

### 文档

- 新增 `docs/task-center.md`：公共 API、状态机、接入方式、测试记录与已知限制。
- 新增 `BASE_COMPATIBILITY.md` 示例：下游项目兼容契约、版本引用策略与业务项目同步清单。
- 更新 `README.md`、`docs/development.md`、`docs/import-export.md` 与 `webui/docs/README.md` 中的任务说明。