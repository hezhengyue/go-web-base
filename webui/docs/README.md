# go-web-base 公共 UI（webui）

本目录是 `go-web-base` 唯一维护的一套公共 UI 实现。它同时服务：

- `go-web-base` 自身页面（通过 `platform/web/applayout` 做数据适配）；
- 后续接入的独立业务项目；
- `webui/preview` 组件预览站。

约束是硬性的：**一个仓库、一个 Go Module、一套 UI**。不允许新建 `go-web-ui` 仓库或第二个 Go Module，不允许业务项目复制 `webui` 里的 CSS、JavaScript、templ 或 Go 组件。

> **文档关系**：`AGENTS.md` 是强制开发规则；`webui/docs/ui-standards.md` 是页面设计决策的唯一权威规范；本文件负责介绍公共组件的 Props、调用方法、兼容说明与可运行示例。页面应该使用哪种模板、何时使用哪些组件，以 `ui-standards.md` 为准。

## 1. 目录结构

```text
go-web-base/
├── go.mod
├── AGENTS.md                     # AI 强制开发规则（流程、禁止事项、验收命令）
├── webui/
│   ├── assets/
│   │   └── types.go              # Style、Script 等公共资源类型
│   ├── layouts/
│   │   ├── shell.go              # ShellProps、NavActive、资源合并
│   │   └── shell.templ           # 唯一页面骨架
│   ├── components/
│   │   ├── types.go              # 各组件 Props、TaskSnapshot
│   │   ├── pagination.go         # 分页窗口、PageURL、ParsePage
│   │   ├── page_header.templ
│   │   ├── card.templ
│   │   ├── filter_bar.templ
│   │   ├── list_toolbar.templ
│   │   ├── popover.templ
│   │   ├── data_table.templ
│   │   ├── batch_select.templ
│   │   ├── pagination.templ
│   │   ├── page_size.templ
│   │   ├── import_page.templ / import_form.templ / import_schema.templ
│   │   ├── export_action.templ
│   │   ├── form_layout.templ / form_section.templ / form_field.templ / form_footer.templ
│   │   ├── dialog.templ / toast.templ
│   │   ├── empty_state.templ / loading_state.templ
│   │   ├── task_progress.templ
│   │   └── errors.templ
│   ├── static/
│   │   ├── embed.go              # 嵌入、Asset()、Styles()、Scripts()、Handler()
│   │   ├── css/{app,components}.css       # Styles() 的级联顺序，颜色全部用 app.css 的语义变量
│   │   ├── js/{confirm,dialog,toast,submit,nav,menu,popover,pagesize,list-filter,batch-select,task-progress}.js
│   │   └── vendor/htmx.min.js
│   ├── preview/                  # 可运行预览站 + Playwright 用例
│   │   ├── main.go
│   │   ├── pages.templ
│   │   ├── preview_test.go
│   │   ├── playwright.config.js
│   │   └── e2e/{preview,base-pages}.spec.js
│   └── docs/
│       ├── README.md             # 组件 Props、示例与兼容说明（本文件）
│       └── ui-standards.md       # 唯一权威页面设计规范
├── platform/web/
│   ├── applayout/                # 仅把 Base 数据转成 webui Props
│   ├── appnav/
│   ├── appstatic/                # Base 专属 /app-static/ 资源
│   ├── taskview/                 # taskcenter.Snapshot → TaskSnapshot 唯一映射
│   ├── httpx/
│   └── middleware/
└── ...
```

依赖方向：

```text
webui/components ──► webui/assets
webui/static     ──► webui/assets
webui/layouts    ──► webui/assets + webui/components + webui/static
webui/preview    ──► webui/*
platform/web/applayout ──► webui/layouts + webui/components
internal/业务包  ──► webui/components
```

`webui` **只允许依赖标准库和 `github.com/a-h/templ`**，不得导入 `internal/...` 或任何业务包。`go list -deps ./webui/...` 的非标准库闭包只应包含 `github.com/a-h/templ` 和 `github.com/hezhengyue/go-web-base/webui/...`。

## 2. 一个 Go Module 的取舍

模块路径已统一为 `github.com/hezhengyue/go-web-base`，全仓导入路径已同步；当前可引用版本为 `v0.2.0`，业务项目按实际 Tag 版本引用。

业务项目只导入：

```go
import "github.com/hezhengyue/go-web-base/webui/components"
```

编译时只会编译 `webui/...` 及其依赖，**不会**把 `platform/database`、认证、服务启动等 Base 业务代码编进业务程序。但 Go 的最小版本选择仍然读取根 `go.mod`，所以外部项目的 `go list -m all` 会看到根模块的其他依赖（如 sqlite、goose、service）。这是单仓库、单模块必须接受的取舍。

因此需要保持根 `go.mod` 精简，并在改动依赖后执行：

```bash
go list -deps ./webui/...
go mod graph
```

以及在一个临时外部模块里执行：

```bash
go mod tidy
go list -m all
go test ./...
```

## 3. 公共静态资源

| 路径 | 来源 | 说明 |
| --- | --- | --- |
| `/webui/static/` | `webui/static` | 公共 CSS、JS、htmx，由 `static.Handler()` 提供 |
| `/app-static/` | 各项目自己的嵌入 FS | 业务专属资源，例如 `settings.js`、`project.css`、`backup.js`；公共 CSS 一律由 `webui/static` 提供 |

旧 `/static/` 路径已移除。

### 3.1 指纹与缓存

`static.Asset("css/components.css")` 返回 `/webui/static/css/components.css?v=<12位内容哈希>`。`Handler()` 的实现规则：

- 只接受 `GET` / `HEAD`，其他方法返回 `405`；
- 路径必须以 `/webui/static/` 开头；
- `CleanName` 拒绝空名、绝对路径、反斜杠、`..`、`.`、`?`、`#`、NUL；
- 只服务 `embed.FS` 中真实存在的文件，目录、缺失文件、路径穿越一律 `404`；
- 响应带 `X-Content-Type-Options: nosniff`；
- 只有查询参数 `v` 与当前嵌入文件哈希完全一致时才返回 `Cache-Control: public, max-age=31536000, immutable`，否则返回 `no-cache`，便于升级后立刻失效。

### 3.2 htmx 与 SRI

`static.HTMXVersion` 为 `2.0.11`，`static.HTMXSRI` 由嵌入的 `vendor/htmx.min.js` 实时计算校验；`webui/static/embed_test.go` 会重新计算 SHA-384 并校验版本号，禁止占位值。

## 4. Shell：自动加载公共资源

`Shell` 自动加载：

- `static.Styles()`：`app.css`（沿用原版视觉基线）→ `components.css`（仅补新增组件，不覆盖原版）
- htmx（带 SRI）
- `static.Scripts()`：`confirm.js`、`dialog.js`、`toast.js`、`submit.js`、`nav.js`、`menu.js`、`popover.js`、`pagesize.js`、`list-filter.js`、`batch-select.js`、`task-progress.js`

业务项目**不要**再传公共资源。`ShellProps.ExtraStyles` / `ExtraScripts` 只用于 `/app-static/` 下的项目专属文件：

```go
@layouts.Shell(layouts.ShellProps{
    Title:       "设备列表",
    CurrentPath: r.URL.Path,
    Site:        layouts.Site{Name: "示例应用", HomeURL: "/"},
    User:        &layouts.User{DisplayName: user.DisplayName, LogoutHref: "/logout"},
    Nav:         navGroups,
    ExtraStyles: []assets.Style{{Href: "/app-static/project.css"}},
    ExtraScripts: []assets.Script{{Src: "/app-static/project.js"}},
    Body:        body,
})
```

`go-web-base` 自身不直接拼 Shell：`platform/web/applayout.Page` 是唯一适配层，把 Base 的站点信息、导航、Flash、CSRF、品牌和业务 CSS/JS 转成 `layouts.ShellProps`，再调用公共 `Shell`。适配层不再写第二套 HTML/CSS/JS。

## 5. 组件职责与关键约定

| 组件 | 用途 | 关键约定 |
| --- | --- | --- |
| `PageHeader` | 页面标题区 | 可带 `Eyebrow`/`Description`/`Actions`；已登录 Shell 存在 `.appbar-title` 时其 `h1` 由 CSS 自动隐藏，不重复造页面标题 |
| `Card` | 页面内容容器 | 业务页面统一用 `Card`，不手写 `div.ui-card`；列表卡片传 `Class:"ui-list-card"` |
| `FilterBar` | 列表工具栏/筛选区 | 传 `Left` 时渲染 `.ui-toolbar`（左侧操作、右侧 GET 筛选表单，`Fields` 放搜索/Popover）；有搜索需求才使用。无 `Left` 的旧 `.row.ui-filter-bar` 模式仅兼容保留；只有操作按钮时用 `.ui-toolbar` 公共布局，不渲染空搜索栏 |
| `ListToolbar` | 旧列表工具栏 | 兼容保留的导出组件（`Title`、`CountText`、`Search`、`Actions`）；当前 Base 生产列表未使用，新标准列表不要使用 |
| `DataTable` | 表格 | `ColumnCount` 是必填的显式列数契约，用于空行 `colspan`；不再从 `Head` 自动推导。配合 `Card Class:"ui-list-card"` 使用扁平列表卡片、浅蓝表头竖线、勾选行浅蓝 |
| `BatchSelectAll` / `RowSelect` / `BatchSelect` | 全选、半选、批量提交 | 通过 `data-ui-batch-*` 作用域绑定，支持禁用行、过滤后重算；`Actions` 支持多个批量动作（启用/停用/删除）与 `IconPath` 图标，危险动作渲染为红色描边按钮。`Fixed` 字段仅为兼容保留，当前无对应固定定位 CSS，标准用法是放入 `ListFooter.Left` |
| `Pagination` | 默认常驻分页 | 单行显示总量、每页条数下拉框（默认 10/20/50/100 条/页）、页码窗口与“前往 N 页”；`pagesize.js` 在每页条数变化时自动提交所在表单并保留筛选 Query。`PageSizeURL` 是供调用方构造 URL 的辅助函数，不是分页组件内部行为；当前组件不渲染“当前范围”文本 |
| `ListFooter` | 列表底部栏 | 实际为列表卡片内、表格下方的静态底栏（不是 fixed）；左侧放 `BatchSelect` 批量操作，右侧放 `Pagination`；它是静态文档流布局，不遮挡页面内容，也不会为 `.wrap` 额外预留底部内边距 |
| `PageSize` | 独立每页条数下拉 | 兼容组件，供非分页场景使用；标准列表分页已内置每页条数切换，新页面直接使用 `Pagination` |
| `ExportAction` | 导出入口 | 保留当前筛选 Query 时复制调用方 map 并去掉 page/page_size，不修改调用方入参 |
| `ImportPage` / `ImportForm` / `ImportSchema` | CSV 导入页 | 文件字段、模板下载、字段说明统一；操作区在卡片内，不套页面级 `FormFooter` |
| `FormLayout` / `FormSection` / `FormField` / `FormFooter` | 表单 | 统一 CSRF、错误落点 `#form-errors`；标准表单页把 `FormFooter` 放在卡片外并通过 `Form` 属性关联表单（方式 B）。`FormLayout.Footer` 仅为旧调用兼容 |
| `Dialog` | 弹窗/确认 | 默认使用 `Title`、`Body`、`Actions`；Body 内表单通过 `form` 属性与 Actions 提交按钮关联；确认类操作由 `confirm.js` 使用同一套 `<dialog>` 样式 |
| `Toast` | 操作结果提示 | 成功/失败/警告语义色调统一（`success`/`error`/`warn`） |
| `EmptyState` | 空状态/普通页面错误内容 | 与 Shell + PageHeader 组合；表格内传 `Compact:true` |
| `LoadingState` | 加载状态 | 支持 `Inline` 行内模式 |
| `TaskProgress` | 后台任务进度 | 只认统一 `TaskSnapshot` JSON |
| `Popover` | 工具栏下拉面板 | `popover.js` 负责展开/收起、外部点击、Escape 关闭及显示列 checkbox 与表格列同步 |

### 5.1 DataTable 必须显式传入 ColumnCount

`DataTable` 的 `Head`、`Rows`、`Footer` 都是 `templ.Component` 插槽，组件在渲染时**不会**解析 `Head` 统计 `<th>` 数量；`ColumnCount` 是调用方必须提供的显式列数契约，用于空状态行的 `colspan`（`<1` 仅兜底为 1）。因此：

- 表头、每一行、空状态行和批量栏的列数必须由同一份列定义/权限判断推导；
- 调用方显式传入 `ColumnCount`（例如 `personColumnCount(canWrite)`）；
- 保留只读/可写两种列数的测试，防止表头、数据行与空行 `colspan` 错位。

### 5.2 错误页、Dialog、Toast 的边界

- 页面级错误：`Shell` + `PageHeader` + `EmptyState`（Base 的 `httpx.Error` 已按此实现；htmx 请求仍返回 `#form-errors` 片段）。
- 标准弹窗：`Dialog` 使用 `Title`、`Body`、`Actions`（`DialogProps.Actions`）；Body 内表单通过 `form` 属性与 Actions 中的提交按钮关联。操作确认也可使用 `data-confirm`，由 `confirm.js` 渲染同款原生 `<dialog>`。
- 操作结果：`Toast`（`success` / `error` / `warn`）。

### 5.3 TaskSnapshot 协议

所有业务任务状态接口统一返回：

```json
{
  "status": "running",
  "total": 100,
  "done": 35,
  "stats": [{"key": "processed", "label": "已处理", "value": 35}],
  "errors": [],
  "error_total": 0
}
```

- `status` 公共值：`queued`、`running`、`succeeded`、`failed`、`cancel_requested`、`cancelled`、`interrupted`。终态为 `succeeded`、`failed`、`cancelled`、`interrupted`；任务中心页面与 `task-progress.js` 以终态决定是否继续轮询。`platform/web/taskview.ToSnapshot` 是 `taskcenter.Snapshot` 到本协议的唯一映射入口，未知未来状态映射为 `failed`。
- 扩展字段（均可选、向后兼容）：`id`、`module`、`type`、`title`、`owner_id`、`owner_name`、`message`、`cancel_reason`、`created_at`、`updated_at`、`started_at`、`finished_at`、`cancel_requested_at`。原有六字段 `status/total/done/stats/errors/error_total` 保持不变。
- `TaskProgressProps` 新增可选 `CancelURL`、`CancelCSRF`；提供时渲染取消表单（`data-task-cancel`），不提供时旧调用方行为不变。
- `stats`、`errors` 必须始终序列化为 `[]`，不能是 `null`；`components.Normalize` 在服务端渲染前兜底。
- `status=succeeded` 且 `error_total>0` 时，首屏和 `task-progress.js` 都显示“已完成 · 部分失败”，并展示错误明细。
- 业务 Handler 负责把自己的内部任务结构转换成 `TaskSnapshot`；公共 JS 不写任何项目专属解析逻辑。

## 6. 调用示例

### 6.1 go-web-base：标准列表页（FilterBar + Card.ui-list-card + DataTable + ListFooter）

```go
package users

import (
    "net/url"
    "strconv"

    "github.com/hezhengyue/go-web-base/webui/components"
)

templ List(rows []UserRow, q string, pageSize, page, totalPages int, total int64, canWrite bool) {
    @components.FilterBar(components.FilterBarProps{
        Action: "/admin/users",
        Left:   listToolbarLeft(canWrite),
        Fields: listFilters(q, pageSize),
    })
    @components.Card(components.CardProps{
        Class: "ui-list-card",
        Body:  listCard(rows, q, pageSize, page, totalPages, total, canWrite),
    })
}

// 列数由与表头/数据行相同的列定义推导，并显式传入 DataTable。
func userColumnCount(canWrite bool) int {
    if canWrite {
        return 8 // 复选框 + 其余 7 列
    }
    return 7
}

templ listCard(rows []UserRow, q string, pageSize, page, totalPages int, total int64, canWrite bool) {
    @components.DataTable(components.DataTableProps{
        ID:          "users",
        ColumnCount: userColumnCount(canWrite),
        Head:        userTableHead(canWrite),
        Rows:        userTableRows(rows, canWrite),
        Empty:       len(rows) == 0,
        EmptyContent: components.EmptyState(components.EmptyStateProps{
            Title: "没有符合条件的用户", Compact: true,
        }),
    })
    @components.ListFooter(components.ListFooterProps{
        Left: userBatch(canWrite),
        Right: components.Pagination(components.PaginationProps{
            Action: "/admin/users",
            Query:  url.Values{"q": {q}, "page_size": {strconv.Itoa(pageSize)}},
            Page:   page, TotalPages: totalPages, Total: int(total), PageSize: pageSize,
        }),
    })
}
```

表头、每一行和空行 `colspan` 必须共用同一份 `canWrite` / 列定义；无写权限时操作列仍输出空单元格，保持列数稳定。`listFilters` 中搜索框可使用 `data-ui-list-search="users"`，筛选/显示列使用 `Popover`；只有操作按钮、没有搜索需求时不要使用 `FilterBar`，改用公共 `.ui-toolbar` 布局（详见 `ui-standards.md` 第 3 节）。即时搜索只过滤当前页已加载行；有匹配时隐藏不匹配行，零匹配时由公共 `list-filter.js` 在表格内显示“没有找到匹配的数据 / 请检查搜索内容，或清空搜索条件。”，提示区域复用 `.ui-empty-state.ui-empty-state--compact` 并带 `role="status"`、`aria-live="polite"` 供读屏器播报，清空输入后恢复全部行并同步批量选择状态。按 Enter 或提交筛选表单才会执行服务端查询，页面无需单独编写无结果提示。修改公共 `EmptyState` 的类名、结构或文案时，需同步检查 `list-filter.js` 并保留对应的 Playwright 结构/无障碍断言。

### 6.2 业务项目：BatchSelect + Pagination（成员列表）

```go
templ PersonList(data PersonListData) {
    @components.FilterBar(components.FilterBarProps{
        Action: "/persons",
        Left:   personToolbarLeft(data.CanWrite),
        Fields: personFilters(data),
    })
    @components.Card(components.CardProps{
        Class: "ui-list-card",
        Body:  personListCard(data),
    })
}

// 可写时 8 列：复选框 + 照片 + 姓名 + 编号 + 分组 + 成员类型 + 更新时间 + 操作
// 只读时 7 列：去掉复选框列；ColumnCount 必须显式传入
func personColumnCount(canWrite bool) int {
    if canWrite {
        return 8
    }
    return 7
}

templ personListCard(data PersonListData) {
    @components.DataTable(components.DataTableProps{
        ID:          "persons",
        ColumnCount: personColumnCount(data.CanWrite),
        Head:        personTableHead(data.CanWrite),
        Rows:        personTableRows(data.Rows, data.CanWrite),
        Empty:       len(data.Rows) == 0,
        EmptyContent: components.EmptyState(components.EmptyStateProps{
            Title: "没有符合条件的成员", Compact: true,
        }),
    })
    @components.ListFooter(components.ListFooterProps{
        Left: personBatch(data),
        Right: components.Pagination(components.PaginationProps{
            Action: "/persons", Query: data.Query, Page: data.Page, TotalPages: data.TotalPages,
            Total: int(data.Total), PageSize: data.PageSize,
        }),
    })
}

templ personTableHead(canWrite bool) {
    <tr>
        if canWrite {
            <th class="ui-check-col">
                @components.BatchSelectAll(components.BatchSelectAllProps{For: "persons-batch", Label: "全选本页"})
            </th>
        }
        <th>照片</th><th>姓名</th><th>编号</th><th>分组</th><th>成员类型</th><th>更新时间</th><th>操作</th>
    </tr>
}

templ personTableRows(rows []PersonRow, canWrite bool) {
    for _, row := range rows {
        <tr data-ui-row>
            if canWrite {
                <td class="ui-check-col">
                    @components.RowSelect(components.RowSelectProps{
                        For: "persons-batch", Name: "ids", Value: row.ID, Label: row.Name,
                    })
                </td>
            }
            <td class="ui-photo"><img src={ row.PhotoURL } alt={ row.Name }/></td>
            <td>{ row.Name }</td>
            <td><code>{ row.Code }</code></td>
            <td>{ row.GroupName }</td>
            <td>{ row.TypeLabel }</td>
            <td class="nowrap">{ row.UpdatedAt }</td>
            <td><a class="ui-link-btn" href={ templ.URL("/persons/" + row.ID) }>查看</a></td>
        </tr>
    }
}
```

关键点：表头与数据行全部由 `canWrite` 推导，`ColumnCount` 必须显式传入并与列定义保持一致，空行 `colspan` 使用该值。照片列必须真实输出 `<td>`，不能只在表头写“照片”。`ListFooter` 位于列表卡片内、`DataTable` 下方，左侧批量操作、右侧分页。

### 6.3 业务项目：标准表单页（Card + FormLayout + 卡片外 FormFooter）

```go
templ PolicyEditPage(data PolicyEditData) {
    @components.PageHeader(components.PageHeaderProps{
        Title: "新建同步策略", Description: "配置数据源、执行周期与并发数量。",
    })
    @components.Card(components.CardProps{
        Body: components.FormLayout(components.FormLayoutProps{
            ID:         "policy-form",
            Action:     "/policies",
            CSRFName:   "_csrf",
            CSRFValue:  data.CSRF,
            Errors:     data.Errors,
            Body:       policyFormBody(data),
        }),
    })
    @components.FormFooter(components.FormFooterProps{
        Form:        "policy-form",
        Title:       "保存策略",
        Hint:        "保存后下次执行生效。",
        SubmitLabel: "保存",
        CancelHref:  "/policies",
    })
}

templ policyFormBody(data PolicyEditData) {
    @components.FormSection(components.FormSectionProps{
        Index: "01", Title: "基本信息", Description: "策略名称与数据源。",
        Body: policyBasicFields(data),
    })
}

templ policyBasicFields(data PolicyEditData) {
    <div class="ui-form-grid">
        @components.FormField(components.FormFieldProps{
            Label: "策略名称", For: "policy-name", Required: true,
            Control: policyNameInput(data),
        })
        @components.FormField(components.FormFieldProps{
            Label: "并发数", For: "policy-concurrency", Optional: true,
            Control: policyConcurrencyInput(data),
        })
    </div>
}

templ policyNameInput(data PolicyEditData) {
    <input id="policy-name" name="name" type="text" value={ data.Name } required/>
}
```

关键点：`FormFooter` 必须放在 `Card` 之外、页面主容器最后一个流内元素，并通过 `Form: "policy-form"` 关联表单；不要使用 `FormLayout.Footer` 或把保存栏放进卡片。

### 6.4 业务项目使用 TaskProgress

服务端首屏：

```go
snap := taskview.ToSnapshot(snapshot) // snapshot 来自 platform/taskcenter.Manager.Get；Go 值，stats/errors 已保证非 nil
@components.TaskProgress(components.TaskProgressProps{
    Title:      "批量导入用户",
    TaskID:     taskID,
    StateURL:   "/admin/users/import/state?job=" + taskID,
    CancelURL:  "/admin/tasks/" + taskID + "/cancel?next=" + url.QueryEscape("/admin/users/import?job="+taskID),
    CancelCSRF: csrf,
    Initial:    snap,
})
```

状态接口 Handler（以 Base 任务中心或业务项目为例）：

```go
func (h *ImportHandler) State(w http.ResponseWriter, r *http.Request) {
    snap := taskview.ToSnapshot(h.tasks.Get(r.Context(), jobID, ownerID)) // 先校验归属与 module
    // 如果业务项目没有 taskview，可自行转换，但必须遵守同一 JSON 协议：
    // status 为七种公共值之一；stats/errors 空值写 [] 而不是 null。
    w.Header().Set("Content-Type", "application/json; charset=utf-8")
    w.Header().Set("Cache-Control", "no-store")
    _ = json.NewEncoder(w).Encode(snap)
}
```

### 6.5 业务项目加载公共 CSS / JavaScript

不需要手写任何 `<link>` 或 `<script>`。业务页面统一通过 `layouts.Shell` 输出：

```go
func (h *PageHandler) List(w http.ResponseWriter, r *http.Request) {
    body := components.Card(components.CardProps{Body: personList(data)})
    page := layouts.Shell(layouts.ShellProps{
        Title:        "人员管理",
        CurrentPath:  r.URL.Path,
        Site:         layouts.Site{Name: "示例应用", HomeURL: "/members"},
        User:         currentUser(r),
        Nav:          nav.Groups,
        ExtraStyles:  []assets.Style{{Href: "/app-static/project.css"}},
        ExtraScripts: []assets.Script{{Src: "/app-static/project.js"}},
        Body:         body,
    })
    page.Render(r.Context(), w)
}
```

并在业务项目的 `app.go` 挂载：

```go
mux.Handle("GET /webui/static/", static.Handler())
mux.Handle("GET /app-static/", appstatic.Handler())
```

## 7. Preview 与自动化测试

### 7.1 启动预览站

```bash
PREVIEW_ADDR=127.0.0.1:8099 go run ./webui/preview
```

Windows PowerShell：

```powershell
$env:PREVIEW_ADDR = "127.0.0.1:8099"
go run ./webui/preview
```

打开 `http://127.0.0.1:8099/`：

- 默认展示可写 8 列（含复选框）；
- `/?readonly=1` 展示只读 7 列，列数一致、无批量控件；
- `/#task` 的任务进度会轮询 `/preview/task-state`，演示 `running → succeeded + 部分失败`；
- `/#dialog` 的按钮通过公共 `dialog.js` 打开预览弹窗；
- `/standards/list`：标准列表页（带搜索筛选/显示列/批量/分页的列表 + 只有操作按钮的工具栏列表）；
- `/standards/detail`：标准详情页（页头、信息卡片、状态标签、关联记录 DataTable、底部返回保存栏）；
- `/standards/form?variant=short|long`：标准表单页（FormFooter 卡片外方式 B、长短表单、响应式与外部提交关联）；
- `/standards/dialog`：标准弹窗页（`DialogProps.Actions` 操作区、Body 内表单与 `form` 属性提交关联）。

Preview 只导入 `webui/...` 和标准库，不依赖 `internal/`。

### 7.2 Go 自动化测试

```bash
go test ./...
```

已覆盖：

- `webui/static`：HTMX 版本/SRI 与嵌入文件一致、`Asset` 指纹、路径穿越/目录/缺失/错误方法、缓存头；
- `webui/layouts`：公共 CSS/JS 只加载一次、`ExtraStyles/ExtraScripts` 只加载业务资源、旧 `/static/` 不存在、未登录 Logo；
- `webui/components`：`DataTable` 显式 `ColumnCount` 与空行 `colspan`、批量选择标记契约、分页窗口/每页切换/Query 保留、`TaskSnapshot` 空数组、部分失败文案、FilterBar ResetTitle；
- `webui/preview`：可写/只读列数、全部组件标记、静态资源、统一 JSON 接口、导出与提交重定向、`/standards/form` 长短表单结构与外部提交关联，以及 `/standards/list`、`/standards/detail`、`/standards/dialog` 标准页面结构和弹窗提交。
- `examples/externalapp`（`make test-external`）：外部模块展示的数据页/表单页使用公共 `FilterBar`、`ListFooter`、`Pagination`、`FormSection`、`FormField`、`FormFooter`，且不导入 Base `internal` 包。

### 7.3 Playwright 浏览器用例

`webui/preview/e2e/preview.spec.js` 共 23 条用例（原有 16 条，其中含 4 条 FormFooter 用例；标准页面 7 条，其中新增无障碍、圆角、短页/留白 3 条），与 `e2e/base-pages.spec.js` 9 条合计 32 条，覆盖：

1. 全选、半选、禁用行、已选计数、确认弹窗、提交后 Toast；
2. 批量操作保留提交按钮的 name/value；
3. 即时搜索过滤与批量状态联动；零匹配显示公共紧凑空状态（标题、说明、`role="status"` / `aria-live="polite"` 与 `colspan`）、批量控件禁用；清空后恢复行、批量计数与提交按钮；
4. 分页每页条数切换保留 Query 并更新总量；
5. 分页保留 Query；
6. 弹窗打开/关闭；
7. 任务进度轮询到“已完成 · 部分失败”和错误明细；
8. 只读 7 列一致且无批量控件；
9. 表单提交后 Toast；
10. Toast 三种语义色调区分；
11. 响应式布局下表格与 Shell 保持可用；
12. 无侧栏的已登录 Shell 在平板/手机宽度下顶部无异常空隙；
13. FormFooter 短表单位于卡片外、保持流内位置且左说明右按钮；
14. FormFooter 长表单滚动吸底到视口底部 12px、滚动到底部不遮挡最后一个字段；
15. 1440/1024/390/375/320px 下长短表单无水平溢出、移动端按钮换行且末尾不遮挡；
16. FormFooter 外部提交按钮通过 `form` 属性提交 `#standards-form`，携带 CSRF 与 variant；
17. 标准列表页：不额外包 `.page-mid`、搜索、零匹配空状态与恢复、筛选/显示列 Popover、批量选择联动、行内操作、分页，以及只有操作按钮、没有搜索框的工具栏列表；
18. 标准详情页：信息卡片、状态标签、关联记录 DataTable、仅含返回链接的底部操作栏；
19. 标准弹窗：`DialogProps.Actions` 操作区、Body 内 `FormField`/表单、通过 `form` 属性提交并显示 Toast；
20. 标准列表/详情/弹窗在 1440/1024/390/375/320px 下无页面横向溢出，弹窗与操作按钮保持在视口内；
21. 标准弹窗无障碍：`aria-labelledby` 标题关联、可访问名称、打开后焦点进入弹窗、Tab 不进入背景控件、Escape 关闭、操作按钮可见；
22. 普通卡片与列表卡片在桌面（9px）和移动端（10px）使用相同圆角；
23. 标准短页面不产生额外文档滚动，移动端列表页与详情页 `.wrap` 底部内边距一致（28px）。

`e2e/base-pages.spec.js` 共 9 条用例，由 `tests/uitestserver` 启动隔离的真实 Base 实例（固定测试管理员与无 `tasks:write` 的测试账号、预置 25 个备份文件、两个测试角色/用户、三条终态任务和两条运行中导入任务），覆盖：

24. 备份页：公共 `.ui-toolbar/.ui-toolbar-left` 顶部操作区、无额外包装卡片、`DataTable` 列表卡片、`ListFooter` 批量与分页、行内 `.ui-link-btn`/`.ui-link-btn--danger`、删除确认弹窗；
25. 系统设置页冻结回归：`.settings-shell`、分组卡片圆角、`.settings-savebar` 底部 12px 吸底、保存按钮尺寸、桌面/移动端无横向溢出；
26. 角色管理页：列表工具栏、新建/编辑表单 `FormSection` + `FormField` + `.ui-form-grid`、权限矩阵 `ColumnCount`/列数/行属性、只读系统角色、新建提交（HTMX）、删除按钮禁用状态与移动端无横向溢出；
27. 用户管理页：新建/编辑表单字段与 `FormFooter`、新用户真实提交与编辑保存、重置密码/修改角色弹窗的 `aria-labelledby`、`DialogProps.Actions` 位于 Body 外、通过 `form` 属性关联并完成提交；新增两类弹窗失败路径（422 仅替换 `#form-errors`、弹窗保持打开、输入/选择和值保留、取消可关闭）且不影响随后成功提交；
28. 任务中心：单一工具栏容器、列表即时搜索与 `data-ui-filter-text`、详情“基本信息/阶段事件”卡片、事件表、空事件 `EmptyState`、长任务标题/错误文本在 1440/390/375/320px 下不横向溢出；
29. 个人中心与审计日志：个人中心字段 `FormField` + 卡片外 `FormFooter`、审计列表即时搜索与数据行属性、移动端无横向溢出；
30. 用户、任务、备份页：390/375/320px 下 `.wrap` 底部内边距为 28px（`ListFooter` 不再额外增加留白）且无横向溢出；桌面短列表页无额外滚动；普通卡片与列表卡片圆角一致；
31. 真实列表即时搜索无结果：用户、任务、审计列表零匹配显示公共空状态与“请检查搜索内容，或清空搜索条件。”、清空恢复全部已加载行；用户批量选择在零匹配时清空计数并禁用全选/提交，清空后可重新勾选并启用；
32. 用户导入进度页：`TaskProgress` 运行中/已完成状态与进度、`FormFooter` 的“再导入一个文件”和“返回用户列表”链接行为、管理员可见取消任务、无 `tasks:write` 账号不渲染取消表单；390/375/320px 长页面吸底不与任务进度重叠、底部操作不挤压且无横向溢出。

运行方式（需要 Node，首次先在 `webui/preview` 执行 `npm ci`；`webServer` 会自动启动预览站和真实 Base 测试服务，默认使用 Playwright 自带 Chromium）：

```bash
cd webui/preview
npm ci
npx playwright install chromium
npx playwright test
# 或回到仓库根目录执行 make test-ui
```

本机已安装 Edge 时可设置 `PLAYWRIGHT_CHANNEL=msedge` 复用系统浏览器。GitHub Actions 的 `ui-test` 会执行同样的全量测试，失败时上传 `test-results` 截图与 `playwright-report` 报告。

## 8. 外部 Go Module 引用验证

`examples/externalapp` 是独立的 Go Module 外部接入示例（`replace github.com/hezhengyue/go-web-base => ../..`），只导入 Base 公开包，不导入 `internal/...`，不复制 Base 的 CSS/JS：

- `GET /admin/devices`：标准列表页，使用公共 `PageHeader`、`FilterBar`、`DataTable`（显式 `ColumnCount`）、`EmptyState`、`ListFooter`、`Pagination`；
- `GET /admin/devices/sync`：标准表单页，使用公共 `Card`、`FormLayout`、`FormSection`、`FormField`、`FormFooter`（卡片外，`Form:"device-sync-form"`）；
- `POST /admin/devices/sync`：提交同步任务并跳转任务中心，兼容设备名称字段。

已通过外部模块验证：

```bash
go mod tidy
go list -m all
go test ./...
go list -deps -test ./...
```

结果：外部模块可正常渲染 Shell、标准列表/表单组件、DataTable、BatchSelect、Pagination、TaskProgress；测试期只编译 `webui/assets`、`webui/components`、`webui/static`、`webui/layouts` 等公开包，未编译 Base 的 `internal/...` 业务包。外部模块 `go.mod` 仅新增 `github.com/a-h/templ` 与 `go-web-base` 两个直接 require。根目录 `make test-external` 会执行外部示例验证。

业务项目引用或升级正式版本时：

```bash
go get github.com/hezhengyue/go-web-base@v0.2.0  # 后续版本替换为实际 Tag
go mod tidy
go test ./...
```

## 9. 范围与后续迁移

Base 是唯一维护公共 UI 的仓库，不修改下游业务项目源码；后续迁移业务项目时：

1. 先阅读 `AGENTS.md` 与 `webui/docs/ui-standards.md`，按标准页面模板开发；
2. 业务项目 `go.mod` 在 Base 正式发布后引用 `github.com/hezhengyue/go-web-base` 的实际版本 Tag；
3. 删除各自本地的 layout/table/batch/pagination 实现；
4. 挂载 `/webui/static/` 与自己的 `/app-static/`；
5. 用 `webui/docs/README.md` 的组件 API 与 `webui/preview/` 标准示例接入同一套组件；
6. 补该项目的只读/可写表头列数（显式 `ColumnCount`）与任务接口转换测试，并执行 `make test-external` 或项目约定的外部验证。