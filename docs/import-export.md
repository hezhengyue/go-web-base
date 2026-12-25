# 导入与导出基础能力

这份文档面向"要新增一个业务模块，需要 CSV 导入或导出"的场景。**字段与表头的
统一规范见 [csv-schema.md](csv-schema.md)**：一层 `csvschema` 定义字段、方向、
别名、必填列，导出/导入/模板都从它派生。下面的清单是在此基础上接线的顺序。

```
业务模块（persons / devices / faces …）
  ├─ schema.go    csvschema.Schema：字段、表头、别名、方向、示例、转换
  ├─ handler.go   接收上传 → 建任务 → 跳转到进度页
  ├─ import.go    csvx 读文件 → csvschema 映射 → 逐行校验 → 写库 → jobs 报进度
  ├─ export.go    csvschema.ExportRow → csvx 写文件 → HTTP 下载
  └─ *.templ      引入 components.TaskProgress
        │
        ├── internal/platform/csvx      CSV 读写、编码、BOM、公式注入防护
        ├── internal/platform/csvschema 字段定义、表头映射、模板、导出表头
        ├── internal/platform/jobs      任务状态、进度、统计、错误
        ├── internal/web/middleware    上传路由的体积/超时放宽（UploadPolicy）
        └── webui/components            通用进度组件 + webui/static/js/task-progress.js
```

参考实现有两处：`internal/auditview/handler.go` 的 CSV 导出，以及用户模块的
批量导入 + 导出（`internal/users/import.go`、`internal/users/export.go`、
`import.templ`，含任务、进度页、SMTP 发信与失败回滚，见第 7 节）。新增业务
模块时按本文清单逐项接线。

---

## 1. csvx：CSV 读写

路径：`internal/platform/csvx/read.go`、`write.go`。

### 读取

```go
f, err := r.FormFile("file")
if err != nil { /* 没有文件 */ }
defer f.Close()

reader, err := csvx.NewReader(f, csvx.ReaderOptions{
    Encoding: csvx.UTF8, // 用户选了 GBK / UTF-16 就传对应常量
    // Delimiter 默认逗号；分号表填 ';'
})
if err != nil { /* 编码不支持，或 BOM 与显式编码冲突 */ }

header, err := reader.Header()          // 已去 BOM 与首尾空白
nameCol := csvx.ColumnIndex(header, "姓名")
if nameCol < 0 { /* 缺列，直接报错，不要猜列序 */ }

for {
    rec, err := reader.Read()
    if err == io.EOF { break }
    if err != nil {
        var pe *csvx.ParseError
        if errors.As(err, &pe) {
            // pe.Line / pe.Column / pe.StartLine / pe.Reason 都是结构化的，
            // 直接把 pe.Error()（中文）回给用户，不要再正则解析英文。
            _ = h.jobs.AddError(id, pe.Line, pe.Reason)
        }
        // 整个文件已经不可信，应当 Fail 任务并返回，不要继续导后面的行。
        break
    }
    line := reader.Line()               // 物理行号，可直接回给用户
    _ = line
}
```

> 新模块不要像上面这样手写 `ColumnIndex`。字段一多，表头、别名、必填、导出顺序
> 就会散成好几份。用 `csvschema.Schema.MapHeaders(header)` 一次拿到映射与忽略列，
> 再逐行 `Mapping.Row(rec)` 取归一化后的值，见 [csv-schema.md](csv-schema.md)。
> 这里保留 `ColumnIndex` 是因为 csvx 本身不依赖字段定义，仍可用于一次性脚本。

支持四种编码：

| 常量 | 典型来源 | BOM 处理 |
| --- | --- | --- |
| `csvx.UTF8` | 本项目导出、现代工具 | 有 `EF BB BF` 就剥掉 |
| `csvx.GBK` | 中文 Windows Excel「另存为 CSV」 | 不剥（GBK 文件不会带 UTF BOM） |
| `csvx.UTF16LE` | Windows Excel「另存为 Unicode 文本」 | 剥 `FF FE`，无 BOM 也按 LE 解 |
| `csvx.UTF16BE` | 少数导出工具 | 剥 `FE FF`，无 BOM 也按 BE 解 |

两种用法二选一：

- **能问用户就问**：管理端有明确的编码选项时，显式传 `Encoding`，不猜；
  选了编码后用 `csvx.ValidateEncoding(data, enc)` 复核内容与 BOM，避免"选了 GBK
  却传了 UTF-8"变成新的静默错解。
- **不方便问就让 csvx 猜**：`csvx.Detect(sample)` 返回 `(Encoding, delimiter)`，
  先看 BOM，再看无 BOM 的 UTF-16 零字节分布，再试 UTF-8 合法性，最后回落 GBK。
  这是**样本级**启发式：样本同时符合 UTF-8 与 GBK 时仍按 UTF-8 返回，样本末尾
  被截断也不会报错。它只适合预览、脚本等"猜错也能重来"的场景，**禁止用于会写
  数据库的正式导入入口**。
- **手里是完整文件时用 `csvx.DetectFull(data)`**：返回 `(Encoding, delimiter, error)`，
  按整份内容判定，不留"样本截断"的口子。除了识别编码，还会区分四种情况：
  整份 UTF-8 与 GBK 都合法 → `ErrEncodingAmbiguous`；末尾不完整但整份仍能按
  GBK 完整解码 → `ErrEncodingAmbiguous`（可能是正常 GBK，也可能是截断的 UTF-8）；
  末尾不完整且 GBK 也解不通 → `ErrEncodingTruncatedUTF8`（提示文件不完整）；
  UTF-8、GBK 都解不通 → `ErrEncodingUnreadable`。用户导入用它，因为这个入口
  已经把文件整份读进内存（≤16MiB）。
- **BOM 不是免检章**：带 UTF-8 BOM 的文件仍会校验 BOM 之后的全部字节，`EF BB BF`
  后面跟着非法字节同样报 `ErrEncodingUnreadable`，不会把它们当 UTF-8 交给业务层。
- **UTF-16 解码前严格校验**：字节数必须是偶数，高/低代理项必须成对，孤立代理项
  报 `ErrEncodingInvalidUTF16`。`x/text` 的 UTF-16 解码器遇到这些情况会输出
  U+FFFD（`�`）而不返回错误，解码后再查已经来不及——`�` 是合法 UTF-8，会直接
  入库。合法的 Emoji 代理对不受影响；`DetectFull` 与 `ValidateEncoding` 都执行
  这条校验，带 BOM / 不带 BOM、自动识别 / 显式选择都覆盖。
- **NUL 统一拒绝**：UTF-8（含 BOM）与 GBK 路径只要出现 `0x00` 就报
  `ErrEncodingHasNUL`，避免自动识别与手动选择行为不一致。UTF-16 的 `0x00` 是
  编码本身的一部分，不走这条检查。

`csvx.Detect` 的边界：GBK 与 UTF-8 对纯 ASCII 内容无法区分（但解码结果一致，
不影响解析）；用非 GBK 的其它中文编码（Big5、GB18030 独有字符）可能误判，
这类场景仍应显式指定编码。`DetectFull` 不会再因为"样本只有 ASCII、后面才有
GBK 中文"而误判成 UTF-8，也不会静默处理 UTF-8/GBK 双合法文件。**正式导入入口
一律用 `DetectFull`，不要用 `Detect`。**

`DetectFull` 会处理两类客观歧义：

1. **整份文件双合法**：例如 GBK 的「隆」= `C2 A1`，在 UTF-8 里是「¡」；两种解码
   都成功，但姓名完全不同。
2. **末尾不完整、GBK 又能完整解释**：例如 GBK「唷」= `E0 A1`，文件末尾没有换行
   时，去掉尾部后剩下的内容也合法。即使前面出现过"合法 UTF-8 字节"也不能当
   证据——GBK「隆」`C2 A1` 本身就是合法 UTF-8「¡」；整份 GBK「隆唷」
   （`C2 A1 E0 A1`）就是既能解释成 GBK、又像"截断的 UTF-8"。

这两类都返回 `ErrEncodingAmbiguous`，不做字频统计去猜，调用方必须让用户明确
选择 UTF-8 或 GBK（用户导入的上传页已提供「文件编码」下拉框）。纯 ASCII 文件
不受影响；只要 GBK 也解不通，末尾不完整才按"文件被截断"报错。

无法可靠区分的编码（Big5、Shift-JIS 等）仍应让用户显式选择编码，不要靠猜。

UTF-16 示例（Windows Excel 的「Unicode 文本」是 UTF-16LE + Tab 分隔）：

```go
reader, err := csvx.NewReader(f, csvx.ReaderOptions{
    Encoding:  csvx.UTF16LE,
    Delimiter: '\t', // Unicode 文本用 Tab 分列，不指定会把整行当成一列
})
if err != nil { /* BOM 是 BE 却选了 LE，会在这里报错 */ }
```

不要手工剥 BOM 或自己写 UTF-16 解码：`NewReader` 已经把 BOM 处理、编码转换和
「BOM 与显式编码不一致」的报错做完了。BOM 不一致时返回的是中文错误，直接展示
即可，例如「文件带 UTF-16 BE BOM，与指定的 utf-16le 不一致」。

但 `NewReader` 是流式低层入口，**不校验内容是否真的是该编码**：它不会为 UTF-16
检查长度和代理项，损坏的文件会被解成「�」。读取用户上传或外部生成的完整文件时，
必须先对整份 `[]byte` 调用 `DetectFull`，再用 `ValidateEncoding(data, enc)` 复核，
最后才按这个编码构造 `NewReader`。`internal/users` 的导入流程就是这样接的。

### 严格与宽松解析

默认是 `encoding/csv` 的严格模式（`LazyQuotes=false`）：引号不闭合、引号外出现
裸引号、列数与表头不一致都会报错。**这是默认值，也是大多数导入应该保持的行为**，
因为宽松解析会把格式错误悄悄吞掉，可能把两行内容拼进一个字段。

只有确认文件来自不规范导出工具、且业务能接受"尽量读进来"时才显式开启：

```go
reader, err := csvx.NewReader(f, csvx.ReaderOptions{
    Encoding:   csvx.UTF8,
    LazyQuotes: true, // 只在明确需要时开
})
```

开启后 `"x"y` 这类字段不再报错，而是保留原始引号字符（`x"y`）。是否开启由业务
决定，csvx 不会因为"看起来像 Excel"就自动放宽。

### 结构化解析错误

`csvx.ParseError` 的字段：

| 字段 | 含义 |
| --- | --- |
| `Line` | 出错记录所在物理行（1 开始；引号内换行之后仍然准确） |
| `Column` | 出错列（1 开始，0 表示底层没给） |
| `StartLine` | 这条记录开始的行 |
| `Reason` | 中文原因，例如「列数与表头不一致，请检查是否缺列或多列」 |
| `Err` | 原始 `*csv.ParseError`，`Unwrap()` 已实现 |

`errors.As` 拿结构体，`errors.Unwrap` 拿原始错误；业务不需要解析 `Error()` 的
英文文本，也不要把底层英文错误直接甩给用户。常见的三种原因已经映射好：

- 裸引号（`csv.ErrBareQuote`）：引号出现在未加引号的字段中；
- 引号未闭合（`csv.ErrQuote`）：字段里的双引号要写成两个双引号；
- 列数不一致（`csv.ErrFieldCount`）：与表头的列数不同。

`io.EOF` 与底层 I/O 错误不会被包装成 `ParseError`，仍按原样返回。

### 可选辅助：分隔符嗅探与换行规范化

这两个能力**不会自动生效**，调用方显式使用才起作用：

```go
// 只看第一行文本，猜逗号 / 分号 / Tab；引号内的分隔符不计，平局按逗号。
delim := csvx.SniffDelimiter(firstLine)

// 裸 CR 换行统一成 LF。NewReader 会在编码转换之后执行，UTF-16 同样有效。
reader, err := csvx.NewReader(f, csvx.ReaderOptions{
    Encoding:             csvx.UTF16LE,
    Delimiter:            delim,
    NormalizeLineEndings: true,
})
```

- **换行规范化必须在解码之后**：UTF-16 的 CR/LF 是 `0D 00` / `0A 00` 两字节，
  在原始字节流上替换既匹配不到，也可能切坏一个字符。`ReaderOptions.
  NormalizeLineEndings` 由 `NewReader` 在解码后套用；`csvx.NormalizeLineEndings(io.Reader)`
  这个函数保留给**已经完成解码**的字节流（例如业务自己先转了 UTF-8）。
- CRLF 只当作一个换行：规范化不会把 `\r\n` 变成两个 LF，也不会在末尾多出
  空白记录。
- 嗅探只覆盖 `,` `;` `\t` 三种，不做"自动识别一切格式"的猜测；结果仍应让用户
  确认或由业务按导入模板固定。
- 不要默认对所有导入文件套这两个能力：它们会改变原始内容，出了错更难定位。

### 要点

- **编码要么显式给，要么用 `csvx.Detect` 探测**。猜错的代价是把整列中文变成
  乱码且没有提示，所以只在"没法问用户"的场合才探测，并保留显式指定的入口。
- **行号来自 `FieldPos`**，引号内换行之后的记录也能报出正确的物理行号，
  错误提示"第 37 行姓名不能为空"才对得上用户看到的内容。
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
- **`Write` 会自动做 `SafeCell`，且不会修改调用方传入的切片**：内部先复制一份
  再处理。业务可以复用同一个 `[]string` 缓冲区，不必担心导出后数据被改。
  判断位置是**第一个非空白字符**（前导空格、NBSP、全角空格、BOM、零宽字符都
  算空白），命中 `=` `+` `@` 或首字符是制表符、回车、换行时，在原始字符串最
  前面加单引号，防止 Excel 当成公式执行——`" =1+1"` 这种值只检查首字节会被
  绕过，而 `TrimSpace` 会改坏用户数据，所以只加引号、不做裁剪。减号开头且
  第一个非空白字符之后是合法数值的（`-5`、` -1.5`）原样保留，否则导出的
  数值列会变成文本、排序求和失效，`-2+3` 这类混运算符的仍然转义。
  `WriteRaw` 跳过处理、也不做复制，只用于程序自己生成的时间戳、计数。
- 中文、逗号、引号、换行的转义交给 `encoding/csv`，不要自己写替换逻辑。
- 文件名走 `SanitiseFilename`，把中文和引号压成 ASCII，避免
  `Content-Disposition` 解析出意外文件名。

### 明确不做

- 不解析 XLS / XLSX。上传时识别文件头，提示用户"另存为 CSV"，Base 不引
  Excel 工作簿依赖。
- 不做"什么都猜"的编码识别：`Detect` / `DetectFull` 只覆盖 BOM / 无 BOM UTF-16 /
  UTF-8 / GBK 这四种，不认识的字符集（Big5、Shift-JIS 等）请显式指定编码。
- 不默认开启宽松引号；`LazyQuotes` 是 opt-in。
- 不限制导出条数。上限是业务决定：审计日志自己限制 20000 条，人员模块可以
  分页流式导出，csvx 不掺和。

---

## 2. jobs：轻量后台任务（旧包，新业务改用 pkg/taskcenter）

> 2026-12-25 起，用户导入与系统备份已迁移到公共任务执行中心 `pkg/taskcenter`，新业务模块请按 [task-center.md](task-center.md) 接线，不要再新增 `jobs` 依赖。本节保留旧的进程内 `jobs.Manager` 说明，仅用于理解历史测试与兼容旧代码。

路径：`internal/platform/jobs/jobs.go`、`manager.go`。

它不是任务中心，也不是调度器：没有历史查询、没有重试、没有持久化，只回答
"这个任务跑到哪了、成了多少、错在哪几行"。进程重启后进度会丢失；需要崩溃后
恢复的业务必须自建数据库任务表或 Outbox，不能把 jobs 当持久化队列。

### 业务侧用法

```go
// 1) 接收上传：只做"存文件 + 建任务"，立刻返回，不在这里跑循环
// total 是总行数，未知时传 0（进度页改为只显示已处理条数）。
id, err := h.jobs.Start("persons", ownerID, total)
if errors.Is(err, jobs.ErrTooManyRunning) { /* 429 或提示稍后再试 */ }

// 2) 通过注入的 worker.Runner 起后台任务；不得用裸 go func 绕过生命周期。
// 服务停止后 Go 返回 false，必须把任务标失败并拒绝本次操作。
if !h.workers.Go(func(ctx context.Context) {
    // 仍要 recover：worker 里未捕获的 panic 只影响当前任务，但必须把任务标失败。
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
        if ctx.Err() != nil {
            break
        }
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
    if ctx.Err() != nil {
        _ = h.jobs.Fail(id, "服务停止，导入未完成")
        return
    }
    _ = h.jobs.SetStats(id, stats)
    _ = h.jobs.Finish(id)
}) {
    _ = h.jobs.Fail(id, "服务正在停止，无法启动导入")
}
```

### 幂等创建：StartOnce

用户连点两次"开始导入"、浏览器重放请求、htmx 重发表单，都会产生重复任务。
需要按业务键去重时用 `StartOnce`：

```go
// key 由业务决定，例如 "persons:import:"+uploadID、"backup:"+date。
// 同一 module + ownerID + key 在任务存活期间（含已完成、未过 TTL）只建一个。
id, created, err := h.jobs.StartOnce("persons", ownerID, "import:"+uploadID, total)
if err != nil {
    if errors.Is(err, jobs.ErrTooManyRunning) { /* 429 */ }
    return
}
if created {
    go runImport(id) // 只有真正新建时才起 goroutine
} else {
    // 已有任务：直接跳到它的进度页，不要重复跑
}
```

规则：

- 幂等范围是 `module + ownerID + key`，不同用户、不同 key 互不影响，仍可并发；
- 任务结束（`succeeded`/`failed`）后、TTL 过期前，同 key 仍返回原任务；
- 任务被 TTL 清理时同步删除幂等记录，之后同 key 可以重新创建；
- 命中已有任务时**不会**因为它是 `failed` 就重新创建：业务要给用户「重试」
  入口，就换一个新 key（例如带上重试序号），否则点重试只会拿回同一个失败任务；
- `key == ""` 退化为 `Start`，`created` 恒为 `true`；
- 进程重启后所有幂等记录消失（本来就没有持久化），不要把它当跨重启的锁；
- 没有"同一模块只能跑一个任务"的全局限制，`MaxRunning` 仍是并发上限。

### 接口

| 方法 | 说明 |
| --- | --- |
| `New(Options)` | `TTL`（默认 30 分钟）、`MaxRunning`（默认 8）、`MaxErrors`（默认 100）、`StaleAfter`（默认 2 小时，负数关闭） |
| `Start(module, ownerID, total) (string, error)` | 登记任务，返回 ID；超过并发上限返回 `ErrTooManyRunning` |
| `StartOnce(module, ownerID, key, total) (string, bool, error)` | 带幂等键的创建；第二返回值表示是否新建 |
| `Progress(id, done)` | 已处理条数；`total>0` 时夹在 `0..total`，`total<=0` 时只保证不小于 0、可持续累加 |
| `SetStats(id, []Stat)` | 整体替换统计项，避免并发累加写出半截数据 |
| `AddError(id, line, message)` | 记录按行错误；超过 `MaxErrors` 只累计 `ErrorTotal`；`message` 超过 `MaxErrorMessageRunes`（1024 字符）按 UTF-8 字符边界截断并补省略号 |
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

### 总量未知（total=0）

不知道总条数（例如按游标扫描全库、边查边处理）时把 `total` 传 0：

- `Progress` 不再夹上限，`done` 可以一直累加；负数仍归零。
- 快照里 `total` 为 0，`done` 是真实已处理数。
- 进度组件隐藏进度条和百分比，只显示「已处理 N」与任务状态（见第 3 节）。
- 不要为了"好看"随手传一个估算值：总量不准的百分比比没有百分比更误导。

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

路径：`webui/components/task_progress.templ`、
`webui/static/js/task-progress.js`、样式在 `webui/static/css/components.css` 的 `.task-progress` 段。

Base 页面里这样用（`initial` 由 `internal/web/taskview.ToSnapshot` 从 `jobs.Snapshot` 转换）：

```go
components.TaskProgress(components.TaskProgressProps{
    Title:    "人员导入",
    TaskID:   taskID,
    StateURL: "/persons/import/jobs/" + taskID,
    Initial:  components.TaskSnapshot{
        Status: "running", // 统一值：running / succeeded / failed
        Total:  total,     // 0 表示总量未知：首屏不画进度条和百分比
        Done:   done,      // 首屏已处理数量，刷新已完成任务页时必须传真实值
        Stats: []components.TaskStat{
            {Key: "created", Label: "新增", Value: created},
            {Key: "failed", Label: "失败", Value: failed},
        },
        Errors: []components.TaskError{},
    },
    Hint:     "可以关闭页面，任务会在后台继续执行。",
})
```

`Stats` 首屏要显示数值时必须带 `Value`；只写 `Key`/`Label` 会按 0 渲染。
刷新一个已完成任务页时，应直接传任务快照的 `snap.Stats`，不要只传标签。
状态接口必须返回统一 `TaskSnapshot` JSON（`status/total/done/stats/errors/error_total`，
`stats`、`errors` 空值必须是 `[]` 而不是 `null`）；`status=succeeded` 且 `error_total>0`
显示“已完成 · 部分失败”。详见 [webui/docs/README.md](../webui/docs/README.md)。

`webui/layouts.Shell` 会自动加载 `task-progress.js` 等全部公共脚本，业务页面**不需要**
再手写 `<script>` 标签，也不能重复加载公共脚本。

### 显示规则

| 快照 | 进度条 | 百分比 | 计数 |
| --- | --- | --- | --- |
| `total > 0`、running | 显示 | 显示，`done/total` 取整 | `1200 / 5000` |
| `total > 0`、succeeded | 显示满格 | `100%` | `5000 / 5000` |
| `total <= 0`、running | 隐藏 | 隐藏 | `已处理 1200` |
| `total <= 0`、succeeded | 隐藏 | 隐藏 | `已处理 1200` + 徽标「已完成」 |
| `total <= 0`、failed | 隐藏 | 隐藏 | `已处理 1200` + 徽标「失败」 |

完成状态、统计项、错误列表、失效提示在所有情况下都正常显示；总量未知只是不画
没有意义的进度条，不影响任务本身的结果呈现。

### 脚本行为

- 每 1 秒 `GET` 一次 `data-state-url`，`Accept: application/json`，same-origin。
- 网络失败指数退避（最长 10 秒一次），不弹错误打扰用户。
- `401`、`403`、`404` 一律停止轮询并显示失效提示；`401` 与被重定向到
  登录页（`fetch` 自动跟随 302，最终拿到 200 HTML）会提示"登录状态已失效"。
  只有真正的网络异常才按指数退避重试。
- 错误区标题按「后端总数 / 已保存明细 / 页面展示」三个数字如实描述，最多展示
  20 条（`MAX_ERROR_ROWS`）；超出部分只说明还有多少条未展示、多少条仅计数，
  不承诺存在完整错误页面。
- 页面切到后台时放慢到 2 秒一次，回到前台立刻补一次。
- `status` 离开 `running` 后停止轮询；切回前台时不会叠出第二条轮询链
  （请求在途时 `resume()` 直接跳过）。

### htmx 动态初始化

脚本暴露 `window.TaskProgress.init(root)`，并在加载时自动 `init(document)`：

```js
// 手动初始化：root 本身是卡片，或包含若干卡片都可以
window.TaskProgress.init(document.querySelector("#import-panel"));
```

- 初始化会检查 `root` 自身及所有子元素里的 `[data-task-progress]`；
- 自动监听 `htmx:afterSwap`，swap 进来的新卡片立即开始轮询，不需要业务写
  `hx-on::after-swap` 之类的手工调用；
- 同一张卡片重复初始化不会产生第二条轮询链（内部按元素去重）；
- 监听 `htmx:beforeCleanupElement`，卡片被 htmx 移除前会 `clearTimeout` 并
  `abort` 在途请求，避免定时器持有已脱离文档的节点；
- 已经结束（succeeded/failed）的卡片不会被重新拉起轮询。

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
| `internal/xxx/schema.go` | 先写 `csvschema.Schema`：每个字段的 key、正式中文表头、旧英文别名、`Import`/`Export` 方向、`Required`、`Example`，需要时补 `Normalize`/`Format`；`Schema.Validate()` 在测试里跑一遍。规范见 [csv-schema.md](csv-schema.md) |
| `internal/app/app.go` | 注册路由：`GET /xxx/import`（write 权限）、`POST /xxx/import`、`GET /xxx/import/jobs/{id}`、`GET /xxx/export`；导入 POST 加一条 `middleware.UploadRoute` |
| 上传策略 | `NewUploadPolicy` 的登记表由 `MaxBody` 与 `RequestTimeoutWithUpload` 共用，一处登记两边同时生效 |
| `internal/platform/rbac` | 导出用现有 `xxx:read`，导入必须用 `xxx:write`；不要为导入新造权限点 |
| `internal/web/appnav/nav.go` | 按需：新增顶级菜单才动，子页面不加菜单 |
| `internal/web/labels` | 动作名（`import` / `export`）、目标类型、模块名，审计页直接显示 |
| `internal/platform/security` + 审计写入 | 批次汇总审计只放聚合统计（导入 5000、新增 4800、失败 200）；若业务动作本身就是逐条写库（如用户导入的逐账号建号/删除），保留这些业务审计，不与批次汇总互斥 |
| `internal/web/flash` | 按需：用跳转提示时加一条消息码 |
| 页面 | 导入入口（表单 `enctype="multipart/form-data"`）、导出按钮、CSV 模板下载；进度页放 `components.TaskProgress`（Shell 会自动加载公共脚本，不再手写 `<script>`） |
| 上传物识别 | 解析 CSV 前调用 `csvx.WorkbookKind(data)`，不要在每个模块重写 xlsx/xls 文件头判断 |
| 幂等令牌 | 上传令牌沿用 32 位十六进制 + `-` 白名单（参考 `internal/users/import.go` 的 `newImportToken`/`isImportToken`）；只有一个模块使用时不要提前抽公共包，出现第二个使用方再下沉到 `jobs` |
| 静态资源 | 公共脚本由 `webui/layouts.Shell` 自动加载；业务专属资源才放 `/app-static/`，htmx 局部替换不需要额外脚本 |

### 上传路由的登记方式

所有"要比默认限制更宽"的上传路由集中在 `internal/app/app.go` 一处登记：

```go
uploadPolicy, err := middleware.NewUploadPolicy(
    // 图片头像：3 MiB 请求体、30 秒
    middleware.UploadRoute{
        Pattern:  "POST /persons/{id}/photo",
        MaxBytes: cfg.UploadBodyBytes,
        Timeout:  30 * time.Second,
    },
    // CSV 导入：cfg.ImportBodyBytes 是文件/表单内容预算（默认 32 MiB），
    // multipart 还要再预留 1 MiB 的 boundary 与 part 头
    middleware.UploadRoute{
        Pattern:  "POST /persons/import",
        MaxBytes: middleware.MultipartBodyLimit(cfg.ImportBodyBytes),
        Timeout:  30 * time.Second,
    },
    // 同步长任务（urlencoded 表单）：只放宽执行窗口，不放宽请求体
    middleware.UploadRoute{
        Pattern: "POST /persons/notify",
        Timeout: 30 * time.Second,
        AnyBody: true,
    },
)
if err != nil {
    return nil, err // 模式非法或冲突在启动期就失败，不要留到第一次上传
}
```

规则：

- `Pattern` 是 Go 1.22 `ServeMux` 风格，支持 `{id}` 这类路径参数：
  `POST /persons/{id}/photo` 能匹配 `/persons/42/photo`，但不会跨斜杠匹配。
- 不写方法前缀时默认按 POST 处理；只允许 POST，写 GET 会在启动时报错。
- 同一模式重复登记、模式非法（例如 `/a/{id}` 与 `/a/{name}` 冲突）都会在
  `NewUploadPolicy` 返回错误，启动即失败。
- `MaxBytes` 为 0 时用 `MaxBody` 的默认值；`Timeout` 为 0 时用
  `RequestTimeoutWithUpload` 的 upload 参数。
- `MaxBody` 与 `RequestTimeoutWithUpload` 必须传同一个 `*UploadPolicy`，
  不允许两个中间件各自维护路径集合。
- 普通登记只有 **POST + `multipart/form-data`** 且命中才放宽。GET、JSON
  请求、未登记路径继续用默认的 1 MiB / 普通超时。
- `AnyBody: true` 的登记允许任意 Content-Type（仍是 POST），用于同步长任务
  或 JSON / base64 上传。`MaxBytes` 可以显式设置，只影响这一条路由；留 0
  则继续用全局默认值。它不会放宽其他路径。
  「测试发信」是 urlencoded 表单，只放宽 30 秒执行窗口，`MaxBytes` 留 0；
  JSON + base64 的接口才需要显式 `MaxBytes`（base64 会把原始字节放大约 4/3，
  15 MiB 图片编码后接近 20 MiB）。
- `multipart/form-data` 的判断走 MIME 解析（`mime.ParseMediaType` + 大小写
  不敏感），`multipart/form-datax` 这类伪造前缀不会被放过。

### 上传大小与超时

- 普通请求体 `cfg.MaxBodyBytes`（默认 1 MiB）；命中 `UploadRoute` 的请求用
  该路由的 `MaxBytes`。
- 图片上传默认 `cfg.UploadBodyBytes`（3 MiB），CSV 导入默认
  `cfg.ImportBodyBytes`（32 MiB）。这两个默认值不因为某个业务要传大文件而上调。
- **文件大小限制与 HTTP 请求体限制是两件事**。业务说"单个文件不超过 15 MiB"
  时，请求体要写成 `middleware.MultipartBodyLimit(15 << 20)`（额外预留 1 MiB
  给 boundary、part 头和普通表单字段），否则真实请求会在最后几百字节被截断。
- handler 里仍要用 `header.Size` 再校验单文件大小：`MaxBytesReader` 是请求体
  闸门，不是"这个文件一定合法"的证明。
- `RequestTimeoutWithUpload` 只给 request context 设置**截止时间**，不保证
  强制终止 handler：handler 必须检查 `r.Context().Done()`（或把 ctx 传给
  数据库、IO）才会提前退出；不检查 context 的代码在超时后仍会跑完，只是
  结果写不出去。
- 请求体上传仍受 `http.Server.ReadTimeout`（当前 60s）约束。连接层超时和
  路由级 context 截止时间相互独立，不能用 `RequestTimeoutWithUpload` 替代
  `ReadTimeout`，也不能反过来。要支持更大的文件，必须同时评估
  `ReadTimeout`、`WriteTimeout` 与上行带宽，只改 `MaxBytes` 没用。
- 不引入更复杂的连接超时管理：没有按路由改 `ReadTimeout` 的机制，
  需要更长的连接层窗口时只能改服务器配置并重启。
- 因此路由级 `Timeout` 一律不超过 `app.maxRouteTimeout`（30 秒，比
  `WriteTimeout` 40 秒少 10 秒留给写响应），`newHandler` 在启动期校验，
  登记一个"10 分钟"这种永远到不了的预算会直接启动失败。
- **导入 POST 应当快速返回**（存文件 + `jobs.Start`/`StartOnce`），循环跑在
  后台。这样上传窗口不需要很长；如果坚持在 POST 里跑完整个导入，长任务会被
  `WriteTimeout` 截断，而且用户看不到进度。

### 审计怎么写

两条口径并存，按业务语义选择：

1. **批次汇总审计**：一次导入/导出只写一条，`detail` 放聚合统计，避免审计表
   在几分钟内涨到几十万行。这是默认推荐：

   ```
   event_type = "data_change" / module = "persons" / action = "import"
   target_type = "import" / target_id = 任务 ID
   detail = {"total":5000,"created":4800,"failed":200}
   ```

   导出不要只写一条“已完成”：先写 `export`（`phase=started`，筛选条件和条数），
   响应写完后写 `export_result`（成功 `phase=written` / 失败 `phase=write_failed`）。
   发起审计失败时必须在写响应前拒绝导出。

2. **逐条业务审计**：如果导入本身会触发真正的业务写库动作（用户批量导入的
   `CreateUserTx` / `DeleteUserTx` 会各写一条 `data_change` 审计），保留这些
   记录，不因为"有批次汇总"就省略——它们记录的是每个账号到底发生了什么，是
   可追溯的主体。批次汇总可以作为补充，但不掩盖具体账号的变更记录。

用户模块当前采用第 2 种：逐用户 create/delete 审计保留，暂无额外的批次汇总
审计；用户导出写 `authorization/users/export`（开始）和 `export_result`（服务端
写出结果），明细包含筛选条件、条数、`phase`，操作者与请求 ID 在标准审计字段里。
审计日志自身的导出同样写 `authorization/audit/export` 与 `export_result`，规则
完全一致。不要写成“客户端已成功下载”：服务端 Flush 成功不等于客户端保存完成。

---

## 6. 自测清单

- 上传一个 0 行、只有表头的文件：任务应为 `succeeded`，统计全 0。
- 上传一个缺列的文件：应直接报"缺少 XX 列"，不建任务。
- 上传一个 40 MiB 的文件：应返回 413，不是 500，也不是把进程内存打满。
- 上传 GBK 编码的文件：中文列名与内容正确（编码自动识别，不需要选）。
- 上传无 BOM、含中文的 UTF-8 文件：若同时是合法 GBK，应提示"编码无法可靠判断"，
  在「文件编码」选 UTF-8 后正常导入，姓名不是乱码。
- 上传 GBK「隆」（`C2 A1`）的文件：自动识别必须报歧义，不能静默按 UTF-8 存成「¡」；
  选 GBK 后姓名正确。
- 上传 Tab 分隔、裸 CR 换行、字段内含逗号的文件：仍识别为 Tab（UTF-8 / UTF-16LE /
  UTF-16BE 各一份）。
- 上传 Windows Excel「Unicode 文本」导出的 UTF-16LE + Tab 文件（`.txt` 也能选中）：
  中文正确、列数正确。
- 上传一个引号不闭合的文件：默认应失败并给出「第 N 行」中文原因；显式开
  `LazyQuotes` 后才按宽松模式读入。
- 任务 `total=0` 时：进度页不显示进度条与百分比，只显示「已处理 N」，完成后
  徽标变「已完成」。
- 用 htmx 替换进度卡片：新卡片自动开始轮询，旧卡片不再发请求。
- 任务跑到一半刷新页面：进度条继续，不重复建任务。
- 连续两次提交同一个导入（同 `StartOnce` key）：只创建一个任务，第二次直接
  跳到已有任务。
- 用别人的任务 ID 请求状态接口：404。
- 无模块权限的账号请求状态接口：403。
- 导入中途杀掉进程：页面提示任务失效，数据库里不留半条脏数据（事务）。
- 发信实现 panic：任务失败，且该行账号已从库里删除（`TestRunImportRollsBackOnNotifierPanic`）。
- 发信期间服务停止（ctx cancel）：该行账号仍被回滚（`TestImportOneRollsBackAfterContextCancel`）。
- 邮件已被服务器收下、最终确认丢失：账号保留、统计记「待确认」、任务失败并提示人工核对
  （`TestSendReportsUnknownWhenFinalReplyLost`、`TestRunImportKeepsAccountWhenDeliveryUnknown`）。
- 下载示例 CSV 原样上传：被「邮箱不能为空」挡住，不建号；示例只说明格式
  （`TestUserImportTemplateDownload`）。
- 中文表头导入（`用户名,显示名,邮箱,角色`）：字段按名称匹配
  （`TestUserImportChineseHeaders`、`TestParseImportCSVChineseHeadersAndAliases`）。
- 英文旧表头导入：仍可用；中英文别名各写一遍会被拒绝
  （`TestUserImportSendsMailAndRollsBackFailures`、`TestParseImportCSVChineseHeadersAndAliases`）。
- 导出文件原样回导：ID/状态/创建时间被忽略，进度页提示忽略列数，账号按导出内容重建
  （`TestUserImportExportedFileRoundTrip`、`TestUserSchemaExportAndReimport`）。
- 上传 `.xlsx` / `.xls`：明确提示另存为 CSV（`TestUserImportRejectsExcelWorkbook`）。
- 超过 64KiB 且截断点落在汉字中间的 UTF-8 文件：中文不乱码
  （`TestUserImportLargeUTF8CutMidCharacter`、`TestSniffEncodingTruncatedUTF8Tail`）。
- 前 64KiB 全是 ASCII、后面才有 GBK 中文：判成 GBK，中文正确
  （`TestUserImportGBKAfterASCIIPrefix`、`TestDetectFull`）。
- 完整 UTF-8 文件最后一个汉字被切断、且 GBK 也解不通：明确提示文件不完整，不建号
  （`TestUserImportRejectsTruncatedUTF8`、`TestDetectFull`）。
- GBK 文件以「唷」（`E0 A1`）结尾且没有换行：自动识别报"编码无法可靠判断"，
  手动选 GBK 后正常导入，姓名正确
  （`TestUserImportGBKEndsWithAmbiguousTail`、`TestDetectFullGBKAmbiguousTail`）。
- GBK「隆唷」（`C2 A1 E0 A1`）：前面有"合法 UTF-8 字节"也不能当证据，
  自动识别报歧义而不是"文件被截断"；选 GBK 后姓名为「隆唷」
  （`TestDetectFullGBKWithUTF8LookingPrefix`）。
- 非法 `encoding` 参数（如 `gb18030`）：明确报"文件编码选择不合法"，不降级成自动识别
  （`TestImportEncodingChoice`、`TestUserImportRejectsUnknownEncoding`）。
- 带 UTF-8 BOM 但内容是非法字节：创建任务之前就拒绝，库里不留账号
  （`TestUserImportRejectsInvalidUTF8AfterBOM`、`TestDetectFullUTF8BOMValidatesBody`）。
- 无 BOM 且 UTF-8/GBK 都能解释（如 GBK「隆」`C2 A1`）：报"编码无法可靠判断"，
  不建任务、不建号；上传页保留「文件编码」选择
  （`TestDetectFullRejectsAmbiguousEncoding`、`TestUserImportRejectsAmbiguousEncoding`）。
- 同一份歧义文件手动选 GBK：按 GBK 解码，姓名是「隆」而不是「¡」；选择与内容冲突
  （BOM 不符、选 UTF-8 却非法、选 GBK 却解不通）在创建任务前拒绝
  （`TestUserImportEncodingOverrideGBK`、`TestValidateEncodingRejectsMismatch`）。
- Tab 分隔 + 裸 CR 换行 + 字段内含逗号：仍识别为 Tab，UTF-8 / UTF-16LE / UTF-16BE
  都一样；引号内的换行不当作记录结束（`TestDelimiterUsesFirstLogicalRecord`）。
- UTF-16 正常中文、合法 Emoji 代理对：正常导入；孤立高/低代理项、奇数长度：
  报"不是合法的 UTF-16"，不会以 `�` 入库
  （`TestDetectFullValidatesUTF16`、`TestValidateEncodingValidatesUTF16`）。
- UTF-8（含 BOM）或 GBK 文本里混入 NUL：报"包含 NUL 字节"，建任务前拒绝；
  正常 UTF-16 不被误伤（`TestDetectFullRejectsNUL`）。
- 只有角色列有值的行（`,,,运营`）不算空行，会报"邮箱不能为空"；四列全空仍然跳过
  （`TestParseImportCSVRowWithOnlyRoleIsNotBlank`）。
- 显示名含非法 UTF-8（孤立续字节、半个汉字、NUL）：`ValidateDisplayName` 直接拒绝
  （`TestValidateDisplayNameRejectsInvalidUTF8`）。
- 导入中途服务停止：任务中断，但已开通/失败数量仍写进统计
  （`TestRunImportSavesStatsWhenInterrupted`）。
- 角色名称带逗号/分号（`财务,运营`、`研发;测试`）：导入按整串匹配，不拆开
  （`TestRoleIDForImportKeepsPunctuationInName`）。
- CSV 引号/列数错误：报错里带行列号（`TestImportReadErrorKeepsColumn`）。
- 表头中间空列（`用户名,,邮箱`）：拒绝并指出第 2 列；末尾空表头列（可以多个）允许
  （`TestParseImportCSVEmptyHeaderPositions`、`TestMapHeadersAllowsOnlyTrailingEmptyHeaders`）。
- 末尾空表头下写了数据：拒绝，不静默丢掉那一列
  （`TestMappingRowRejectsDataInEmptyHeaderColumn`、`TestParseImportCSVEmptyHeaderPositions`）。
- 记录列数少于表头：拒绝，不把缺列当空值
  （`TestParseImportCSVRejectsColumnCountMismatch`、`TestMappingRowRejectsShortOrLongRecord`）。
- 未转义引号（`zhang"san`）：严格模式直接报「引号出现在未加引号的字段中」
  （`TestParseImportCSVRejectsUnescapedQuote`、`TestReaderLazyQuotes`）。
- 字段定义的 `Key` / `Header` 带首尾空白：`Validate()` 拒绝
  （`TestValidateRejectsBrokenDefinitions`）。
- 上传页"需要的列"说明与 `Field.Description` 一致
  （`TestImportColumnHintsCoverSchema`）。
- 没有注入 worker 时 `POST /admin/users/import`：503，且不建任务
  （`TestImportStartRejectsWithoutWorkers`）。
- 465 隐式 TLS：连上即握手，不信任证书时拒绝发送（`TestSendImplicitTLS*`）。

---

## 7. 参考实现：用户批量导入 + 邮件开通

路径：`internal/users/import.go`、`internal/users/export.go`、
`internal/users/invite.go`、`internal/users/import.templ`、
`internal/app/workers.go`、`internal/settingsview/handler.go`（测试发信）。

### 流程

```
GET  /admin/users/import            上传页（邮件未配置时禁用提交）
GET  /admin/users/import/template   下载示例 CSV（UTF-8 BOM，中文四列表头 + 一行示例）
POST /admin/users/import            解析 CSV → jobs.StartOnce → worker → 303 到 ?job=<id>
GET  /admin/users/import?job=<id>   进度页（components.TaskProgress 轮询下面的 state）
GET  /admin/users/import/state?job=<id>  任务快照 JSON（校验 ownerID）
GET  /admin/users/export            报表格式导出（中文列名，给人看/归档）
POST /admin/settings/mail/test      用已保存的 SMTP 配置给指定地址发测试信
```

任务 ID 走查询参数，而不是 `/import/{id}`：后者会和 `GET /admin/users/{id}/edit`
的通配段冲突，`ServeMux` 在注册时直接 panic。

`POST /admin/users/import` 的 30 秒执行预算只覆盖"上传 + 解析 + 登记任务"这
一次 HTTP 请求；建号、发信在后台 worker 里跑，不受它约束，想停就停服务（会取消
worker 并等待回滚完成）。这个值与 `http.Server` 的 `ReadTimeout`（60 秒）/
`WriteTimeout`（40 秒）对齐：连接层是绝对硬限，把路由预算写成 10 分钟也不会
让慢速上传多活一秒，只会误导排障。不要把那个超时当成"导入最多跑 30 秒"。

### CSV 格式

表头、别名、顺序、示例值全部来自 `internal/users/schema.go` 的 `userSchema`，
与导出共用一份定义（规范见 [csv-schema.md](csv-schema.md)）。正式表头是中文，
列顺序可换，必需两列（用户名、邮箱）：

```csv
用户名,显示名,邮箱,角色
zhangsan,张三,zhangsan@example.com,运营
lisi,李四,lisi@example.com,
```

- 旧模板的 `username,display_name,email,role` 仍然可以导入；中英文表头等价，
  大小写与首尾空白不影响识别。同一个字段中英文各写一遍会被拒绝。
- 表头中间不能出现空列（例如 `用户名,,邮箱`）：那一列的数据无人认领，直接拒绝并
  指出第几列；末尾的空表头列（Excel 另存常见，可以多个）允许忽略，这些列下不能有数据。
- 每条记录的列数必须与表头一致，少列或多列都报错，不会把缺的列当空值导入。
- 引号按标准 CSV 解析（`LazyQuotes: false`）：`zhang"san` 这种未转义引号直接报
  "引号出现在未加引号的字段中"，不做宽松兼容。这里会建号并发密码邮件，宁可拒绝。
- 用户列表导出的文件**在每行都有邮箱时**可以直接上传：`ID`、`状态`、`创建时间`
  属于只导出列，导入时忽略，并在进度页提示"忽略 N 个只导出列"。状态不会因为 CSV
  改变；只要有一行邮箱为空，整份文件会在创建任务之前被拒绝。
- `display_name` 留空时用用户名；`role` 留空表示不分配角色。

- 单次最多 `users.ImportMaxRows`（2000）行；文件内用户名、邮箱重复直接整体拒绝。
- **只有表头、没有数据行是合法的**：登记一个 `total=0` 的任务并立即完成，进度页
  显示「已完成」，不会报错。
- 空行跳过（用户名、显示名、邮箱、角色都为空）；只有角色列有值的行不算空行，
  会进入正常校验并明确报"邮箱不能为空"；`role` 为空表示不分配角色，填了就**必须是现有角色名称**，且不能超出
  操作者权限。比较规则与角色名称唯一约束一致（`rbac.RoleNameKey`：去首尾空白、
  忽略大小写）。「超级管理员」在批量导入里直接拒绝（受删除保护，发信失败无法回滚）。
- **`role` 填角色名称，不是 code**。自定义角色的 `code` 是随机串
  （`role_3f9a1c0b7d`），界面上从不展示，写给人看的表格里不可能让管理员去抄；
  名称才是「角色与权限」页面上的唯一可见标识。填错时的报错会明确指向"角色名称"
  与那一页。
- 导入的账号一律是 `active` + 首次登录强制改密。CSV 不接受状态列：想建停用账号
  请导入后在用户列表里停用，免得把"导入"变成改状态的通道。
- 邮箱是必填项：解析阶段就拒绝空邮箱，避免"先建号再回滚"的无谓写入。
- 文件内去重规则：用户名大小写敏感（`NormaliseUsername`），邮箱统一小写比较
  （`NormaliseEmail`），与 Base 的账号规则一致。
- **编码默认自动识别，可手动覆盖**：`csvx.DetectFull` 按**整份文件**判定（先看
  BOM，再看无 BOM 的 UTF-16 零字节分布，再严格校验 UTF-8，最后校验 GBK），分隔符
  只从**第一条逻辑 CSV 记录**嗅探（逗号 / 分号 / Tab；`\n`、`\r\n`、裸 `\r` 都算
  记录结束，引号内的换行不算）。UTF-8、GBK、UTF-16LE、UTF-16BE、Tab 分隔的
  Windows「Unicode 文本」都能直接上传。整份校验带来三类明确报错：无 BOM、含非
  ASCII 且 UTF-8 与 GBK 都能完整解释 → `ErrEncodingAmbiguous`；末尾不完整但整份
  仍能按 GBK 完整解码（可能是正常 GBK，也可能是截断的 UTF-8）→ 同样
  `ErrEncodingAmbiguous`；GBK 也解不通 → 提示文件不完整（`ErrEncodingTruncatedUTF8`）
  或另存为 UTF-8。两类歧义都提示在「文件编码」里手动选择，合法 GBK 文件（如「唷」
  `E0 A1` 结尾、文件没有换行）不会被误判成损坏而直接拒绝，但需要手动选一次 GBK。
  带 UTF-8 BOM 的文件同样校验 BOM 之后的内容，非法字节在创建任务之前就拒绝；
  BOM 已能确定编码，不再报歧义。UTF-16 在解码前会严格校验字节长度与代理项，
  孤立代理项/奇数长度报 `ErrEncodingInvalidUTF16`，不会以 `�` 入库；UTF-8/GBK
  路径出现 NUL 报 `ErrEncodingHasNUL`。手动选择时 `csvx.ValidateEncoding` 会复核
  内容与 BOM：选 UTF-8 但不是合法 UTF-8、选 GBK 却解不通、BOM 与选择冲突、
  选 UTF-8/GBK 但内容里出现 0x00、选 UTF-16 但代理项损坏或长度为奇数，都会在
  创建任务之前拒绝。非法的 `encoding` 参数（不是空/auto/四种编码之一）直接报错，
  不会降级成自动识别。
- **CSV 解析错误带行列号**：`csvx.ParseError` 的 `Error()` 已经是
  "第 N 行第 M 列：原因"，业务层用 `%w` 原样包一层 `CSV 解析失败：`，不再自己
  重拼（重拼会丢掉列号）。
- **Excel 工作簿直接拦住**：按文件头识别 `xlsx`（`PK\x03\x04`）与 `xls`
  （`D0 CF 11 E0 A1 B1 1A E1`），提示「另存为 CSV 或 Unicode 文本」。不引入任何
  Excel 解析依赖。
- 示例文件：`GET /admin/users/import/template` 下载 UTF-8 BOM 的示例 CSV，
  表头与示例值都从 `userSchema` 生成，页面上只有一个「示例」按钮。示例只说明
  字段格式：邮箱与角色故意留空（`example.com` 不可收信，写死角色名在全新实例也
  必然失败），上传前必须替换成真实用户信息和可正常收信的邮箱。
- **表头只定义一次**：导入、导出、模板、上传页的"需要的列"都来自
  `internal/users/schema.go` 的 `userSchema`。导出的全量列（ID、状态、创建时间）
  在导入时被忽略并计数，进度页显示"本次导入使用 N 个字段，忽略 M 个只导出列、
  K 个未知列"；提示只带计数，不回显用户文件里的表头文字。规范见
  [csv-schema.md](csv-schema.md)。
- 上传框接受 `.csv` 与 `.txt`：Excel「Unicode 文本」默认存成 `.txt`，只写
  `.csv` 会让部分浏览器的文件选择器把它藏起来。服务端仍按内容和解析结果判断，
  扩展名不作为校验依据。
- 幂等：GET 上传页生成随机 `import_token`（16 字节 `crypto/rand` 转十六进制），
  POST 用 `StartOnce`，同 token 重复提交只返回原任务，不重复建号。token 只允许
  十六进制字符与 `-`、长度 ≤64，不合规直接拒绝——它会进幂等键，不能让请求方随便
  决定键的内容。随机源不可用时直接返回服务器错误，不生成时间戳之类的占位令牌。
- 角色一列只填**一个**角色名称，按 `rbac.RoleNameKey` 整串匹配（忽略大小写、
  去首尾空白）。名称里的逗号、分号都是合法字符，不会被当成多角色分隔符拆开。
  底层 `user_roles.user_id` 是主键，一个用户只可能挂一个角色。
- **必须注入 worker**：`users.Handler` 没有 `WithWorkers` 时，`POST /admin/users/import`
  直接 503「后台任务管理器未初始化，无法执行导入」。不会降级成裸 goroutine——
  那会让服务关闭后数据库还有人在写。

### 逐行处理与回滚

每行一个独立事务：生成随机初始密码 → `CreateUserTx`（`must_change_password=1`）
→ `InviteSender.SendInvite` 发开通邮件。**明确发送失败时删除刚建的账号**，避免留下
"有账号但收不到密码"的孤儿；回滚也失败时错误信息如实写成「邮件发送失败，且回滚
账号失败，请手动处理该账号」，不再谎称已回滚。

发送结果分成三种，不能只分"成功/失败"：

| 结果 | 判定 | 处理 |
| --- | --- | --- |
| 明确成功 | 服务器返回 250 | 保留账号，计入 `created` |
| 明确拒绝 | 服务器返回非 250，或 DATA 前就失败 | 回滚账号，计入 `failed` |
| 结果未知 | 结束标记已提交，但没拿到最终响应（断连、超时、ctx 取消） | **保留账号**，计入 `unknown`（待确认），任务标失败并提示人工核对 |

第三种由 `mail.ErrDeliveryUnknown` 表示。此时邮件可能已经发出，删号会让用户
拿到密码却登录不了，所以 `importOne` 不执行 `DeleteUserTx`，错误文案为
「邮件投递结果未知，账号已保留，请检查收件情况并人工处理该账号（用户名 …）」。
任务结束时只要 `unknown > 0` 就标记 `failed`，提示「N 行邮件投递结果未知，相关
账号已保留，请检查收件情况并人工处理」，避免管理员误以为只是普通失败。

两条容易踩空的路径，都已单独处理并有测试：

- **发信 panic 也要回滚**。`importOne` 用 `sendInviteSafely` 把 `SendInvite`
  包了一层 recover，panic 转成普通错误继续走删除账号；只在 `runImport` 顶层做
  recover 是不够的——那里只知道任务失败，不知道当前行建了哪个账号。
- **ctx 已取消也要回滚**。服务停止时任务 context 被 cancel，若直接拿它去
  `BeginTx`，回滚会失败。回滚使用 `context.WithoutCancel(ctx)` + 5 秒
  `rollbackTimeout` 的独立清理窗口：任务照常响应停止，但已经建出来的账号有一个
  短暂的一致窗口被删掉。
- SMTP 连接也做了 `context.AfterFunc` 主动 Close：不这么做，只 cancel 不会打断
  阻塞在 Read 上的连接，停服要等满整个发信超时。

- 邮件正文含用户名、初始密码、登录地址和强制改密说明；密码只出现在邮件里，
  不进日志、不进审计、不写进任务错误。
- 所有行都失败时任务标记 `failed`，否则 `succeeded` + `created`/`failed` 统计；
  有 `unknown` 时任务也标记 `failed`（统计里单列「待确认」）。
- **取消或 panic 也保留统计**：服务停止导致 context 取消时，先 `SetStats` 写入
  已经开通/失败/待确认的数量，再把任务标成失败；顶层 recover 同样先补统计。管理员看到
  「服务停止，导入未完成」时，仍能知道停之前已经开出去几个账号。
- 邮件未配置（`mail_enabled=0` 或缺 host/from）时，上传页禁用按钮，POST 也会
  再拦一次并提示去「系统设置 → 邮件服务」。
- **SMTP 配置在任务启动前静态校验**：`mail.NewSMTP` 会拦住"有用户名没密码"等
  非法组合；任务开始时把配置做成 `InviteSender` 快照，运行期间改设置不影响本批。
- **后台 worker 生命周期**：`internal/platform/worker.Group` 注册导入 worker，
  服务停止时先拒绝新任务、再取消运行中任务的 context、等它们退出后才关闭数据库；
  `runImport` 自身带 `defer recover`（兜底建号事务内部的 panic），panic 只标记
  任务失败，不会带崩整个进程。

#### 一个无法彻底消除的边界

"建号 + 发信"跨了数据库和 SMTP 两个系统，没有共同事务。当前策略是：能确认的
失败才回滚；一旦结束标记已提交而最终响应丢失，就按"结果未知"保留账号并交给
管理员核对，避免"邮件已到、账号已删"。这仍不是自动对账：管理员需要检查收件箱，
必要时删除误留的账号或重置密码。如果将来用于更重要的账号开通，应改成"先建待
激活账号 → 发一次性设置密码链接 → 用户设置后激活"，用有效期和单次使用限制代替
明文初始密码。

### SMTP 客户端

`internal/platform/mail` 是自写的最小客户端：465 走隐式 TLS，其它端口要求
STARTTLS；服务器不支持 STARTTLS 时拒绝发送，不降级明文（回环地址除外，便于
本机测试）。主题按 RFC 2047 编码，正文 base64 折行，主题/收件人含换行直接拒绝。
密码明文存 `app_settings`（只保存不回显），**数据库文件本身就是凭据边界**，
请保证 `data/` 目录权限。

测试覆盖（`internal/platform/mail/mail_test.go`，服务端为 `mailtest`）：

| 场景 | 断言 |
| --- | --- |
| 465 隐式 TLS（`Options{ImplicitTLS:true}`） | 连上即握手，认证与正文都在 TLS 内，正文解码一致 |
| 465 隐式 TLS + 未信任证书 | 握手失败，邮件未投递 |
| 587 STARTTLS + PLAIN / 仅 LOGIN | 认证通过，正文走 `c.conn`（TLS 连接） |
| 无 AUTH 声明 / 只声明不支持的机制 | 明确报错，不默认 PLAIN |
| ctx 取消 | 连接被主动关闭，Send 立刻返回而不是等满超时 |

隐式 TLS 由端口 465 决定，测试服务器只能监听随机端口，所以测试用 `SMTP`
上的 `forceImplicitTLS`（同包、不导出）打开那条代码路径；端口判断本身由
`TestImplicitTLSByPort` 单独覆盖。

### 用户 CSV 导出

`GET /admin/users/export` 复用列表页的 `q` / `status` 筛选，权限与列表页一致
（`users:read`）。csvx 写 UTF-8 BOM，Excel 双击不乱码。

只有一种格式：给人看、给归档的报表（`ID,用户名,显示名,邮箱,角色,状态,创建时间`，
表头来自 `userSchema`），全量导出（含超级管理员、无邮箱账号）。这份报表在**每行都有
邮箱**时可以原样上传回导入页：导入只取 `用户名/显示名/邮箱/角色` 四列，
`ID/状态/创建时间` 被忽略并在进度页提示。两个现实边界：把导出文件整份回导会因为
用户名已存在而逐行失败（常见用法是删掉已有行、只留要新增的）；只要有一行邮箱为空，
整份文件会在创建任务之前被拒绝，不会导入一半。需要从零准备文件时用「用户 → 导入」
的示例模板。

- 角色列输出**角色名称**（`roles.name`），内部 code 是随机串，只给数据库和代码用。
  一个用户只挂一个角色，SQL 用 `MAX(r.name)` 取那一个名称，不用 `GROUP_CONCAT`
  拼接——名称里的逗号、分号都是合法字符，任何分隔符拼串都会拆坏名称。
- 安全：只带账号业务字段，**绝不导出密码哈希、会话等敏感数据**；单元格走
  csvx 的 Excel 公式注入防护。
- 上限：单次最多 20000 条，超出时提示先缩小筛选范围。上限判断只查一次
  （取 20001 条探测），不先 COUNT，避免两次查询之间新增/删除导致审计数量与实际
  行数不一致或被 LIMIT 静默截断；审计 `count` 用实际导出行数
  （`TestUserExportRejectsOverLimit`、`TestUserExportAuditCountMatchesRows`）。
- 审计：写一条 `authorization/users/export` 审计，`detail` 带 `q`、`status`、
  `count`。

