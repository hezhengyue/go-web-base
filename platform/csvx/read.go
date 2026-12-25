// Package csvx 是后台导入导出的统一 CSV 工具：编码、BOM、行号、Excel
// 公式注入防护。它只认文件格式，不认识任何业务字段——表头怎么定、哪些
// 字段必填、重复数据怎么处理，全部留在业务模块里。
package csvx

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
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
	// UTF16LE 覆盖 Windows Excel「另存为 Unicode 文本」的产物（带 FF FE BOM）。
	UTF16LE Encoding = "utf-16le"
	// UTF16BE 覆盖少数导出工具生成的 UTF-16 大端文件。
	UTF16BE Encoding = "utf-16be"
)

// BOM 字面量。Excel 靠 BOM 识别编码，缺了就显示乱码。
var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// ReaderOptions 控制一次 CSV 读取。
type ReaderOptions struct {
	// Delimiter 默认逗号；分号、Tab（'\t'）由调用方按需指定。
	Delimiter rune
	// Encoding 为空时按 UTF-8 处理。
	//
	// 注意：Encoding 只是"按这个编码解码"，不校验文件是否真的是该编码。
	// 处理不可信的完整文件（上传、外部导出）时，必须先对整份 []byte 调用
	// DetectFull 判定编码、再调用 ValidateEncoding 复核，然后才按结果构造
	// Reader；否则损坏的 UTF-16 会被 x/text 解成 U+FFFD（�）而不是报错。
	Encoding Encoding
	// FieldsPerRecord 为 0 时以第一条记录（通常是表头）的字段数为准，
	// 后续记录数量不符直接报错，避免静默丢掉半列数据。
	FieldsPerRecord int
	// LazyQuotes 放开 encoding/csv 的严格引号检查，默认 false。
	// 只在明确知道文件来自不规范导出工具时才开，宽松解析会掩盖真实的
	// 格式错误，可能把多行内容拼进一个字段。
	LazyQuotes bool
	// NormalizeLineEndings 在编码转换之后把裸 CR 换行统一成 LF。
	// 默认 false：只处理确认来源会产出裸 CR 的文件（老式 Mac 导出、
	// 部分脚本生成的文件）。CRLF 不受影响，仍由 encoding/csv 按一个
	// 换行处理，不会多出空白记录。
	NormalizeLineEndings bool
}

// ParseError 是结构化后的 CSV 解析错误。业务不用再正则解析英文错误，
// 直接把 Error() 展示给用户即可；需要原始错误时用 errors.Unwrap 取回。
type ParseError struct {
	// Line 是出错记录所在行（1 开始，引号内换行后的物理行）。
	Line int
	// Column 是出错列（1 开始，0 表示 encoding/csv 没提供）。
	Column int
	// StartLine 是这条记录开始的行。
	StartLine int
	// Reason 是中文友好原因。
	Reason string
	// Err 是 encoding/csv 返回的原始错误。
	Err error
}

func (e *ParseError) Error() string {
	switch {
	case e.Line > 0 && e.Column > 0:
		return fmt.Sprintf("第 %d 行第 %d 列：%s", e.Line, e.Column, e.Reason)
	case e.Line > 0:
		return fmt.Sprintf("第 %d 行：%s", e.Line, e.Reason)
	default:
		return e.Reason
	}
}

// Unwrap 保留原始错误，errors.Is / errors.As 仍然可用。
func (e *ParseError) Unwrap() error { return e.Err }

// Reader 是带行号的 CSV 读取器。行号是物理行号（含引号内换行之后的偏移），
// 用来把校验错误精确指回用户看到的文件位置。
type Reader struct {
	r    *csv.Reader
	line int
}

// NewReader 包装底层 reader：按显式编码剥 BOM、转成 UTF-8，再交给
// encoding/csv 处理引号、逗号与换行转义。
//
// NewReader 是流式低层入口，不做内容合法性校验：它不知道来源是否可信，
// 也不会为 UTF-16 检查长度和代理项。读取用户上传或外部生成的完整文件时，
// 调用方必须先对整份 []byte 用 DetectFull 判定编码，再用 ValidateEncoding
// 复核该编码下的内容，最后才用这个编码调用 NewReader；直接按 UTF16LE/UTF16BE
// 打开损坏文件会得到 �，而不是错误。
func NewReader(src io.Reader, opt ReaderOptions) (*Reader, error) {
	if src == nil {
		return nil, fmt.Errorf("csvx: 读取源为空")
	}
	if opt.Delimiter == 0 {
		opt.Delimiter = ','
	}
	enc := opt.Encoding
	if enc == "" {
		enc = UTF8
	}
	body, err := decodeBody(bufio.NewReader(src), enc)
	if err != nil {
		return nil, err
	}
	// 换行规范化必须在解码之后：UTF-16 的 CR/LF 是两字节码元，
	// 在原始字节流上做替换既匹配不到，也可能切坏一个字符。
	var decoded io.Reader = body
	if opt.NormalizeLineEndings {
		decoded = NormalizeLineEndings(body)
	}
	cr := csv.NewReader(decoded)
	cr.Comma = opt.Delimiter
	cr.FieldsPerRecord = opt.FieldsPerRecord
	cr.LazyQuotes = opt.LazyQuotes
	cr.TrimLeadingSpace = false
	return &Reader{r: cr}, nil
}

// decodeBody 负责 BOM 与编码转换，统一输出 UTF-8。
func decodeBody(br *bufio.Reader, enc Encoding) (io.Reader, error) {
	switch enc {
	case UTF8:
		if hasPrefix(br, bomUTF8) {
			_, _ = br.Discard(len(bomUTF8))
		}
		return br, nil
	case GBK:
		// GBK 文件不会以 UTF-8/UTF-16 BOM 开头，误剥会把正文吃掉。
		return transform.NewReader(br, simplifiedchinese.GBK.NewDecoder()), nil
	case UTF16LE, UTF16BE:
		head, _ := br.Peek(2)
		switch {
		case bytes.Equal(head, bomUTF16LE):
			_, _ = br.Discard(2)
			if enc == UTF16BE {
				return nil, fmt.Errorf("csvx: 文件带 UTF-16 LE BOM，与指定的 utf-16be 不一致")
			}
			return utf16Decoder(br, unicode.LittleEndian), nil
		case bytes.Equal(head, bomUTF16BE):
			_, _ = br.Discard(2)
			if enc == UTF16LE {
				return nil, fmt.Errorf("csvx: 文件带 UTF-16 BE BOM，与指定的 utf-16le 不一致")
			}
			return utf16Decoder(br, unicode.BigEndian), nil
		}
		// 没有 BOM 时按显式编码解，由调用方负责选对。
		if enc == UTF16LE {
			return utf16Decoder(br, unicode.LittleEndian), nil
		}
		return utf16Decoder(br, unicode.BigEndian), nil
	default:
		return nil, fmt.Errorf("csvx: 不支持的编码 %q，只支持 utf-8、gbk、utf-16le、utf-16be", enc)
	}
}

func utf16Decoder(src io.Reader, endianness unicode.Endianness) io.Reader {
	// BOM 已经剥掉，IgnoreBOM 保证没有残留的 U+FEFF 进入第一格。
	return transform.NewReader(src, unicode.UTF16(endianness, unicode.IgnoreBOM).NewDecoder())
}

func hasPrefix(br *bufio.Reader, prefix []byte) bool {
	head, err := br.Peek(len(prefix))
	return err == nil && bytes.Equal(head, prefix)
}

// Read 返回下一条记录。读完返回 io.EOF；格式错误返回 *ParseError。
func (r *Reader) Read() ([]string, error) {
	rec, err := r.r.Read()
	if err != nil {
		return nil, wrapParseError(err)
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

// SniffDelimiter 从一行文本猜分隔符，只认逗号、分号、Tab。
// 引号内的分隔符不计入；没有候选或数量并列时返回逗号。
// 这是可选辅助：调用方显式使用，csvx 不会自动改变分隔符。
func SniffDelimiter(line string) rune {
	order := [3]rune{',', ';', '\t'}
	counts := [3]int{}
	inQuotes := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '"' {
			// 引号内的两个连续双引号是转义，不改变引号状态。
			if inQuotes && i+1 < len(line) && line[i+1] == '"' {
				i++
				continue
			}
			inQuotes = !inQuotes
			continue
		}
		if inQuotes {
			continue
		}
		for j, d := range order {
			if rune(c) == d {
				counts[j]++
			}
		}
	}
	best := 0
	for j := 1; j < len(order); j++ {
		if counts[j] > counts[best] {
			best = j
		}
	}
	return order[best]
}

// SniffEncoding 按 BOM 与字节内容对**样本**做启发式编码推断，只适合预览、
// 脚本等"猜错也能重来"的场景；禁止用于会写数据库的正式导入入口，完整文件
// 必须用 DetectFull，用户选了编码则用 ValidateEncoding。顺序很关键：
//
//  1. 有 BOM 就以 BOM 为准（UTF-8 / UTF-16LE / UTF-16BE）；
//  2. 无 BOM 但出现大量隔位 0x00，判为 UTF-16；
//  3. 能整体按 UTF-8 解释就是 UTF-8；
//  4. 否则按 GBK（中文 Windows Excel 的默认导出编码）。
//
// 只在样本上判断，样本应当是文件开头的一段（建议 ≥4 KiB）。GBK 与 UTF-8
// 的纯 ASCII 内容无法区分，但两者对 ASCII 的解码结果一致，不影响后续解析。
//
// 样本被截断时末尾可能只剩一个中文字符的前 1–2 个字节：那是"样本不完整"，
// 不是"文件不是 UTF-8"。所以判定前先去掉了不完整的尾部，再整体校验；文件
// 内部真正的非法 UTF-8 仍然会被判成非 UTF-8，不会被这条规则放过。
func SniffEncoding(head []byte) Encoding {
	switch {
	case bytes.HasPrefix(head, bomUTF8):
		return UTF8
	case bytes.HasPrefix(head, bomUTF16LE):
		return UTF16LE
	case bytes.HasPrefix(head, bomUTF16BE):
		return UTF16BE
	}
	if enc, ok := sniffBOMlessUTF16(head); ok {
		return enc
	}
	if utf8.Valid(trimIncompleteUTF8Tail(head)) {
		return UTF8
	}
	return GBK
}

// trimIncompleteUTF8Tail 去掉末尾那个被截断的多字节 UTF-8 字符。
// 只在尾部最多回看 3 个字节（UTF-8 最长 4 字节）；遇到 ASCII 或完整的
// 多字节字符立即返回原样，绝不修改中间的内容。
func trimIncompleteUTF8Tail(b []byte) []byte {
	for i := 0; i < 4 && i < len(b); i++ {
		c := b[len(b)-1-i]
		if c < 0x80 {
			return b // 末尾是 ASCII，样本完整
		}
		if c&0xC0 != 0xC0 {
			continue // 续字节，继续往前找起始字节
		}
		size := 0
		switch {
		case c&0xE0 == 0xC0:
			size = 2
		case c&0xF0 == 0xE0:
			size = 3
		case c&0xF8 == 0xF0:
			size = 4
		default:
			return b // 非法起始字节，交给 utf8.Valid 判负
		}
		if i+1 < size {
			return b[:len(b)-i-1] // 尾部字符不完整
		}
		return b
	}
	return b
}

// sniffBOMlessUTF16 用"0x00 的分布"判断无 BOM 的 UTF-16：ASCII 文本在
// UTF-16LE 里是 "X 00"，0x00 落在奇数位；UTF-16BE 相反。
func sniffBOMlessUTF16(head []byte) (Encoding, bool) {
	// 太短的样本容易误判，直接放弃。
	if len(head) < 16 {
		return "", false
	}
	var evenZeros, oddZeros int
	for i, b := range head {
		if b != 0 {
			continue
		}
		if i%2 == 0 {
			evenZeros++
		} else {
			oddZeros++
		}
	}
	half := len(head) / 2
	// 纯 ASCII 文本的 0x00 比例约 50%；中文 UTF-16 会低一些，阈值取 20%。
	switch {
	case oddZeros*5 >= half && evenZeros*10 < half:
		return UTF16LE, true
	case evenZeros*5 >= half && oddZeros*10 < half:
		return UTF16BE, true
	}
	return "", false
}

// Detect 对**截断样本**做启发式编码与分隔符探测。data 是文件开头的一段样本
// （建议 8–64 KiB），Delimiter 取自解码后的第一条记录。
//
// 它不是严格校验：样本同时符合 UTF-8 与 GBK 时仍按 UTF-8 返回，样本末尾被
// 截断也不会报错。**禁止用于会写数据库的正式导入入口**——那种场景必须用
// DetectFull（完整文件、歧义报错）或用户显式选择后的 ValidateEncoding。
// Detect 只适合预览、一次性脚本等"猜错也能重来"的场合。
func Detect(sample []byte) (Encoding, rune) {
	enc := SniffEncoding(sample)
	return enc, delimiterFrom(enc, sample)
}

// 完整文件校验失败的原因。调用方用 errors.Is 判断，文案可直接展示给用户。
var (
	// ErrEncodingTruncatedUTF8：除了末尾那个不完整字符，全文都是合法 UTF-8。
	// 说明文件在上传/保存时被截断了，继续按 GBK 解只会得到一段乱码尾巴。
	ErrEncodingTruncatedUTF8 = errors.New("文件末尾有被截断的 UTF-8 字符，文件可能不完整，请重新导出或另存为 UTF-8 后再上传")
	// ErrEncodingUnreadable：既不是合法 UTF-8，也不能完整按 GBK 解码。
	ErrEncodingUnreadable = errors.New("无法识别文件编码（既不是合法的 UTF-8，也不是 GBK），请另存为 UTF-8 后再上传")
	// ErrEncodingAmbiguous：无 BOM 且 UTF-8 与 GBK 都能完整解释，无法可靠区分。
	// 例如 GBK「隆」= C2 A1，同时是合法 UTF-8「¡」；猜错不会报错，只会把中文
	// 姓名静默写成错字，所以必须让用户明确选择。
	ErrEncodingAmbiguous = errors.New("文件编码无法可靠判断（UTF-8 与 GBK 都能解释），请手动选择 UTF-8 或 GBK 后再上传")
	// ErrEncodingMismatch：用户显式选择的编码与文件内容不符。
	ErrEncodingMismatch = errors.New("文件内容与选择的编码不符，请改选其他编码或「自动识别」")
	// ErrEncodingInvalidUTF16：UTF-16 字节流本身损坏。x/text 的解码器会把
	// 孤立代理项替换成 U+FFFD 而不报错，那样坏文件会带着「�」正常入库，
	// 所以必须在解码前严格校验。
	ErrEncodingInvalidUTF16 = errors.New("文件不是合法的 UTF-16：字节数为奇数，或存在孤立的代理项，请重新导出后再上传")
	// ErrEncodingHasNUL：CSV 文本里出现 NUL（0x00）。它本身是合法 UTF-8，
	// 但会污染字段并在数据库/日志里造成不可见字符，统一拒绝。
	ErrEncodingHasNUL = errors.New("文件包含 NUL（0x00）字节，不是有效的 CSV 文本；无 BOM 的 UTF-16 请显式指定编码，或另存为 UTF-8 后再上传")
)

// DetectFull 对**完整文件内容**做编码判定，并给出分隔符。与 Detect 的区别：
//   - 不留"截断样本"的口子：整份文件必须是合法 UTF-8，否则按 GBK 校验；
//   - 带 UTF-8 BOM 也要校验 BOM 之后的字节，BOM 只表示"想写成 UTF-8"，不能
//     证明内容真的合法（防非法字节混进 CSV 业务字段）；
//   - 末尾只剩半个 UTF-8 字符时，要先排除"它其实是某个 GBK 汉字"的可能：
//     例如 GBK「唷」= E0 A1。只要整份文件还能按 GBK 完整解释，就无法证明它是
//     "正常的 GBK 文件"还是"被截断的 UTF-8 文件"，统一报 ErrEncodingAmbiguous；
//     只有 GBK 也解释不了时，才按文件被截断处理（ErrEncodingTruncatedUTF8）。
//     这里不看"前面是否出现过合法 UTF-8 字符"——GBK「隆」C2 A1 本身就是合法
//     UTF-8「¡」，那种证据并不成立。
//   - 无 BOM、含非 ASCII，且 UTF-8 与 GBK 都能完整解释时，报 ErrEncodingAmbiguous：
//     例如 GBK「隆」= C2 A1，在 UTF-8 里是「¡」。这里不做字频猜测，调用方应让
//     用户明确选择编码，再用 ValidateEncoding 复核。
//   - UTF-16 在解码前严格校验字节长度与代理项，孤立代理项/奇数长度报
//     ErrEncodingInvalidUTF16，不允许被解码器替换成 U+FFFD 后混进业务字段；
//     UTF-8 / GBK 路径出现 NUL 字节报 ErrEncodingHasNUL。
//
// 调用方已经把文件读进内存（本项目上传上限 16MiB），这里多走一遍校验不会
// 带来额外的内存峰值。
func DetectFull(data []byte) (Encoding, rune, error) {
	switch {
	case bytes.HasPrefix(data, bomUTF8):
		body := data[len(bomUTF8):]
		if bytes.IndexByte(body, 0) >= 0 {
			return "", ',', ErrEncodingHasNUL
		}
		if utf8.Valid(body) {
			return UTF8, delimiterFrom(UTF8, data), nil
		}
		if utf8TruncatedTail(body) {
			return "", ',', ErrEncodingTruncatedUTF8
		}
		return "", ',', ErrEncodingUnreadable
	case bytes.HasPrefix(data, bomUTF16LE):
		if !validUTF16(data, binary.LittleEndian) {
			return "", ',', ErrEncodingInvalidUTF16
		}
		return UTF16LE, delimiterFrom(UTF16LE, data), nil
	case bytes.HasPrefix(data, bomUTF16BE):
		if !validUTF16(data, binary.BigEndian) {
			return "", ',', ErrEncodingInvalidUTF16
		}
		return UTF16BE, delimiterFrom(UTF16BE, data), nil
	}
	if enc, ok := sniffBOMlessUTF16(data); ok {
		if !validUTF16(data, utf16Order(enc)) {
			return "", ',', ErrEncodingInvalidUTF16
		}
		return enc, delimiterFrom(enc, data), nil
	}
	// 走到这里只剩 UTF-8 / GBK：NUL 在两种编码里都是合法字节，但 CSV 文本
	// 不该出现，统一拒绝，避免自动识别与手动选择 UTF-8 的行为不一致。
	if bytes.IndexByte(data, 0) >= 0 {
		return "", ',', ErrEncodingHasNUL
	}
	if utf8.Valid(data) {
		// 无 BOM、含非 ASCII，且 GBK 也能完整解释：两种编码都合法，但解出来的
		// 文字完全不同（GBK「隆」C2 A1 会被 UTF-8 解成「¡」）。这里不做字频
		// 猜测，交给调用方让用户明确选择。
		if hasNonASCII(data) && validGBK(data) {
			return "", ',', ErrEncodingAmbiguous
		}
		return UTF8, delimiterFrom(UTF8, data), nil
	}
	truncated := utf8TruncatedTail(data)
	switch {
	case truncated && validGBK(data):
		// 末尾不完整，但整份文件又能按 GBK 完整解释：这可能是正常的 GBK 文件
		// （如「唷」E0 A1），也可能是被截断的 UTF-8 文件，无法证明是哪一种。
		// 即使前面出现过合法的 UTF-8 多字节字符也不能当证据——GBK「隆」C2 A1
		// 本身就是合法 UTF-8「¡」。统一报歧义，让用户选择，不把好文件当损坏，
		// 也不把真正截断的文件静默按 GBK 解成乱码。
		return "", ',', ErrEncodingAmbiguous
	case truncated:
		// GBK 也解释不了：按文件被切断处理。
		return "", ',', ErrEncodingTruncatedUTF8
	}
	if !validGBK(data) {
		return "", ',', ErrEncodingUnreadable
	}
	return GBK, delimiterFrom(GBK, data), nil
}

// ValidateEncoding 按用户显式选择的编码校验整份文件，并给出分隔符。
// 自动识别遇到 ErrEncodingAmbiguous 时，调用方让用户选择后用这个函数复核，
// 避免"选了 GBK 却传了 UTF-8"这种新的静默错解。UTF-8 / GBK 里的 0x00 统一报
// ErrEncodingHasNUL（多半是无 BOM 的 UTF-16，或字段里混进了控制字符）；
// UTF-16 解码前先做严格的代理项校验。
func ValidateEncoding(data []byte, enc Encoding) (rune, error) {
	switch enc {
	case UTF8:
		if bytes.HasPrefix(data, bomUTF16LE) || bytes.HasPrefix(data, bomUTF16BE) {
			return ',', ErrEncodingMismatch
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return ',', ErrEncodingHasNUL
		}
		body := data
		if bytes.HasPrefix(body, bomUTF8) {
			body = body[len(bomUTF8):]
		}
		if !utf8.Valid(body) {
			if utf8TruncatedTail(body) {
				return ',', ErrEncodingTruncatedUTF8
			}
			return ',', ErrEncodingMismatch
		}
	case GBK:
		if bytes.HasPrefix(data, bomUTF8) || bytes.HasPrefix(data, bomUTF16LE) || bytes.HasPrefix(data, bomUTF16BE) {
			return ',', ErrEncodingMismatch
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return ',', ErrEncodingHasNUL
		}
		if !validGBK(data) {
			return ',', ErrEncodingMismatch
		}
	case UTF16LE:
		if bytes.HasPrefix(data, bomUTF8) || bytes.HasPrefix(data, bomUTF16BE) {
			return ',', ErrEncodingMismatch
		}
		if !validUTF16(data, binary.LittleEndian) {
			return ',', ErrEncodingInvalidUTF16
		}
	case UTF16BE:
		if bytes.HasPrefix(data, bomUTF8) || bytes.HasPrefix(data, bomUTF16LE) {
			return ',', ErrEncodingMismatch
		}
		if !validUTF16(data, binary.BigEndian) {
			return ',', ErrEncodingInvalidUTF16
		}
	default:
		return ',', fmt.Errorf("csvx: 不支持的编码 %q", enc)
	}
	return delimiterFrom(enc, data), nil
}

// validUTF16 严格校验 UTF-16 字节流：长度必须是偶数，代理项必须成对，
// 不允许孤立的高/低代理项。x/text 的 UTF-16 解码器遇到这些情况会输出
// U+FFFD 而不返回错误，等它解码完再校验就晚了——U+FFFD 是合法 UTF-8，
// 会带着「�」进入数据库。
func validUTF16(data []byte, order binary.ByteOrder) bool {
	if len(data)%2 != 0 {
		return false
	}
	for i := 0; i < len(data); i += 2 {
		u := order.Uint16(data[i:])
		switch {
		case u >= 0xD800 && u <= 0xDBFF: // 高代理项，必须紧跟低代理项
			if i+3 >= len(data) {
				return false
			}
			lo := order.Uint16(data[i+2:])
			if lo < 0xDC00 || lo > 0xDFFF {
				return false
			}
			i += 2
		case u >= 0xDC00 && u <= 0xDFFF: // 孤立低代理项
			return false
		}
	}
	return true
}

// utf16Order 返回编码对应的字节序；只用于已经确认是 UTF-16LE/BE 的值。
func utf16Order(enc Encoding) binary.ByteOrder {
	if enc == UTF16BE {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

// hasNonASCII 判断是否含非 ASCII 字节。纯 ASCII 文件在 UTF-8 与 GBK 下解码
// 结果一致，不存在歧义。
func hasNonASCII(data []byte) bool {
	for _, b := range data {
		if b >= 0x80 {
			return true
		}
	}
	return false
}

// utf8TruncatedTail 判断 data 是否"只有末尾少了一截 UTF-8 字符"：去掉不完整
// 的尾字节后，前面的内容必须是合法 UTF-8。它只回答"像不像被截断"，不能单独
// 证明文件就是 UTF-8——同样的字节也可能是完整的 GBK，需由调用方结合 GBK 校验
// 判断歧义。
func utf8TruncatedTail(data []byte) bool {
	base := trimIncompleteUTF8Tail(data)
	return len(base) != len(data) && utf8.Valid(base)
}

// delimiterFrom 只解码开头一小段，用第一条逻辑 CSV 记录嗅探分隔符。
func delimiterFrom(enc Encoding, data []byte) rune {
	if len(data) > 8<<10 {
		data = data[:8<<10]
	}
	text := DecodeText(data, enc, 8<<10)
	line := firstRecord(text)
	if line == "" {
		return ','
	}
	return SniffDelimiter(line)
}

// firstRecord 取第一条逻辑 CSV 记录：识别 \n、\r\n 与裸 \r，但不把引号内的
// 换行当记录结束——字段里带换行时，截断后只剩半个字段，嗅探就会失真。
// 遗漏裸 \r 会让老式 Mac 文件的多条记录一起参与嗅探，字段里的逗号一多就
// 可能把 Tab 分隔误判成逗号。
func firstRecord(text string) string {
	var b strings.Builder
	inQuotes := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inQuotes {
			if c == '"' {
				if i+1 < len(text) && text[i+1] == '"' {
					b.WriteString(`""`)
					i++
					continue
				}
				inQuotes = false
			}
			b.WriteByte(c)
			continue
		}
		switch c {
		case '"':
			inQuotes = true
			b.WriteByte(c)
		case '\n', '\r':
			return b.String()
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// validGBK 判断整份内容能否完整按 GBK 解码：GBK 解码器遇到非法字节会输出
// U+FFFD，而不是返回 error，所以要靠替换字符来识别。
func validGBK(data []byte) bool {
	decoded, _, err := transform.Bytes(simplifiedchinese.GBK.NewDecoder(), data)
	if err != nil {
		return false
	}
	return !bytes.ContainsRune(decoded, utf8.RuneError)
}

// DecodeText 按编码把一段字节解成 UTF-8 文本，最多返回 limit 字节。
// 解码失败时返回已解出的部分（探测分隔符不要求完整），不返回 error。
func DecodeText(data []byte, enc Encoding, limit int) string {
	if limit <= 0 || limit > len(data) {
		limit = len(data)
	}
	br := bufio.NewReader(bytes.NewReader(data[:limit]))
	decoded, err := decodeBody(br, enc)
	if err != nil {
		return ""
	}
	out, _ := io.ReadAll(io.LimitReader(decoded, int64(limit)))
	return string(out)
}

// NormalizeLineEndings 把裸 CR 换行统一成 LF，CRLF 原样保留。
// 返回的 Reader 不缓冲整个文件，可以处理大文件。
//
// 它作用于**已解码的 UTF-8 字节流**：直接在原始文件上套用对 UTF-16
// 无效（CR 是 0D 00 两个字节），应当用 ReaderOptions.NormalizeLineEndings
// 让 NewReader 在解码之后包一层；只有调用方自己已经完成解码时才需要
// 直接调这个函数。
func NormalizeLineEndings(r io.Reader) io.Reader {
	if r == nil {
		return nil
	}
	return &crReader{br: bufio.NewReaderSize(r, 32*1024)}
}

type crReader struct {
	br *bufio.Reader
}

func (c *crReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		b, err := c.br.ReadByte()
		if err != nil {
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if b == '\r' {
			if next, perr := c.br.Peek(1); perr != nil || next[0] != '\n' {
				b = '\n'
			}
		}
		p[n] = b
		n++
	}
	return n, nil
}

// wrapParseError 把 encoding/csv 的错误转成 *ParseError；io.EOF 与其他
// 错误（例如底层 reader 的 I/O 错误）保持原样。
func wrapParseError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	var pe *csv.ParseError
	if !errors.As(err, &pe) {
		return err
	}
	return &ParseError{
		Line:      pe.Line,
		Column:    pe.Column,
		StartLine: pe.StartLine,
		Reason:    parseReason(pe.Err),
		Err:       err,
	}
}

func parseReason(err error) string {
	switch {
	case errors.Is(err, csv.ErrBareQuote):
		return "引号出现在未加引号的字段中，请检查是否缺少转义"
	case errors.Is(err, csv.ErrQuote):
		return "引号未闭合，字段里的双引号需要写成两个双引号"
	case errors.Is(err, csv.ErrFieldCount):
		return "列数与表头不一致，请检查是否缺列或多列"
	default:
		return "CSV 格式错误"
	}
}
