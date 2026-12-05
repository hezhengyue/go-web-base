// Package csvx 是后台导入导出的统一 CSV 工具：编码、BOM、行号、Excel
// 公式注入防护。它只认文件格式，不认识任何业务字段——表头怎么定、哪些
// 字段必填、重复数据怎么处理，全部留在业务模块里。
package csvx

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// Encoding 是调用方显式指定的文件编码。不做自动探测：猜错的代价是把
// 整列中文变成乱码，而且没有任何提示。
type Encoding string

const (
	// UTF8 是默认编码，覆盖本项目自己导出的文件和绝大多数现代工具。
	UTF8 Encoding = "utf-8"
	// GBK 覆盖中文 Windows 版 Excel「另存为 CSV」的产物（GB2312 超集）。
	GBK Encoding = "gbk"
)

// bom 是 UTF-8 BOM 的字面量。Excel 靠它识别 UTF-8，缺了就显示乱码。
var bom = []byte{0xEF, 0xBB, 0xBF}

// ReaderOptions 控制一次 CSV 读取。
type ReaderOptions struct {
	// Delimiter 默认逗号；分号、制表符由调用方按需指定。
	Delimiter rune
	// Encoding 为空时按 UTF-8 处理。
	Encoding Encoding
	// FieldsPerRecord 为 0 时以第一条记录（通常是表头）的字段数为准，
	// 后续记录数量不符直接报错，避免静默丢掉半列数据。
	FieldsPerRecord int
}

// Reader 是带行号的 CSV 读取器。行号是物理行号（含引号内换行之后的偏移），
// 用来把校验错误精确指回用户看到的文件位置。
type Reader struct {
	r    *csv.Reader
	line int
}

// NewReader 包装底层 reader：剥掉 UTF-8 BOM，必要时按指定编码转码，
// 再交给 encoding/csv 处理引号、逗号与换行转义。
func NewReader(src io.Reader, opt ReaderOptions) (*Reader, error) {
	if src == nil {
		return nil, fmt.Errorf("csvx: 读取源为空")
	}
	if opt.Delimiter == 0 {
		opt.Delimiter = ','
	}
	br := bufio.NewReader(src)
	// 只在 UTF-8 下剥 BOM：GBK 文件不会以这三字节开头，误判会把正文吃掉。
	enc := opt.Encoding
	if enc == "" {
		enc = UTF8
	}
	if enc == UTF8 {
		if head, err := br.Peek(len(bom)); err == nil && bytes.Equal(head, bom) {
			_, _ = br.Discard(len(bom))
		}
	}
	var body io.Reader = br
	switch enc {
	case UTF8:
	case GBK:
		body = transform.NewReader(br, simplifiedchinese.GBK.NewDecoder())
	default:
		return nil, fmt.Errorf("csvx: 不支持的编码 %q，只支持 utf-8 和 gbk", enc)
	}
	cr := csv.NewReader(body)
	cr.Comma = opt.Delimiter
	cr.FieldsPerRecord = opt.FieldsPerRecord
	cr.LazyQuotes = false
	cr.TrimLeadingSpace = false
	return &Reader{r: cr}, nil
}

// Read 返回下一条记录。读完返回 io.EOF。
func (r *Reader) Read() ([]string, error) {
	rec, err := r.r.Read()
	if err != nil {
		return nil, err
	}
	if len(rec) > 0 {
		if line, _ := r.r.FieldPos(0); line > 0 {
			r.line = line
		}
	}
	return rec, nil
}

// Line 返回最近一次 Read 记录起始的物理行号，从 1 开始。
func (r *Reader) Line() int { return r.line }

// Header 读取第一行作为表头，去掉每格首尾空白和残留的 BOM 字符。
// 业务侧用返回的切片做列名到下标的映射，不要假设列顺序。
func (r *Reader) Header() ([]string, error) {
	rec, err := r.Read()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rec))
	for i, cell := range rec {
		out[i] = strings.TrimSpace(strings.TrimPrefix(cell, "\uFEFF"))
	}
	return out, nil
}

// ColumnIndex 按表头名找列下标，忽略大小写和首尾空白。找不到返回 -1，
// 由业务模块决定缺列时报什么错。
func ColumnIndex(header []string, name string) int {
	target := strings.ToLower(strings.TrimSpace(name))
	for i, col := range header {
		if strings.ToLower(strings.TrimSpace(col)) == target {
			return i
		}
	}
	return -1
}
