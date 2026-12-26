# go-web-base 公共 UI 设计规范

> **唯一权威**：本文件是 `go-web-base` 与所有下游 Go Web 项目页面设计的唯一权威规范。  
> **配套文件**：`AGENTS.md` 规定 AI 必须遵守的开发流程与禁止事项；`webui/docs/README.md` 说明组件 Props、调用方法与兼容信息；`webui/preview/` 是可运行的标准示例和自动化验收基准。  
> **基线日期**：2026-12-26。规范必须与 `webui/components`、`webui/static` 和 `webui/layouts` 的真实实现一致；不得在规范中创造代码里不存在的功能。

## 1. 核心原则

1. **模板负责结构，公共组件负责细节。** Base 负责规定“怎么展示”（页面骨架、卡片、表单布局、保存栏、按钮、表格、分页、弹窗），业务项目只负责“展示什么”（字段、数据、权限与业务动作）。
2. **优先保留已有正确实现。** 不重做当前 Base 视觉风格、不重写公共 CSS、不引入新的前端框架；只修复经过验证的真实问题。
3. **统一同类页面，不强行统一全部页面。** 同类页面遵循同一套布局、交互和视觉规则；登录、导入、系统设置、详情内嵌表格等有明确业务理由的页面属于已批准例外。
4. **约束必须落到示例与测试。** 每新增或修改一项公共 UI 规范，必须同步更新 `webui/preview/` 标准示例和 Go/Playwright 自动化验收，不能只改文档。
5. **公共 API 兼容优先。** 不删除现有公开组件、Props 或行为；兼容组件保留，但新页面不得继续采用旧写法。

## 2. 页面总体布局

```text
layouts.Shell（Base 通过 platform/web/applayout.Page 适配）
├── appbar（已登录页面：站点标识、页面标题、账号菜单）
├── 主导航 header.top（已登录且存在导航项时）
├── main.wrap
│   ├── #toast-stack（Shell 统一 Toast 容器）
│   ├── 页面主体（业务模板）
│   └── #dialog-slot
└── 公共 CSS/JS 由 Shell 自动加载（webui/static）
```

规则：

- 所有页面必须通过 `Shell` / `applayout.Page` 输出，不手写第二套 HTML 外壳，不单独引入公共 CSS/JS。
- 已登录页面的主标题由顶栏 `.appbar-title` 承担；`PageHeader` 的 `h1` 在存在 `.appbar-title` 时由 CSS 自动隐藏，`PageHeader` 主要提供 `Eyebrow`、`Description` 与 `Actions`。列表页默认不重复写 `PageHeader` 标题。
- Shell 的 `main.wrap` 负责全站内容宽度与页面边距。`.page-mid` 的实际 CSS 仅为 `width:100%; margin:0 auto`，用于需要显式页面主容器的表单、详情和导入进度页（标准表单/详情/弹窗示例也使用它）；列表页可以不额外包 `.page-mid`，直接把 `FilterBar`/工具栏与 `Card.ui-list-card` 挂在 `Shell` 主内容区，Base 的用户、任务、审计列表和任务详情即采用这种组合。旧 `.narrow` / `.narrow-lg` 类仅为外部兼容保留，不再代表独立窄版布局；不要通过新增自定义宽度把表单页缩成两侧留白或强行给所有列表补 DOM 包装。
- 卡片统一使用 `components.Card`（`ID`、`Class`、`Compact`、`Body`），列表卡片必须传 `Class:"ui-list-card"`，不手写 `div.ui-card`。
- 普通卡片与列表卡片统一使用卡片专用语义变量 `--card-radius`（桌面 `9px`，`<=760px` 为 `10px`）；不要直接修改全局 `--radius`，也不要为单张卡片写独立圆角值。
- 页面级错误使用 `Shell` + `PageHeader` + `EmptyState`；操作结果使用 `Toast`；异步加载使用 `LoadingState`。
- 表单保存栏放在卡片外（见 10 节）；系统设置页使用自己的专用布局（见 7 节）。

## 3. 标准列表页

### 3.1 标准骨架

```text
Shell
├── 工具栏（按业务需要二选一）
│   ├── 有搜索/筛选/显示列：FilterBar（Left 操作 + Fields 搜索/筛选/Popover）
│   └── 只有操作按钮：.ui-toolbar > .ui-toolbar-left（公共工具栏布局，不放空搜索框）
└── Card(Class:"ui-list-card")
    ├── DataTable（ColumnCount 显式提供）
    └── ListFooter（需要时）
        ├── Left：BatchSelect（仅可写且确有批量操作）
        └── Right：Pagination
```

### 3.2 规则

- **工具栏按需选择**：
  - 有搜索、筛选、显示列需求时使用 `FilterBar`，`Left` 放“新建/导入/导出”等操作，`Fields` 放搜索框、输入框或 `Popover`。
  - 只有操作按钮、没有搜索需求时，不渲染 `FilterBar`；使用公共 `.ui-toolbar` + `.ui-toolbar-left` 布局放置按钮，与下方 `Card.ui-list-card` 左边缘对齐。不要为了复用组件添加无意义的搜索框或空 `<form>`。
- 表格必须使用 `DataTable`，`ColumnCount` 必须由与表头相同的列定义/权限函数推导并显式传入。
- 行内快捷操作使用 `.ui-link-btn`（危险动作可用 `.ui-link-btn--danger`），同一类行内操作保持视觉一致。
- 批量操作仅在确有业务批量动作且当前用户可写时提供：表头用 `BatchSelectAll`，行首用 `RowSelect`，底部用 `BatchSelect` 放入 `ListFooter.Left`。不启用 `BatchSelect.Fixed`。
- 分页统一使用 `Pagination` 放入 `ListFooter.Right`；至少提供总量、每页条数下拉、页码与跳页输入。
- 空数据时使用 `EmptyState{Compact:true}` 作为 `DataTable.EmptyContent`。
- 行样式使用 `<tr data-ui-row>`；即时搜索需要 `data-ui-filter-text` 提供筛选文本。
- 即时搜索由公共 `list-filter.js` 统一处理当前页已加载行：有匹配时正常显示；零匹配时在表格内显示公共紧凑空状态“没有找到匹配的数据 / 请检查搜索内容，或清空搜索条件。”；清空输入后恢复当前页数据与批量状态。页面不得另写一套无结果提示。即时过滤不等于全库查询，按 Enter 或提交筛选表单才执行服务端查询；服务端返回空结果时仍由 `DataTable.Empty` 输出空状态。
- 列表页默认不需要 `PageHeader` 主标题（由 Shell 顶栏承担）；需要页面说明时可在列表上方保留简短说明。
- 参考运行示例：`/standards/list`（`webui/preview/standard_list.templ`）。

## 4. 标准新增页面

```text
Shell
├── PageHeader（可选 Eyebrow/Description；Actions 可选）
├── Card
│   └── FormLayout（ID、Action、CSRFName/CSRFValue、Errors、Body）
└── FormFooter（卡片外，页面主容器最后一个流内元素，Form 绑定表单 ID）
    ├── 左：Title + Hint
    └── 右：返回（CancelHref）+ 主操作（SubmitLabel，type=submit form=表单 ID）
```

- 新建表单使用 `FormLayout` 输出 `<form id="...">`、CSRF 隐藏字段与 `#form-errors` 错误区。
- 字段使用 `FormField`，需要分组时使用 `FormSection`；字段网格放在 `.ui-form-grid` 中。
- 主按钮文案使用明确动作（如“创建”“开始同步”），不使用含糊的“确定”。
- 保存栏必须遵循方式 B：`FormFooter` 在 `Card` 之外，是主容器最后一个流内元素。
- 参考运行示例：`/standards/form?variant=short` 与 `/standards/form?variant=long`。

## 5. 标准编辑页面

标准编辑页与新增页共用同一结构，补充以下规则：

- 表单默认回填当前值；不可修改字段使用 `disabled` 并在 `FormField.Hint` 说明原因（例如用户名、角色名称）。
- 保留已有 `name`、`id`、`for`、校验与 HTMX 行为，不因套用 `FormField` 改变提交字段或错误提示。
- 保存栏左侧为保存说明，右侧“取消/返回”在左、“保存”在右；危险操作（如删除角色）通过 `FormFooter.Extra` 放在保存栏中作为独立危险按钮，不必与保存按钮同色同形。
- 若页面存在删除动作，删除表单与确认属性遵守第 20 节；删除后返回列表。
- 取消链接返回列表或详情页，不在页头重复放返回按钮。
- 参考运行示例：`/standards/form`（编辑字段结构）与 `/standards/detail`（返回列表）。

## 6. 标准详情页面

```text
Shell
├── PageHeader（Description 可选）
├── Card（主信息：table.kv / TaskProgress 等）
├── Card.ui-list-card（关联记录：优先 DataTable）
└── FormFooter（允许只有 CancelHref，例如右侧“返回列表”）
```

- 页头不重复放返回按钮，底部不再追加单独文本返回链接。
- 信息小表使用 `table.kv`；状态使用 `.ui-status-inline` 状态标签或 `.pill`。
- 关联记录优先使用 `DataTable`。任务详情的事件表使用手写 `.ui-table` 是已批准例外，但必须保持统一表头与行样式。
- 参考运行示例：`/standards/detail`。

## 7. 系统设置专用布局（冻结例外）

```text
settings-shell
└── settings-main
    ├── settings-form（隐藏表单，供全部控件 form 属性关联）
    ├── Card.settings-group × N（分组卡片）
    └── Card.settings-savebar（最后一张卡片，吸底保存栏）
```

- **不改变现有 UI 结构、视觉和交互**：不将 `settings-savebar` 替换为 `FormFooter`，不移动最后一张保存卡片，不修改其现有保存栏行为。
- 系统设置模板、`platform/web/appstatic/settings.css` 与 `settings.js` 的视觉/交互属于明确冻结范围，禁止为了“统一表单组件”而改造。
- “冻结 UI”不等于禁止所有代码修改：允许增加回归测试、修复明确的功能错误；修改公共 CSS 时必须检查对设置页宽度、卡片圆角、保存栏位置和按钮布局的影响。
- 系统设置页不是新业务页面的表单模板，其他页面不得复制该页布局。

## 8. 标准弹窗

```text
Dialog（components.Dialog）
├── Title（DialogProps.Title）
├── Body（.ui-dialog-body）
│   └── FormLayout（需要提交时）
└── Actions（DialogProps.Actions → .modal-acts）
    ├── 取消（type=button data-dialog-close）
    └── 确认（type=submit form="<Body 内表单 ID>"）
```

- 默认统一通过 `DialogProps.Actions` 渲染底部操作区，不把操作按钮写在 Body 内。
- Body 内存在表单时，使用 `FormLayout` 并在 Actions 的提交按钮上通过 HTML `form="<表单 ID>"` 关联；CSRF 由表单内隐藏字段提交。
- 弹窗操作区不参与页面级吸底，不吸附浏览器底部；`.modal-acts` 右对齐。
- `DialogProps`：`ID`、`Title`、`Tone`、`AutoOpen`、`Dismissible`、`Body`、`Actions`。`AutoOpen:true` 由服务端渲染后由 `dialog.js` 自动打开；`Dismissible:true` 允许关闭。
- 可访问性：`Title` 非空时，`Dialog` 自动在 `<dialog>` 上输出 `aria-labelledby="<ID>-title"` 并给标题 `<strong>` 设置对应 `id`；弹窗打开后焦点进入弹窗内，Tab 在弹窗控件间循环（浏览器可能在循环边界短暂把焦点落到 `document.body`，但不会进入背景页面控件），Escape 可关闭。`confirm.js` 生成的确认弹窗同样关联 `aria-labelledby="confirm-dialog-title"`。
- 确认类操作使用 `data-confirm` / `data-confirm-tone="danger"`，由 `confirm.js` 渲染共用 `<dialog>` 样式（见 20 节）。
- 确实无法使用 `Actions` 的特殊弹窗必须在“已批准的例外”中登记原因，不得默认提供多种并存布局。
- 既有实现说明：Base 用户页的重置密码/修改角色弹窗已迁移为标准 `DialogProps.Actions` + `FormLayout` + `FormField`，表单内使用统一 `#form-errors` 错误区，通过 `form` 属性关联 Actions 中的提交按钮；不要在 Body 内再写 `.modal-acts` 或旧 `#dialog-errors` 错误容器。标准示例见 `/standards/dialog`。

## 9. 导入和导出页面

### 9.1 导入页

```text
ImportPage
├── PageHeader
├── Errors / Notice
├── Intro（字段说明 ImportSchema 等）
└── Card（ImportForm：文件字段、模板下载、额外字段、操作区）
```

- 使用 `ImportPage` + `ImportForm` + `ImportSchema`；不要另写上传表单。
- 导入表单操作区保留在卡片内（`.ui-form-actions`），属于非吸底操作区，**不得**套页面级 `FormFooter`。
- 文件字段、模板下载、编码选择、错误提示沿用组件 Props 与已批准字段组合。
- 运行示例：`/` 预览页的“导入预览”区域；Base 用户导入页同样属于明确例外。

### 9.2 导出动作

- 统一使用 `ExportAction`，由调用方传入 `BasePath`、`Query`、`Label`、`Disabled`、`Hint`。
- `ExportAction` 会复制 Query 并移除 `page` 与 `page_size`，不会修改调用方 map。
- 导出内容、格式与权限校验由业务 Handler 负责；页面不手写导出表单与独立按钮样式。

## 10. FormFooter

### 10.1 标准（方式 B）

- `FormFooter` 放在表单 `Card` 之外、页面主容器最后一个流内位置；`Form` 属性填写 `FormLayout.ID`。
- 提交按钮由 `FormFooter` 渲染为 `<button type="submit" form="...">`；取消/返回链接在左，主操作在右。
- 禁止把 `FormFooter` 放入 `Card` 内；`Card` 的 `overflow-x:auto` 会影响 sticky 上下文。
- 禁止使用 `FormLayout.Footer` 作为新页面写法（仅旧调用兼容）。
- 新增页面不另建 `FormActionBar` 等平行组件，统一使用 `FormFooter`。

### 10.2 Props

| Prop | 说明 |
| --- | --- |
| `Form` | 外部表单 ID，用于提交按钮的 `form` 属性 |
| `Title` | 左侧说明标题（可选） |
| `Hint` | 左侧说明文字（可选） |
| `SubmitLabel` | 主提交按钮文案；为空不渲染提交按钮 |
| `CancelHref` | 返回/取消链接地址 |
| `CancelLabel` | 返回/取消文案，默认“返回” |
| `Extra` | 额外操作插槽（如危险删除按钮），位于说明与右侧动作之间 |

### 10.3 布局与浏览器验证结论

- 当前 CSS 实现为 `.ui-form-footer { position: sticky; bottom: 12px; z-index: 20; }`，说明在左、操作按钮在右；`<=520px` 时说明与按钮上下排列、按钮等宽。
- 阶段 1 已在 `/standards/form?variant=short|long` 用真实浏览器验证：短表单紧跟卡片位于流内；长表单滚动时吸底距视口底部 12px；滚动到底部不遮挡最后一个字段；1440/1024/390/375/320px 无横向溢出；外部提交按钮可通过 `form` 属性提交表单并携带 CSRF。
- **验证范围仅限当前 `sticky` 实现的实际表现，未对 `fixed` 方案做同条件对比试验。** 基于实测当前实现满足要求，保留现有实现，不改成 `fixed`。
- 任何未来修改 `FormFooter` 或相关 CSS 的改动，都必须重新执行长短表单、滚动吸底、末尾遮挡、响应式与外部提交关联的浏览器测试。

## 11. FilterBar

`FilterBarProps`：`Action`、`Left`、`Fields`、`Actions`、`SubmitLabel`、`ResetHref`、`ResetLabel`、`ResetTitle`。

两种渲染模式：

1. **带左侧操作（标准列表工具栏）**：传入 `Left` 时渲染 `.ui-toolbar`：
   - `.ui-toolbar-left` 渲染 `Left`（新建/导入/导出等按钮）；
   - 右侧渲染 `GET` 表单 `.ui-toolbar-right.ui-filter-bar`，包含 `Fields`、可选 `SubmitLabel` 提交按钮、`ResetHref` 重置链接与 `Actions`。
2. **旧兼容模式**：`Left` 为空时渲染 `.row.ui-filter-bar` 表单，默认提交按钮文案“筛选”，保留 `ResetHref`/`ResetLabel`/`ResetTitle` 与 `Actions`。

使用规则：

- 有搜索/筛选/显示列需求才使用 `FilterBar`；只有操作按钮的列表使用公共 `.ui-toolbar/.ui-toolbar-left` 布局，不传入空 `Fields`。
- 搜索框可使用 `data-ui-list-search="<table-id>"` 驱动 `list-filter.js` 即时过滤当前页行；`ListSearch` 组件的占位文字固定为“搜索”。`FilterBar.Fields` 中手写搜索框时也应保持占位文字“搜索”与明确 `aria-label`。即时过滤在浏览器内隐藏当前页不匹配行，不会请求服务端；零匹配提示、清空恢复与批量状态联动统一由公共 JS 处理，提交筛选表单才会执行服务端查询。
- 筛选/显示列面板使用 `Popover`：`popover.js` 负责展开/收起、外部点击、Escape 与显示列 checkbox 同步表格列（`data-ui-columns="<table-id>"`、`data-ui-column-toggle="<col>"`）。

## 12. DataTable

`DataTableProps`：`ID`、`ColumnCount`、`Head`、`Rows`、`Footer`、`Empty`、`EmptyContent`。

- 必须使用 `Card(Class:"ui-list-card")` 包裹以得到标准列表卡片、浅蓝表头与勾选行样式。
- `ColumnCount` 是**显式列数契约**，由调用方传入并与表头/数据行同源；`DataTable` 不再解析 `Head` 自动统计列数。`ColumnCount < 1` 仅做兜底为 1。
- `Empty:true` 时渲染 `colspan=ColumnCount` 的空行，优先传 `EmptyState{Compact:true}`；无内容时显示“暂无数据”。
- 表格内部包在 `.ui-table-wrap`（横向滚动容器），禁止让表格撑破页面宽度。
- 数据行使用 `<tr data-ui-row>`；可写/只读列数变化要通过同一权限/列定义函数推导并补测试。
- 参考运行示例：`/standards/list`、`/standards/detail`。

## 13. ListFooter

`ListFooterProps`：`Left`、`Right`。

- 实际实现为列表卡片内的静态文档流底栏（非 `position:fixed`）：左侧放批量操作（`BatchSelect`），右侧放 `Pagination`；位于 `DataTable` 下方。
- `.ui-list-footer` 由 `components.css` 提供分隔线、内边距与弹性布局；`<=980px` 时自动换行。
- 静态底栏不会遮挡页面内容，公共 CSS 不再因为存在 `.ui-list-footer` 而额外增加 `.wrap` 底部内边距；移动端列表页的底部留白与普通页面一致（`<=760px` 为 `28px`）。
- 不要使用 `BatchSelect.Fixed` 制造第二套固定底栏；不需要批量操作时 `Left` 可为空。
- 参考运行示例：`/standards/list`、`/`（组件预览）。

## 14. Pagination

`PaginationProps`：`Action`、`Query`、`Page`、`TotalPages`、`Total`、`PageSize`、`PageSizeOptions`、`Label`。

- 实际渲染：总条数（“共 N 条”）、每页条数下拉（默认 `10/20/50/100` 条/页，含 `data-ui-page-size`）、上一页/页码窗口/下一页、跳转页码输入框。
- 页码链接通过 `PageURL` 保留 `Query` 中的筛选参数；每页条数切换由 `pagesize.js` 自动提交分页大小表单，并移除旧的 `page`/`page_size` 隐藏字段后由表单自身提交新值；跳页表单保留筛选参数和 `page_size`，输入页码后按 Enter 提交。
- 辅助函数：`PageURL`、`PageSizeURL`、`PageRange`、`ParsePage`、`PaginationWindow`、`PaginationFilterHidden`、`PaginationHidden` 保持导出兼容；`Pagination` 当前只渲染总量，不渲染“当前范围”文本（`PageRange` 供调用方自行使用）。
- 修改每页条数或跳页时，业务 Handler 必须对 Query 做白名单处理，不能把任意参数直接透传。
- 参考运行示例：`/standards/list`、`/`。

## 15. FormLayout

`FormLayoutProps`：`ID`、`Action`、`Method`、`Multipart`、`CSRFName`、`CSRFValue`、`HXPost`、`HXTarget`、`HXSwap`、`Errors`、`Body`、`Footer`。

- 统一输出 `<form class="ui-form-layout">`；`Method` 默认 `post`；`Multipart:true` 时输出 `multipart/form-data`（HTMX 同时设置 `hx-encoding`）。
- `CSRFName` 非空时输出隐藏字段；`Body` 之后输出 `Errors`（默认 `#form-errors.errors.ui-errors`）。
- 配置 `HXPost` 时输出 `hx-post`，`hx-target` 默认 `#form-errors`，`hx-swap` 默认 `outerHTML`。
- `Footer` 字段仅为旧调用兼容，新页面禁止通过它把 `FormFooter` 放进卡片；保存栏必须使用卡片外 `FormFooter`（见 10 节）。
- 配置项沿用 Base 的 HTMX 配置：204 不交换、2xx/3xx 交换、422 交换以显示校验错误、4xx/5xx 不交换。

## 16. FormField

`FormFieldProps`：`Label`、`For`、`Required`、`Optional`、`Hint`、`Full`、`Control`。

- 输出 `.field.ui-field`（`Full:true` 时加 `ui-field--full`）、`<label for="...">`、必填星号或“（可选）”标记、`Control` 与 `.hint.ui-field-hint`。
- 调用方必须提供正确的 `For` 与控件 `id` 对应；不得省略 `name`/`id`/`required` 等原有属性。
- 字段网格使用 `.ui-form-grid`：桌面两列，`<=760px` 自动单列；长字段/文本域使用 `Full:true`。
- 使用 `FormField` 标准化字段排版时，不得改变原有校验、错误提示、HTMX 交互或字段提交语义。

## 17. FormSection

`FormSectionProps`：`Index`、`Title`、`Description`、`Body`。

- 输出 `.ui-form-section` 卡片区块，包含可选序号徽标、标题、说明与 `Body`。
- 长表单按业务分组使用 `FormSection`；短表单 1 个分组即可，不要为了套组件把字段拆得过于零碎。
- 配合 `.ui-form-grid` 使用，参考 `/standards/form?variant=long`。

## 18. 按钮类型和操作等级

| 类型 | 类名 | 用途 |
| --- | --- | --- |
| 主按钮 | `ui-btn ui-btn--primary` | 页面/工具栏/表单/弹窗中的主要确认与提交动作 |
| 次按钮 | `ui-btn ui-btn--secondary` | 取消、返回、导入、导出、筛选、显示列等次要动作 |
| 危险按钮 | `ui-btn ui-btn--danger` | 确认删除等不可逆危险动作（如表单内删除角色） |
| 批量危险按钮 | `ui-btn ui-btn--danger-outline` | 批量操作中的删除等危险动作（由 `BatchSelect` 按 `ToneDanger` 自动输出） |
| 批量普通按钮 | `ui-btn ui-btn--outline` | 批量启用/停用等普通批量动作（由 `BatchSelect` 自动输出） |
| 行内链接操作 | `ui-link-btn` | 表格行内快捷操作（详情、编辑、查看任务等） |
| 行内危险链接 | `ui-link-btn ui-link-btn--danger` | 表格行内危险操作 |

规则：

- 新代码禁止使用旧 `.btn` / `.secondary` / `.danger` 独立写法；统一使用 `.ui-btn` 语义变体。
- 按操作语义选择视觉级别，不为了类名统一改变合理层级：危险操作就是危险级别；行内简单动作继续用 `ui-link-btn`，不要强制改成文字链接或实心按钮。
- 工具栏、保存栏、弹窗的按钮尺寸由公共 CSS 统一控制；不要在模板写内联宽度/颜色/字号。
- 禁止新增独立颜色值、阴影或圆角覆盖公共按钮样式。

按钮尺寸等级（以当前公共 CSS 实现为准，不要把所有按钮强行调成同一高度）：

| 等级 | 使用场景 | 实际尺寸 |
| --- | --- | --- |
| 普通按钮 | 页面内容、卡片内、弹窗操作区 | `.ui-btn`：`min-height:36px`，`padding:8px 14px`，`border-radius:7px`，字号 `13px`、字重 `650` |
| 工具栏按钮 | `.ui-toolbar`（`FilterBar.Left`、仅操作工具栏、`FilterBar` 右侧动作） | 高度 `32px`，`padding:0 14px`，`border-radius:4px`，字号 `13px`、字重 `400`；旧 `.actions .ui-btn` 同为 `32px` 高，仅兼容旧写法 |
| 紧凑批量按钮 | `BatchSelect` 生成的批量操作按钮 | `.ui-batch-actions .ui-btn`：高度 `30px`，`padding:0 12px` |
| 表单底部主操作 | `FormFooter` 主按钮/取消/返回、`ImportForm` 卡片内操作区；系统设置页 `.settings-acts button` 同为该尺寸（冻结范围） | `min-height:38px`，`padding-inline:16px`，沿用 `.ui-btn` 的圆角与字号；`<=520px` 按 `FormFooter` 规则换行并等宽 |
| 行内操作 | 表格行内快捷操作（`.ui-link-btn`） | 无固定按钮高度，`padding:0`，字号 `13px`、字重 `400`，`line-height:1.4`；依赖文本行高，不改成实心按钮尺寸 |

## 19. 表单交互

- 表单状态与错误：`FormLayout` 输出 CSRF 与 `#form-errors`；HTMX 请求通过 `HXPost`/`HXTarget` 配置，422 响应会交换到错误区。
- 提交反馈：`submit.js` 在 `submit` 事件把提交按钮文案改为“保存中…”并禁用；若按钮带 `name/value`（如批量动作按钮），会先写入隐藏代理字段，避免禁用后丢失动作值。`htmx:afterRequest` 与 `pageshow` 会恢复按钮状态。
- 客户端过滤：`list-filter.js` 监听 `[data-ui-list-search]` 输入，按 `data-ui-filter-text` 或行文本过滤**当前页已加载行**并触发 `ui:list-filter` 事件让批量选择重算；过滤掉的行会取消勾选。零匹配时在 `tbody` 内统一显示公共 `EmptyState{Compact:true}` 风格提示（`tr[data-ui-filter-empty]`，内部 `.ui-empty-state.ui-empty-state--compact` 带 `role="status"` 与 `aria-live="polite"`，图标 `aria-hidden="true"`），清空输入或恢复匹配后隐藏；`colspan` 取自表头列数。该即时过滤不代表全量搜索，Enter 提交筛选表单/分页请求才由服务端查询。
- 每页条数：`pagesize.js` 监听 `[data-ui-page-size]` 的 `change` 并自动提交所在 `form`。
- 显示列/筛选面板：`popover.js` 接管 `[data-ui-popover-trigger]`，点击外部与 Escape 关闭，并与 `data-ui-columns` / `data-ui-column-toggle` 联动。
- 禁止内联事件处理器（CSP `script-src 'self'`）；动作通过 `data-*` 属性、外部公共 JS 或表单语义实现。

## 20. 删除确认

- 在需要确认的表单上加 `data-confirm="确认文案"`；危险操作同时加 `data-confirm-tone="danger"`。
- `confirm.js` 拦截提交并用原生 `<dialog class="ui-dialog">` 显示确认框：取消/确定按钮、“请确认”标题，危险操作确定按钮为危险样式；确认后重新提交并保留原 submitter。
- 禁止使用内联 `onsubmit="return confirm(...)"` 或 `window.confirm`。
- 批量删除通过 `BatchSelect` 的 `BatchAction{Value:"delete", Tone:ToneDanger, Confirm:"确定删除选中的 {count} 条？"}` 或表单级 `Confirm` 实现，`{count}` 由 `batch-select.js` 替换。
- 参考运行示例：`/standards/list` 与 `/` 的批量删除确认。

## 21. Toast

`ToastProps`：`Tone`、`Message`、`Duration`。

- `Tone` 语义：`success`（成功）、`error`（失败/错误）、`warn`（警告）；分别对应公共语义色。
- Shell 统一提供 `#toast-stack`；服务端 Flash 通过 `Flash` 传入，或由 htmx 响应触发 `webui:toast` 事件（`detail` 含 `message`、`tone`、`duration`）。
- `Duration` 为毫秒，`0` 表示不自动消失；`toast.js` 负责自动移除与关闭按钮。
- 页面级严重错误不使用 Toast 代替，应使用 `Shell + PageHeader + EmptyState` 或表单错误区。

## 22. EmptyState

`EmptyStateProps`：`Title`、`Description`、`Actions`、`Compact`。

- 用于表格空数据、页面级空状态与普通页面错误内容；表格内传 `Compact:true`。
- 支持 `Actions` 插槽放引导操作（如“新建”“同步设备”），但不得在每条列表行内滥用。
- 空状态样式由 `.ui-empty-state` 提供；不手写空状态 HTML。即时搜索零匹配时由 `list-filter.js` 统一生成同样的 `EmptyState{Compact:true}` 风格行（类名、图标、标题/说明结构和 `role="status" aria-live="polite"` 与公共组件保持一致），页面只需提供 `data-ui-list-search` 与行筛选文本，不单独编写无结果提示逻辑。修改 `EmptyState` 的类名、文案或结构时，必须同步检查 `list-filter.js`，并保留 Playwright 对 `.ui-empty-state.ui-empty-state--compact` 结构、无障碍属性与显示/隐藏状态的断言。

## 23. LoadingState

`LoadingStateProps`：`ID`、`Label`、`Inline`。

- 输出 `role="status" aria-live="polite"` 的加载状态（旋转指示器 + 文案）；`Inline:true` 用于行内/卡片内小范围加载。
- 表单提交中的按钮加载态由 `submit.js` 自动处理，不需要手写 `LoadingState`。
- 后台任务进度使用 `TaskProgress`（统一 `TaskSnapshot` JSON 协议），不要用 `LoadingState` 替代任务进度面板。

## 24. 响应式规则

公共断点（以 `app.css` / `components.css` 为准）：

| 断点 | 行为 |
| --- | --- |
| `<=980px` | 顶栏、导航与 `.wrap` 切换紧凑布局；`.ui-list-footer` 允许换行；`.ui-toolbar-right` 换到下一行并占满宽度 |
| `<=760px` | `.split` 两栏变单栏；`.ui-form-grid` 两列变单列；`.ui-form-footer` 缩小间距；`.wrap` 调整宽度与内边距 |
| `<=520px` | `.ui-form-footer` 说明与按钮上下排列，按钮等宽；`.wrap` 进一步收窄边距；任务进度卡片紧凑化 |

要求：

- 任何屏幕宽度下页面不得出现横向溢出（`scrollWidth - clientWidth <= 1`）；宽表格在 `.ui-table-wrap` 内横向滚动，而不是撑破整页。
- 弹窗宽度为 `min(460px, calc(100vw - 32px))`，最大高度 `calc(100vh - 32px)`，内容超长时在 `.modal-card` 内滚动。
- 表单保存栏在窄屏必须保持可操作、不遮挡最后一个字段、按钮可点击；参考阶段 1 Playwright 已在 1440/1024/390/375/320px 验证。
- 不通过隐藏必要操作、缩小到不可点击或省略错误提示来解决响应式问题。
- 修改公共布局/CSS 后必须验证代表页面：列表、表单（短/长）、详情、弹窗、系统设置。

## 25. 已批准的例外

| 页面/场景 | 例外范围 | 约束 |
| --- | --- | --- |
| 登录页 | 未登录认证布局使用 `.auth-brand` 与登录卡片，不使用已登录 App Shell 和 `FormFooter` | 保持单表单极简布局；不因为统一表单规范增加保存栏或导航 |
| 导入页 | `ImportPage` + `ImportForm`，操作区在卡片内 `.ui-form-actions` | 不套页面级 `FormFooter`、不吸底；字段说明与模板下载沿用公共组件 |
| 系统设置页/特殊设置页 | 专用 `settings-shell` 分组卡片 + 最后一张 `settings-savebar` 保存卡片 | 冻结 UI 视觉与交互；不改为 `FormFooter`，不动保存栏位置；允许回归测试与明确 bug 修复 |
| 详情内嵌事件表 | 任务详情等详情页的关联事件表可直接使用 `.ui-table-wrap > table.ui-table` | 仅限详情内嵌只读记录；普通列表页必须用 `DataTable`；保持表头与行样式统一 |
| 表单内嵌权限矩阵 | 角色新建/编辑页在 `FormSection` 中直接使用 `DataTable` 展示权限单选矩阵 | 它是表单控件表格而非业务列表，不另套列表卡片、批量栏或 `ListFooter`；必须保持 `ColumnCount`、统一表头、行 `data-ui-row` 与原有单选字段 `name`/`value`，不要改成普通列表页结构 |
| 旧组件 API 调用方 | `FormLayout.Footer`、`ListToolbar`、`PageSize`、`BatchSelect.Fixed`、`FilterBar` 无 `Left` 模式 | 保留导出 API 兼容，不得删除；新页面不得采用这些旧写法 |

例外不是“任意页面可以不遵守规范”的入口。新增例外必须在 `ui-standards.md` 中登记原因与范围，不能只写在业务代码注释里。

## 26. 兼容组件说明

| 组件/字段 | 实际状态 | 使用建议 |
| --- | --- | --- |
| `ListToolbar` | 已导出公共组件：`Title`、`CountText`、`Search`、`Actions`；当前 Base 生产列表未使用 | 仅兼容保留；新标准列表使用 `FilterBar`（有搜索）或 `.ui-toolbar` 布局（仅操作），不要新写 `ListToolbar` 造成第二套工具栏 |
| `PageSize` | 已导出独立每页条数下拉，带 `data-ui-page-size`，默认选项 10/20/50/100 | 仅非分页场景兼容；标准 `Pagination` 已内置每页条数切换，新列表直接使用 `Pagination` |
| `FormLayout.Footer` | 旧调用兼容字段，仍会渲染在 `<form>` 内部 | 新页面禁用；保存栏统一使用卡片外 `FormFooter`（方式 B） |
| `BatchSelect.Fixed` | 字段仍保留并会输出 `ui-batch-form--fixed` / `ui-batch-bar--fixed` 类；公共 CSS 当前没有对应固定定位规则 | 不要启用；批量操作统一放在 `ListFooter.Left`，实际底栏为静态布局 |
| `FilterBar` 无 `Left` 模式 | 渲染 `.row.ui-filter-bar` 旧筛选表单，默认按钮“筛选” | 仅旧调用兼容；新列表有搜索时使用 `Left` + `Fields` 的标准工具栏，只有操作按钮时使用 `.ui-toolbar` 布局 |
| `DataTable.ColumnCount` | 必填显式列数契约；`<1` 兜底为 1 | 不得再依赖“自动从 Head 统计列数”；调用方需与表头/行同源并测试只读/可写列数 |
| `PageHeader` | 存在 `.appbar-title` 时其 `h1` 自动隐藏 | 在已登录 Shell 中使用 `PageHeader` 提供说明/操作，不重复造页面标题 |
| `Button` 旧类 | `.btn` / `.secondary` / `.danger` 仍存在于旧 CSS 兼容层 | 新代码一律 `.ui-btn` 系列；不要继续扩散旧类 |

## 27. 变更与验收清单

修改任何公共 UI 规范或组件后，必须完成：

- [ ] 更新本文件（`webui/docs/ui-standards.md`）与 `AGENTS.md`（如流程/硬性规则变化）。
- [ ] 更新 `webui/docs/README.md` 的 Props/示例/兼容说明，消除文档冲突。
- [ ] 更新 `webui/preview/` 对应可运行标准页面（列表/表单/详情/弹窗）。
- [ ] 更新 Go 测试与 `webui/preview/e2e/` 对应 Playwright 用例（公共组件示例用 `preview.spec.js`，真实 Base 页面用 `base-pages.spec.js`）。
- [ ] 更新 `CHANGELOG.md`；涉及外部接入/公开 API 时更新兼容文档。
- [ ] 运行 `go vet ./...`、`go test ./... -count=1`、`make check-generated`、`make test-external`、Playwright 全量测试。
- [ ] 检查 `git diff`，确保未混入未授权的业务页面、系统设置、Handler、数据库或权限修改。