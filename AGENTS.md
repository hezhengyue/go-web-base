# AGENTS.md — go-web-base 强制开发规则

本文件是给所有 AI 助手与开发者的**强制开发规则**，不是项目介绍。任何页面、组件、公共 CSS/JavaScript、预览示例或外部接入示例的新增与修改，都必须先阅读并遵守本规则。

## 1. 必须阅读的顺序

在修改任何 UI 相关文件前，按顺序阅读：

1. `AGENTS.md`（本文件：强制流程与禁止事项）
2. `webui/docs/ui-standards.md`（唯一的 UI 设计规范与页面模板）
3. `webui/docs/README.md`（公共组件的 Props、调用方法与兼容说明）
4. `webui/components/types.go` 与对应 `.templ`（确认现有组件真实能力）
5. `webui/preview/` 中同类型标准页面及其测试（把运行中的标准页作为实现基准）

`AGENTS.md` 只规定必须怎么做；页面应该长什么样以 `webui/docs/ui-standards.md` 为准；组件怎么调用以 `webui/docs/README.md` 为准。三者冲突时先修正文档冲突，不得自行选择更宽松的写法。

## 2. 页面开发强制流程

1. **判断页面类型**：列表、新建/编辑表单、详情、弹窗、导入/导出、系统设置，或明确例外页面。
2. **阅读对应标准**：在 `ui-standards.md` 找到该页面类型的结构、组件组合、按钮级别、响应式与例外规则。
3. **优先检查公共组件**：先查看 `webui/components/` 是否已有组件或可通过 Props/插槽组合实现；同时查看 `webui/preview/` 中同类型标准页面。
4. **优先复用**：禁止重新实现公共组件已提供的表格、分页、批量选择、筛选栏、弹窗、Toast、任务进度、导入导出、表单布局与保存栏。
5. **只写业务部分**：Base 规定“怎么展示”，业务项目只提供“展示什么”（字段、数据、权限、业务动作）。
6. **开发前/后检查示例**：修改公共规范或公共 UI 时，必须同步 `webui/preview/` 可运行示例与测试。
7. **完成前执行验证**：至少执行第 5 节列出的命令；涉及外部模块时执行 `make test-external`。
8. **报告结果**：列出改动文件、测试结果、已知例外与未验证项；不得把未运行的检查写成通过。

## 3. 页面与组件硬性规则

### 3.1 总体与资源

- 所有页面必须通过 `webui/layouts.Shell` 输出；Base 自身页面必须通过 `platform/web/applayout.Page` 适配。禁止另写第二套 HTML 骨架。
- 公共 CSS/JavaScript 由 Shell 自动加载（`webui/static`）。禁止在业务模板写内联 `<style>`、复制公共 CSS/JS、引用独立颜色值或引入新前端框架。
- 项目专属资源只能放在项目自己的 `/app-static/`，通过 `ShellProps.ExtraStyles` / `ExtraScripts` 加载，并需有明确业务理由。
- 禁止在业务项目中复制 `webui` 的 CSS、JavaScript、templ 或 Go 组件。
- 外部业务项目只能导入 `github.com/hezhengyue/go-web-base` 的公开包（如 `webui/components`、`webui/layouts`、`platform/baseapp`、`platform/web/applayout`），**不得导入 Base 的 `internal/...`**。

### 3.2 新增公共组件

- 新增公共组件前必须做必要性评估：证明现有组件无法通过 Props、插槽或标准组合满足需求。
- 新增公共组件必须同时补齐：类型/实现、`webui/docs/README.md` 文档、`webui/preview/` 可运行示例、Go 测试与必要的 Playwright 测试。
- 修改公共组件 API、DOM 契约或 CSS 前，必须检查下游业务项目与 `examples/externalapp` 是否受影响；保持现有导出 API 兼容，不删除公开字段或组件。
- 不得用脆弱源码字符串匹配替代真实渲染与浏览器行为测试。

### 3.3 列表页

- 标准骨架：`FilterBar`（按需）+ `Card(Class:"ui-list-card")` + `DataTable` + `ListFooter`（需要时）。
- **有搜索、筛选或显示列需求，才使用 `FilterBar`**（`Left` 放操作按钮，`Fields` 放搜索/筛选/显示列）。
- **只有新增、导入、导出等操作按钮时，不使用 `FilterBar` 空壳**；使用公共 `.ui-toolbar` / `.ui-toolbar-left` 布局只放操作按钮。不要为了复用组件添加没有业务意义的搜索框。
- `DataTable.ColumnCount` 必须由调用方显式提供，并与表头/数据行同源；禁止依赖自动推导。
- 行内快捷操作使用 `.ui-link-btn`（危险动作可用 `.ui-link-btn--danger`）；页面/工具栏主操作使用 `.ui-btn` 语义变体。按钮按实际语义决定 primary/secondary/danger，不为了类名一致改变合理层级。
- 只有确实存在批量操作且可写时才渲染批量栏；批量栏统一放 `ListFooter.Left`，不启用 `BatchSelect.Fixed`。
- 空状态使用 `EmptyState{Compact:true}`（表格内）；分页统一使用 `Pagination` 并放在 `ListFooter.Right`。

### 3.4 表单页与 FormFooter

- 新建/编辑页标准：`PageHeader`（可选）+ `Card` + `FormLayout`（`FormSection`/`FormField` 组合）+ **卡片外 `FormFooter`**。
- **FormFooter 必须使用方式 B**：放在表单 `Card` 之外、页面主容器最后一个流内位置；通过 `Form` 属性绑定 `FormLayout.ID`，由按钮的 HTML `form` 属性提交。
- 禁止把 `FormFooter` 放进 `Card` 内，禁止使用 `FormLayout.Footer` 作为新页面写法（仅兼容旧调用）。
- `FormField` 的标准字段结构不得改变已有字段的 `name`、`id`、`for`、浏览器校验、错误提示与 HTMX 行为。
- 统一 CSRF 隐藏字段与错误区 `#form-errors` 由 `FormLayout` 负责；错误消息不得另写第二套落点。
- 保存栏左侧为标题/说明，右侧为取消/返回与主操作；危险动作可通过 `FormFooter.Extra` 单独存在，不必与保存按钮同色同形。
- 当前 `FormFooter` 的 `position: sticky` 实现已经浏览器验证满足要求；除非真实浏览器测试证明存在缺陷且有明确修复方案，否则禁止改为 `fixed` 或重写相关 CSS。不得声称已经直接对比验证 `fixed` 与 `sticky` 的优劣。

### 3.5 详情页

- 标准：`PageHeader` + 主信息 `Card`（可用 `table.kv` / `TaskProgress`）+ 关联记录 `Card`（优先 `DataTable`）+ `FormFooter`（允许只有 `CancelHref` 的返回操作）。
- 不在页头重复放返回按钮，不在底部再追加独立返回文本链接；不额外包一层页面级吸底栏。

### 3.6 弹窗与确认

- 基于 `Dialog` 的标准弹窗结构：`Title`、`Body`、`Actions`。
- 默认必须通过 `DialogProps.Actions` 渲染底部操作区（取消在左、确认在右）；禁止在 Body 内另写一套 `.modal-acts`。
- Body 内有表单时，把 `FormLayout` 放在 Body 内，Actions 内的提交按钮使用 HTML `form="<form-id>"` 属性关联表单；禁止把提交按钮硬塞进表单内部来实现标准弹窗。
- 弹窗操作区不参与页面级吸底栏，不吸附浏览器底部。
- 确实无法使用 `Actions` 的特殊弹窗必须在 `ui-standards.md` 记录原因与范围；不得自行选择多种布局并存。
- 破坏性操作确认使用 `data-confirm` / `data-confirm-tone="danger"`，由 `confirm.js` 的原生 `<dialog>` 处理；禁止内联 `onsubmit="return confirm(...)"` 或 `window.confirm`。

### 3.7 系统设置页（冻结例外）

- 系统设置页是明确专用例外，**不允许改变现有 UI 结构、视觉和交互**：保留 `settings-shell`、分组卡片、最后一张 `settings-savebar` 保存卡片及现有保存栏行为。
- 禁止将系统设置页改成 `FormFooter` 模板，禁止移动保存栏，禁止修改 `platform/web/appstatic/settings.css` / `settings.js` 的视觉与交互。
- “冻结 UI”不等于禁止所有无关代码修改：允许增加回归测试、修复明确的功能错误；修改公共 CSS 时必须检查对系统设置页宽度、卡片圆角、保存栏位置和按钮布局的影响。

### 3.8 导入、导出与登录

- 导入页使用 `ImportPage` + `ImportForm` + `ImportSchema` + `ExportAction`，操作区保留在表单卡片内（`.ui-form-actions`，非吸底），不得套页面级 `FormFooter`。
- 导出动作统一使用 `ExportAction`，保留当前筛选 Query 且不修改调用方 map。
- 登录页、特殊设置页、详情内嵌表格属于已批准例外，详见 `ui-standards.md`；不得把例外规则推广到普通业务页面。

### 3.9 按钮、反馈与状态

- 按钮统一使用 `.ui-btn` + 语义变体：`ui-btn--primary` 主操作、`ui-btn--secondary` 次操作/取消/返回、`ui-btn--danger` 危险操作、`ui-btn--danger-outline` 批量危险动作、`ui-btn--outline` 批量普通动作。
- 操作结果统一使用 `Toast`；普通页面空状态/错误内容使用 `EmptyState`；加载状态使用 `LoadingState`。
- 禁止为单个页面另造颜色、阴影、圆角或独立 Toast/弹窗实现。

## 4. 规范、示例、测试同步闭环

- 每新增或修改一项公共 UI 规范，必须同时更新：
  1. `webui/docs/ui-standards.md`（设计规则）；
  2. `webui/preview/` 对应可运行标准页面；
  3. Go 测试与/或 `webui/preview/e2e/preview.spec.js`（公共组件/标准页）或 `webui/preview/e2e/base-pages.spec.js`（真实 Base 页面）Playwright 用例。
- 新增表单页面时，必须参考 `/standards/form` 实际运行页面，而不是仅复制文档文字。
- 修改 `FormFooter` 或其相关 CSS 时，必须执行长短表单、滚动吸底、末尾遮挡、响应式与外部提交关联的浏览器测试。
- 修改按钮、表单、表格公共 CSS 时，必须验证受影响的 preview 页面与 Base 代表性页面。
- 公共组件 API、DOM 契约或 CSS 变更时，同步更新：`webui/docs/README.md`、`webui/preview/`、测试、`CHANGELOG.md`；涉及公开接口/接入方式时更新 `BASE_COMPATIBILITY.md` 与外部接入文档。
- 下游业务项目必须与 Base 使用同一套 UI 标准；禁止 Base 与下游项目分别维护不同版本的标准。
- `AGENTS.md` 本身不能保证所有 AI 永远遵守；真正的质量保障由标准示例、自动化测试、代码评审和外部项目验证共同构成。

## 5. 完成前必须执行的验证

在仓库根目录执行（Windows 下若 `make` 不可用，可通过 WSL 或等价命令逐项执行）：

```bash
go vet ./...
go test ./... -count=1
make check-generated
make test-external
```

涉及 `webui/` 变更时，还必须在 `webui/preview` 执行 Playwright 全量测试：

```bash
cd webui/preview
PLAYWRIGHT_CHANNEL=msedge npx playwright test
```

要求：

- 修改公共 UI 规范/示例时，必须新增或更新对应 Go/Playwright 断言，确保规则可执行。
- 修改外部接入示例时，`make test-external` 必须通过。
- 提交前检查 `git diff`，确认没有混入未授权的业务页面、系统设置、Handler、数据库迁移、权限或公共 CSS/组件核心改动。
- 如果必须修改公共组件核心才能完成需求，先说明原因与影响，不得擅自扩大实施范围。

## 6. 范围纪律

- 只修改用户明确要求的范围；不顺手重构、不新增未要求的机制或功能、不重写现有代码。
- 本阶段/当前指令若明确禁止修改真实业务页面、系统设置模板/CSS/JS、公共组件核心、公共 CSS、业务 Handler、数据库或权限，必须严格遵守。
- 发现真实问题但不属于当前授权范围时，先报告问题与建议方案，等待确认后再动手。