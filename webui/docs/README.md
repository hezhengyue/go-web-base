# go-web-base 公共 UI（webui）

本目录是 `go-web-base` 唯一维护的一套公共 UI 实现。它同时服务：

- `go-web-base` 自身页面（通过 `platform/web/applayout` 做数据适配）；
- 后续接入的独立业务项目；
- `webui/preview` 组件预览站。

约束是硬性的：**一个仓库、一个 Go Module、一套 UI**。不允许新建 `go-web-ui` 仓库或第二个 Go Module，不允许业务项目复制 `webui` 里的 CSS、JavaScript、templ 或 Go 组件。

## 1. 目录结构

```text
go-web-base/
├── go.mod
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
│   │   └── e2e/preview.spec.js
│   └── docs/
│       └── README.md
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

模块路径已统一为 `github.com/hezhengyue/go-web-base`，全仓导入路径已同步；当前可引用版本为 `v0.1.1`，业务项目按实际 Tag 版本引用。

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
- `static.Scripts()`：`confirm.js`、`dialog.js`、`toast.js`、`submit.js`、`nav.js`、`menu.js`、`pagesize.js`、`list-filter.js`、`batch-select.js`、`task-progress.js`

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
| `PageHeader` | 页面标题区 | 可带 Actions |
| `Card` | 页面内容容器 | 业务页面统一用 Card，不手写 `div.ui-card` |
| `FilterBar` | 列表工具栏/筛选区 | 传入 `Left` 时渲染 `.ui-toolbar`：左侧放操作按钮（添加/导入/导出），右侧放无标签搜索与下拉；兼容旧的 Submit、Reset、ResetTitle |
| `ListToolbar` | 列表工具栏 | 支持即时搜索目标表 ID、数量文案、右侧操作 |
| `DataTable` | 表格 | 空行 `colspan` 从 `Head` 实际渲染的 `<th>` 数量自动推导，`ColumnCount` 仅作显式覆盖；配合 `Card Class:"ui-list-card"` 使用扁平列表卡片、浅灰表头竖线、勾选行浅蓝 |
| `BatchSelectAll` / `RowSelect` / `BatchSelect` | 全选、半选、批量提交 | 通过 `data-ui-batch-*` 作用域绑定，支持禁用行、过滤后重算；`Fixed: true` 固定底部操作条，`Actions` 支持多个批量动作（启用/停用/删除）与 `IconPath` 图标，危险动作渲染为红色描边按钮 |
| `Pagination` | 默认常驻分页 | 单行显示总量、每页条数下拉框（10/20/50/100 条/页）、页码与“前往 N 页”；当前页为白底蓝框，`PageSizeURL` 切换每页条数并保留筛选参数 |
| `ListFooter` | 列表底部栏 | 位于列表表格下方（非固定），左侧放 `BatchSelect` 批量操作，右侧放 `Pagination` |
| `PageSize` | 独立每页条数下拉 | 供非分页场景使用；标准列表分页已内置每页条数切换 |
| `ExportAction` | 导出入口 | 保留当前筛选 Query 时复制调用方 map 并去掉 page/page_size，不修改调用方入参 |
| `ImportPage` / `ImportForm` / `ImportSchema` | CSV 导入页 | 文件字段、模板下载、字段说明统一 |
| `FormLayout` / `FormSection` / `FormField` / `FormFooter` | 表单 | 统一 CSRF、错误落点 `#form-errors`、保存条 |
| `Dialog` | 弹窗/确认 | 只承担弹窗与确认，不承担普通页面错误布局 |
| `Toast` | 操作结果提示 | 成功/失败/警告统一语义 |
| `EmptyState` | 空状态/普通页面错误内容 | 与 Shell + PageHeader 组合 |
| `LoadingState` | 加载状态 | 支持行内模式 |
| `TaskProgress` | 后台任务进度 | 只认统一 `TaskSnapshot` JSON |

### 5.1 DataTable 不会自动数插槽里的列

`Head`、`Rows`、`Footer` 都是 `templ.Component` 插槽。`DataTable` 会把 `Head` 渲染一次并数出 `<th>` 个数，用它作为空状态行的 `colspan`；`ColumnCount` 只保留为兼容旧调用方的显式覆盖，业务页面不要手写列数。因此：

- 表头、每一行和批量栏 `colspan` 仍必须由同一份权限判断推导（表头是唯一真相）；
- 增删列不再需要同步修改一个魔法数字；
- 保留只读/可写两种列数的测试，防止表头与数据行错位。

### 5.2 错误页、Dialog、Toast 的边界

- 页面级错误：`Shell` + `PageHeader` + `EmptyState`（Base 的 `httpx.Error` 已按此实现；htmx 请求仍返回 `#form-errors` 片段）。
- 操作确认：`Dialog`（`confirm.js` 也用同一套 `<dialog>` 样式）。
- 操作结果：`Toast`。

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

### 6.1 go-web-base：PageHeader + Card + DataTable（用户列表）

```go
package users

import (
    "net/url"
    "strconv"

    "github.com/hezhengyue/go-web-base/webui/components"
)

templ List(rows []UserRow, q string, pageSize, page, totalPages int, canWrite bool) {
    @components.PageHeader(components.PageHeaderProps{
        Title:       "用户管理",
        Description: "管理账号、状态、角色和登录安全。",
    })
    @components.Card(components.CardProps{
        Body: listCard(rows, q, pageSize, page, totalPages, canWrite),
    })
}

templ listCard(rows []UserRow, q string, pageSize, page, totalPages int, canWrite bool) {
    @components.FilterBar(components.FilterBarProps{
        Action: "/admin/users",
        Fields: listFilters(q, pageSize),
        SubmitLabel: "筛选",
        ResetHref:   "/admin/users",
    })
    @components.DataTable(components.DataTableProps{
        ID:          "users",
        Head:        userTableHead(),
        Rows:        userTableRows(rows, canWrite),
        Empty:       len(rows) == 0,
        EmptyContent: components.EmptyState(components.EmptyStateProps{
            Title: "没有符合条件的用户", Compact: true,
        }),
    })
    @components.Pagination(components.PaginationProps{
        Action: "/admin/users",
        Query:  url.Values{"q": {q}, "page_size": {strconv.Itoa(pageSize)}},
        Page:   page, TotalPages: totalPages, Total: int(total), PageSize: pageSize,
    })
}
```

`userTableHead` 输出 7 个 `<th>`，`userTableRows` 每一行也必须稳定输出 7 个 `<td>`（无写权限时操作列输出空单元格，而不是少一列）。

### 6.2 业务项目：BatchSelect + Pagination（成员列表）

```go
templ PersonList(data PersonListData) {
    @components.PageHeader(components.PageHeaderProps{
        Title: "成员管理", Description: "维护成员信息与照片。",
    })
    @components.Card(components.CardProps{
        Body: personListCard(data),
    })
}

// 可写时 8 列：复选框 + 照片 + 姓名 + 编号 + 分组 + 成员类型 + 更新时间 + 操作
// 只读时 7 列：去掉复选框列
func personColumnCount(canWrite bool) int {
    if canWrite {
        return 8
    }
    return 7
}

templ personListCard(data PersonListData) {
    @components.FilterBar(components.FilterBarProps{
        Action: "/persons", Fields: personFilters(data), SubmitLabel: "筛选", ResetHref: "/persons",
    })
    @components.DataTable(components.DataTableProps{
        ID:          "persons",
        // 可选：显式覆盖自动推导出的列数（一般不需要）。
        ColumnCount: personColumnCount(data.CanWrite),
        Head:        personTableHead(data.CanWrite),
        Rows:        personTableRows(data.Rows, data.CanWrite),
        Footer:      nil,
        Empty:       len(data.Rows) == 0,
    })
    @components.ListFooter(components.ListFooterProps{
            Left: batch,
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
            <td><a class="btn secondary" href={ templ.URL("/persons/" + row.ID) }>查看</a></td>
        </tr>
    }
}

```

关键点：表头与数据行全部由 `canWrite` 推导，空行 `colspan` 由表头自动得出。照片列必须真实输出 `<td>`，不能只在表头写“照片”。`ListFooter` 位于列表卡片内、表格下方，左侧批量操作、右侧分页。

### 6.3 业务项目：ListToolbar + FormLayout（策略编辑）

```go
templ PolicyEditPage(data PolicyEditData) {
    @components.PageHeader(components.PageHeaderProps{
        Title: "新建同步策略", Description: "配置数据源、执行周期与并发数量。",
    })
    @components.ListToolbar(components.ListToolbarProps{
        Title: "策略配置", CountText: "共 3 项", Actions: policyToolbarActions(),
    })
    @components.Card(components.CardProps{
        Body: components.FormLayout(components.FormLayoutProps{
            Action:     "/policies",
            CSRFName:   "_csrf",
            CSRFValue:  data.CSRF,
            Errors:     data.Errors,
            Body:       policyFormBody(data),
            Footer: components.FormFooter(components.FormFooterProps{
                Title: "保存策略", Hint: "保存后下次执行生效。", SubmitLabel: "保存", CancelHref: "/policies",
            }),
        }),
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
- `/standards/form?variant=short` 与 `/standards/form?variant=long` 是 FormFooter 标准验证页，用于浏览器验收卡片外保存栏、长/短表单、响应式与外部表单提交关联。

Preview 只导入 `webui/...` 和标准库，不依赖 `internal/`。

### 7.2 Go 自动化测试

```bash
go test ./...
```

已覆盖：

- `webui/static`：HTMX 版本/SRI 与嵌入文件一致、`Asset` 指纹、路径穿越/目录/缺失/错误方法、缓存头；
- `webui/layouts`：公共 CSS/JS 只加载一次、`ExtraStyles/ExtraScripts` 只加载业务资源、旧 `/static/` 不存在、未登录 Logo；
- `webui/components`：`DataTable` 自动列数/`colspan`、批量选择标记契约、分页窗口/每页切换/当前范围与 Query 保留、`TaskSnapshot` 空数组、部分失败文案、FilterBar ResetTitle；
- `webui/preview`：可写/只读列数、全部组件标记、静态资源、统一 JSON 接口、导出与提交重定向，以及 `/standards/form` 长短表单结构与外部提交关联。

### 7.3 Playwright 浏览器用例

`webui/preview/e2e/preview.spec.js` 共 16 条用例，覆盖：

1. 全选、半选、禁用行、已选计数、确认弹窗、提交后 Toast；
2. 批量操作保留提交按钮的 name/value；
3. 即时搜索过滤与批量状态联动；
4. 分页每页条数切换保留 Query 并更新总量/范围；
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
16. FormFooter 外部提交按钮通过 `form` 属性提交 `#standards-form`，携带 CSRF 与 variant。

运行方式（需要 Node，首次先在 `webui/preview` 执行 `npm ci`；默认使用本机 Edge，`webServer` 会自动启动预览站）：

```bash
cd webui/preview
npm ci
npx playwright test
# 或回到仓库根目录执行 make test-ui
```

若本机没有 Edge，可设置 `PLAYWRIGHT_CHANNEL=chrome` 或使用 Playwright 自带浏览器。

## 8. 外部 Go Module 引用验证

已用临时外部模块（`replace github.com/hezhengyue/go-web-base => 本地路径`）验证：

```bash
go mod tidy
go list -m all
go test ./...
go list -deps -test ./...
```

结果：外部模块可正常渲染 Shell、DataTable、BatchSelect、Pagination、TaskProgress；测试期只编译 `webui/assets`、`webui/components`、`webui/static`、`webui/layouts`，未编译 Base 的 `internal/...` 业务包。外部模块 `go.mod` 仅新增 `github.com/a-h/templ` 与 `go-web-base` 两个直接 require。

业务项目引用或升级正式版本时：

```bash
go get github.com/hezhengyue/go-web-base@v0.1.1  # 后续版本替换为实际 Tag
go mod tidy
go test ./...
```

## 9. 本轮范围与后续迁移

本轮只修改 `go-web-base`，未改动任何下游业务项目。后续迁移业务项目时：

1. 业务项目 `go.mod` 在 Base 正式发布后引用 `github.com/hezhengyue/go-web-base` 的实际版本 Tag；
2. 删除各自的本地 layout/table/batch/pagination 实现；
3. 挂载 `/webui/static/` 与自己的 `/app-static/`；
4. 用本文件示例接入同一套组件；
5. 补该项目的只读/可写表头列数与任务接口转换测试。