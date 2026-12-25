package csvx

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// WriterOptions 控制一次 CSV 写出。
type WriterOptions struct {
	// Delimiter 默认逗号。
	Delimiter rune
	// NoBOM 为 true 时不写 UTF-8 BOM。默认写，Excel 双击打开才不乱码。
	NoBOM bool
}

// Writer 是统一的 CSV 写出器：首次写入前补 UTF-8 BOM，每格默认过
// SafeCell，flush 时把底层错误一并返回，调用方只需要检查一次。
type Writer struct {
	w        io.Writer
	cw       *csv.Writer
	writeBOM bool
	wrote    bool
	err      error
}

// NewWriter 创建写出器。BOM 是惰性写入的：只有真的写出记录时才补，
// 避免空导出留下一个只有 BOM 的 3 字节文件。
func NewWriter(dst io.Writer, opt WriterOptions) (*Writer, error) {
	if dst == nil {
		return nil, fmt.Errorf("csvx: 写出目标为空")
	}
	if opt.Delimiter == 0 {
		opt.Delimiter = ','
	}
	cw := csv.NewWriter(dst)
	cw.Comma = opt.Delimiter
	return &Writer{w: dst, cw: cw, writeBOM: !opt.NoBOM}, nil
}

// Write 写一条记录，每个单元格先做 SafeCell 处理。内部先复制一份，
// 不会修改调用方传入的切片；需要跳过转义时用 WriteRaw。
func (w *Writer) Write(rec []string) error {
	cells := make([]string, len(rec))
	for i, cell := range rec {
		cells[i] = SafeCell(cell)
	}
	return w.WriteRaw(cells)
}

// WriteRaw 不做公式注入处理，仅用于确定安全的内容（例如本程序自己生成的
// 时间戳、计数）。凡是用户可控的字段都应该走 Write。
func (w *Writer) WriteRaw(rec []string) error {
	if w.err != nil {
		return w.err
	}
	if w.writeBOM && !w.wrote {
		if _, err := w.w.Write(bomUTF8); err != nil {
			w.err = err
			return err
		}
		w.wrote = true
	}
	if err := w.cw.Write(rec); err != nil {
		w.err = err
		return err
	}
	return nil
}

// Flush 把缓冲写出去并返回第一个错误；底层写入失败不会被静默吞掉。
func (w *Writer) Flush() error {
	if w.err != nil {
		return w.err
	}
	w.cw.Flush()
	if err := w.cw.Error(); err != nil {
		w.err = err
		return err
	}
	return nil
}

// SafeCell 防止 Excel 公式注入：以 = + - @ 或制表符、回车、换行开头的
// 单元格前面加单引号，让 Excel 当作文本而不是公式执行。导入导出里的
// 姓名、备注、错误信息都可能来自用户输入，导出前必须过一遍。
//
// 判断位置不是第一个字节，而是第一个非空白字符：部分表格软件和第三方
// 导入流程会先去掉前导空白再解析公式，" =1+1" 这种值只检查首字节就能绕过。
// 转义时只在原始字符串最前面加一个单引号，不对原值做 TrimSpace，避免
// 改变用户数据；前导的零宽字符和 BOM 也算作空白。
//
// 例外：以减号开头的纯数值（-5、-1.5、-1e3）原样写出。Excel 里 "-5"
// 是普通数字，不构成公式；加了引号反而会让整列变成文本，排序和求和
// 全部失效。混入运算符的（"-2+3"）仍然转义。
func SafeCell(s string) string {
	if s == "" {
		return s
	}
	// 首字符是控制字符时保持旧行为：整格转义。
	switch s[0] {
	case '\t', '\r', '\n':
		return "'" + s
	}
	lead := -1
	for i, r := range s {
		if !isCellPadding(r) {
			lead = i
			break
		}
	}
	if lead < 0 {
		// 整串都是空白，没有公式风险。
		return s
	}
	switch s[lead] {
	case '-':
		if isPlainNumber(s[lead:]) {
			return s
		}
		return "'" + s
	case '=', '+', '@':
		return "'" + s
	}
	return s
}

// isCellPadding 判断一个字符是否属于公式前的可忽略空白。
// Unicode 常规空白之外，单独加上 BOM 和零宽空格：从别的系统导出的
// CSV 偶尔会把它们粘在字段最前面。
func isCellPadding(r rune) bool {
	switch r {
	case '\uFEFF', '\u200B', '\u200C', '\u200D', '\u2060':
		return true
	}
	return unicode.IsSpace(r)
}

// isPlainNumber 判断整串是否是一个十进制数值，不接受 Inf/NaN、十六进制
// 等 ParseFloat 额外认可的写法，只用来区分「负数列」和「负号开头的公式」。
func isPlainNumber(s string) bool {
	if len(s) < 2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c == '.' || c == '-' || c == '+' ||
			c == 'e' || c == 'E' {
			continue
		}
		return false
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

// SanitiseFilename 把业务给的文件名压成安全的 ASCII 形态，供
// Content-Disposition 使用：中文和引号会让浏览器解析出意外文件名。
// 返回形如 "persons-20261205-093000.csv" 的字符串。
func SanitiseFilename(prefix, suffix string) string {
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	name := clean(prefix)
	if name == "" {
		name = "export"
	}
	tail := clean(suffix)
	if tail == "" {
		tail = "csv"
	}
	return name + "." + tail
}
