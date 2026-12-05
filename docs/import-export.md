# 导入与导出基础能力

这份文档面向"要新增一个业务模块，需要 CSV 导入或导出"的场景。Base 只提供三块
通用能力，业务语义（表头、必填项、重复处理、事务）全部留在业务模块里：

```
业务模块（persons / devices / faces …）
  ├─ handler.go   接收上传 → 建任务 → 跳转到进度页
  ├─ import.go    csvx 读文件 → 逐行校验 → 写库 → jobs 报进度
  ├─ export.go    csvx 写文件 → HTTP 下载
  └─ *.templ      引入 components.TaskProgress
        │
        ├── internal/platform/csvx      CSV 读写、编码、BOM、公式注入防护
        ├── internal/platform/jobs      任务状态、进度、统计、错误
        └── internal/web/components     通用进度组件 + static/task-progress.js
```

参考实现只有一处：`internal/auditview/handler.go` 的导出。Base 没有示例业务
导入模块，业务侧第一次接入时按本文的清单逐项接线。

---

## 1. csvx：CSV 读写

路径：`internal/platform/csvx/read.go`、`write.go`。

### 读取

```go
f, err := r.FormFile("file")
if err != nil { /* 没有文件 */ }
defer f.Close()

reader, err := csvx.NewReader(f, csvx.ReaderOptions{
    Encoding: csvx.UTF8, // 用户选了 GBK 就传 csvx.GBK
    // Delimiter 默认逗号；分号表填 ';'
})
if err != nil { /* 编码不支持 */ }

header, err := reader.Header()          // 已去 BOM 与首尾空白
nameCol := csvx.ColumnIndex(header, "姓名")
if nameCol < 0 { /* 缺列，直接报错，不要猜列序 */ }

for {
    rec, err := reader.Read()
    if err == io.EOF { break }
    if err != nil {
        // encoding/csv 的解析错误：引号不配对、列数不一致等。
        // 整个文件已经不可信，应当 Fail 任务并返回，不要继续导后面的行。
        break
    }
    line := reader.Line()               // 物理行号，可直接回给用户
    _ = line
}
```

要点：

- **编码必须显式给**。不做自动探测，猜错就是把整列中文变成乱码且没有提示。
  UTF-8 与 GBK（中文 Excel「另存为 CSV」的常见产物）是仅有的两种。
- **行号来自 `FieldPos`**，引号内换行之后的记录也能报出正确的物理行号，
  错误提示"第 37 行姓名不能为空"才对得上用户看到的内容。
- 解析是 `encoding/csv` 的严格模式（`LazyQuotes=false`）。列数不齐会直接
  报错，而不是静默丢半列。
- 表头归一化只做去空白、去 BOM；大小写不敏感匹配用 `csvx.ColumnIndex`。
- 选 GBK 但文件实际不是 GBK 时，`Read` 会返回 `encoding` 错误。不要把底层
  错误直接丢给用户，统一提示"文件编码不是 GBK，请另存为 CSV (UTF-8) 或重新选择编码"。
- `encoding/csv` 不限制单字段长度，32 MiB 的文件理论上可以是一行。业务校验里
  要限制字段长度（例如姓名 ≤64 字符），否则一个畸形文件就能占住内存。

### 写出

```go
w.Header().Set("Content-Type", "text/csv; charset=utf-8")
w.Header().Set("Content-Disposition",
    `attachment; filename="`+csvx.SanitiseFilename("persons-20261205", "csv")+`"`)
w.Header().Set("Cache-Control", "no-store")

cw, err := csvx.NewWriter(w, csvx.WriterOptions{})
if err != nil { /* 500 */ }
_ = cw.Write([]string{"姓名", "部门"})          // 首行写表头
for _, row := range rows {
    _ = cw.Write([]string{row.Name, row.Dept}) // 每格自动 SafeCell
}
if err := cw.Flush(); err != nil { /* 记日志，此时响应已经开始，不能再改状态码 */ }
```

要点：

- **UTF-8 BOM 自动写**（惰性：只有真的写了记录才补，空导出不会留下 3 字节
  文件）。Excel 双击才不乱码。
- **`Write` 会自动做 `SafeCell`**：以 `=` `+` `@`、制表符、回车、换行开头的
  单元格前加单引号，防止 Excel 当成公式执行；减号开头且整串是合法数值的
  （`-5`、`-1.5`）原样保留，否则导出的数值列会变成文本、排序求和失效，
  `-2+3` 这类混运算符的仍然转义。`WriteRaw` 跳过处理，只用于程序自己生成的
  时间戳、计数。
- 中文、逗号、引号、换行的转义交给 `encoding/csv`，不要自己写替换逻辑。
- 文件名走 `SanitiseFilename`，把中文和引号压成 ASCII，避免
  `Content-Disposition` 解析出意外文件名。

### 明确不做

- 不解析 XLS / XLSX。上传时识别文件头，提示用户"另存为 CSV"，Base 不引
  Excel 工作簿依赖。
- 不自动识别编码，不做"宽松引号"修复。
- 不限制导出条数。上限是业务决定：审计日志自己限制 20000 条，人员模块可以
  分页流式导出，csvx 不掺和。

---

## 2. jobs：轻量后台任务

路径：`internal/platform/jobs/jobs.go`、`manager.go`。

它不是任务中心，也不是调度器：没有历史查询、没有重试、没有持久化，只回答
"这个任务跑到哪了、成了多少、错在哪几行"。

### 业务侧用法

```go
// 1) 接收上传：只做"存文件 + 建任务"，立刻返回，不在这里跑循环
// total 是总行数，未知时传 0（进度页改为只显示已处理条数）。
id, err := h.jobs.Start("persons", ownerID, total)
if errors.Is(err, jobs.ErrTooManyRunning) { /* 429 或提示稍后再试 */ }

// 2) 起 goroutine 跑真正的导入
go func() {
    // 必须 recover：goroutine 里未捕获的 panic 会直接杀掉整个进程，
    // 不只是这个任务失败。recover 之后记得把任务标失败。
    defer func() {
        if rec := recover(); rec != nil {
            _ = h.jobs.Fail(id, fmt.Sprintf("导入异常：%v", rec))
            h.log.Error("persons import panic", "error", rec)
        }
    }()
    stats := []jobs.Stat{
        {Key: "created", Label: "新增"},
        {Key: "updated", Label: "更新"},
        {Key: "skipped", Label: "跳过"},
    }
    for i, row := range rows {
        if msg := validate(row); msg != "" {
            _ = h.jobs.AddError(id, row.Line, msg)
            stats[2].Value++
        } else if err := upsert(row); err != nil {
            _ = h.jobs.Fail(id, "写库失败："+err.Error())
            return
        } else {
            stats[0].Value++
        }
        _ = h.jobs.Progress(id, i+1)
        if (i+1)%100 == 0 { // 统计每 100 行刷一次，不必每行复制切片
            _ = h.jobs.SetStats(id, stats)
        }
    }
    _ = h.jobs.SetStats(id, stats)
    _ = h.jobs.Finish(id)
}()
```

### 接口

| 方法 | 说明 |
| --- | --- |
| `New(Options)` | `TTL`（默认 30 分钟）、`MaxRunning`（默认 8）、`MaxErrors`（默认 100）、`StaleAfter`（默认 2 小时，负数关闭） |
| `Start(module, ownerID, total) (string, error)` | 登记任务，返回 ID；超过并发上限返回 `ErrTooManyRunning` |
| `Progress(id, done)` | 已处理条数，自动夹在 `0..total` |
| `SetStats(id, []Stat)` | 整体替换统计项，避免并发累加写出半截数据 |
| `AddError(id, line, message)` | 记录按行错误；超过 `MaxErrors` 只累计 `ErrorTotal` |
| `Finish(id)` / `Fail(id, message)` | 收尾；已结束的任务再更新返回 `ErrFinished` |
| `Lookup(id, ownerID) (Snapshot, bool)` | 只返回本人的任务，其他人的 ID 一律当作不存在 |
| `Purge()` / `Len()` | 主动清理过期任务、查看内存中任务数 |

`Snapshot` 的 JSON 字段就是进度组件消费的契约：

```json
{
  "id": "kR3x...", "module": "persons", "status": "running",
  "total": 5000, "done": 1200,
  "stats": [{"key": "created", "label": "新增", "value": 1180}],
  "errors": [{"line": 37, "message": "手机号格式不正确"}],
  "error_total": 20,
  "created_at": "...", "updated_at": "..."
}
```

`status` 只有 `running` / `succeeded` / `failed` 三个值。`succeeded` 表示任务
正常跑完，不代表每行都成功——逐行结果看 `stats` 与 `errors`。

### 边界（必须知道）

- **内存存储，进程重启即丢**。不承诺断点续跑，恢复后进度页会显示"任务状态已
  失效"。数据一致性由业务模块自己的事务保证。
- 已完成任务超过 TTL 自动清理；运行中的任务不会因 TTL 被删。
- **卡死兜底**：running 任务超过 `StaleAfter` 没有任何 `Progress` / `SetStats` /
  `AddError` 更新，会被自动标记为 `failed`（错误信息"任务长时间没有进展"）并释放
  `MaxRunning` 名额。业务在循环里必须持续刷进度；确实要跑几小时的模块把
  `StaleAfter` 调大。
- `Lookup` 只按 `ownerID` 过滤。**模块级权限要在 HTTP 层再判一次**（见第 4 节）。

---

## 3. 任务进度组件

路径：`internal/web/components/task_progress.templ`、
`internal/web/static/task-progress.js`、样式在 `app.css` 的 `.task-progress` 段。

业务页面里这样用：

```go
components.TaskProgress(components.TaskProgressData{
    Title:    "人员导入",
    TaskID:   taskID,
    StateURL: "/persons/import/jobs/" + taskID,
    Total:    total,
    Stats: []jobs.Stat{{Key: "created", Label: "新增"}, {Key: "failed", Label: "失败"}},
    Hint:     "可以关闭页面，任务会在后台继续执行。",
})
```

页面 `<head>` 里要引入脚本（和 app.css 一样走指纹地址）：

```go
<script src={ static.Asset("task-progress.js") } defer></script>
```

`layouts.Layout` 只加载全站通用脚本，**不会**自动引入 `task-progress.js`；
使用组件的页面必须自己加这一行，且只在实际使用组件的页面加，避免全站多一个
4 KB 请求。漏了这行不会报错，但进度条会永远停在 0%。

脚本行为：

- 每 1 秒 `GET` 一次 `data-state-url`，`Accept: application/json`，same-origin。
- 网络失败指数退避（最长 10 秒一次），不弹错误打扰用户。
- `404` / `403` 一律显示"任务状态已失效"，不区分过期还是无权限。
- 页面切到后台时放慢到 2 秒一次，回到前台立刻补一次。
- `status` 离开 `running` 后停止轮询；切回前台时不会叠出第二条轮询链
  （请求在途时 `resume()` 直接跳过）。

脚本只在加载时扫描一次 `[data-task-progress]`，所以进度卡片必须**整页渲染**。
如果用 htmx 局部替换把卡片换进 DOM，新卡片不会被初始化，需要业务自己在
`htmx:afterSwap` 后重新触发（当前没有提供手动初始化 API，建议直接整页跳转）。

组件只认 `status/total/done/stats/errors/error_total`，不认识 `created`、
`updated`、`skipped` 这些业务字段——换业务不用改组件。

---

## 4. 任务状态接口的契约

业务模块要提供的接口（示例路径 `/persons/import/jobs/{id}`）：

```go
func (h *Handler) importJob(w http.ResponseWriter, r *http.Request) {
    s := ctxutil.Session(r.Context())
    if !s.HasPermission(rbac.PermPersonsRead) { // 1) 模块权限（管理包含查看）
        http.Error(w, "禁止访问", http.StatusForbidden)
        return
    }
    snap, ok := h.jobs.Lookup(r.PathValue("id"), s.UserID) // 2) 归属
    if !ok || snap.Module != "persons" {                    // 3) 模块匹配
        http.Error(w, "任务不存在", http.StatusNotFound)
        return
    }
    w.Header().Set("Content-Type", "application/json; charset=utf-8")
    w.Header().Set("Cache-Control", "no-store")
    _ = json.NewEncoder(w).Encode(snap)
}
```

三条缺一不可：

1. 中间件已保证登录（`middleware.Require`），处理器再判模块权限；
2. `Lookup(id, ownerID)` 挡住"知道别人任务 ID 就能看"的情况；
3. `Module` 比对挡住跨模块串用 ID。

`404` 与 `403` 对前端语义相同，不必让外部从状态码推断任务是否存在。

---

## 5. 接线清单

新增一个导入/导出模块时按这张表逐项过。标"按需"的不一定每次都要改。

| 位置 | 需要做的事 |
| --- | --- |
| `internal/app/app.go` | 注册路由：`GET /xxx/import`（write 权限）、`POST /xxx/import`、`GET /xxx/import/jobs/{id}`、`GET /xxx/export`；把导入 POST 的路径加进 `bodyLimits` 并给 `cfg.ImportBodyBytes` |
| 上传中间件 | 已由 `bodyLimits` 统一处理：只有 `POST + multipart` 且路径登记的请求才放宽到 32 MiB，其余仍是 1 MiB；超时窗口 30 秒 |
| `internal/platform/rbac` | 导出用现有 `xxx:read`，导入必须用 `xxx:write`；不要为导入新造权限点 |
| `internal/web/layouts/nav.go` | 按需：新增顶级菜单才动，子页面不加菜单 |
| `internal/web/labels` | 动作名（`import` / `export`）、目标类型、模块名，审计页直接显示 |
| `internal/platform/security` + 审计写入 | 审计 `detail` 里只放聚合统计（导入 5000、新增 4800、失败 200），**不要逐行写审计** |
| `internal/web/flash` | 按需：用跳转提示时加一条消息码 |
| 页面 | 导入入口（表单 `enctype="multipart/form-data"`）、导出按钮、CSV 模板下载；进度页放 `components.TaskProgress` |
| 静态资源 | 进度页引入 `static.Asset("task-progress.js")` |

### 上传大小与超时

- 普通请求体 1 MiB；`bodyLimits` 里登记过的路由用自己的上限。
- 图片上传用 `cfg.UploadBodyBytes`（默认 3 MiB），CSV 导入用
  `cfg.ImportBodyBytes`（默认 32 MiB）。
- 放宽只对 `POST + multipart/form-data` 生效。不要让非 multipart 的 JSON
  请求也吃到 32 MiB。
- **导入 POST 应当快速返回**（存文件 + `jobs.Start`），循环跑在后台。这样
  30 秒的上传窗口足够；如果坚持在 POST 里跑完整个导入，长任务会被
  `WriteTimeout` 截断，而且用户看不到进度。
- 单文件大小还要在 handler 里再校验一次（`http.MaxBytesReader` 只是第一道
  闸，`FormFile` 之后仍应检查 `header.Size`）。
- **32 MiB 是上限，不是目标**。上传窗口 30 秒、`http.Server.ReadTimeout` 60 秒，
  32 MiB 只有在客户端上行 ≥1.1 MB/s 时才传得完；一万行人员表通常 1–2 MiB，
  不受影响。真要支持更大的文件，必须同时调大 `RequestTimeoutWithUpload` 的
  upload 参数和 `ReadTimeout`，只改 `ImportBodyBytes` 没用。

### 审计怎么写

一次导入只写一条审计：

```
event_type = "xxx" / module = "persons" / action = "import"
target_type = "import" / target_id = 任务 ID
detail = {"total":5000,"created":4800,"failed":200}
```

导出一条审计带筛选条件与条数。逐行写审计会让审计表在几分钟内涨到几十万行，
既拖慢列表也失去可读性。

---

## 6. 自测清单

- 上传一个 0 行、只有表头的文件：任务应为 `succeeded`，统计全 0。
- 上传一个缺列的文件：应直接报"缺少 XX 列"，不建任务。
- 上传一个 40 MiB 的文件：应返回 413，不是 500，也不是把进程内存打满。
- 上传 GBK 编码的文件并显式选 GBK：中文列名与内容正确。
- 任务跑到一半刷新页面：进度条继续，不重复建任务。
- 用别人的任务 ID 请求状态接口：404。
- 无模块权限的账号请求状态接口：403。
- 导入中途杀掉进程：页面提示任务失效，数据库里不留半条脏数据（事务）。
