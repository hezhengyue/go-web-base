package csvx

import (
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func encodeGBK(t *testing.T, s string) []byte {
	t.Helper()
	out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode gbk: %v", err)
	}
	return out
}

func TestReaderStripsBOMAndKeepsHeader(t *testing.T) {
	src := bomUTF8
	src = append(src, []byte("姓名,备注\n张三,无\n")...)
	r, err := NewReader(bytes.NewReader(src), ReaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	header, err := r.Header()
	if err != nil {
		t.Fatal(err)
	}
	if len(header) != 2 || header[0] != "姓名" {
		t.Fatalf("header = %v, want 姓名/备注", header)
	}
	rec, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rec[0] != "张三" {
		t.Fatalf("first cell = %q, want 张三", rec[0])
	}
}

func TestReaderReportsPhysicalLineAcrossQuotedNewlines(t *testing.T) {
	// 第二条记录的备注里有换行，第三条记录应该落在物理第 4 行。
	src := "a,b\n1,\"x\ny\"\n2,z\n"
	r, err := NewReader(strings.NewReader(src), ReaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lines := []int{}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, r.Line())
		if len(rec) != 2 {
			t.Fatalf("record = %v, want 2 fields", rec)
		}
	}
	want := []int{1, 2, 4}
	if len(lines) != len(want) {
		t.Fatalf("lines = %v, want %v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("lines = %v, want %v", lines, want)
		}
	}
}

func TestReaderDecodesGBKWhenAsked(t *testing.T) {
	body := encodeGBK(t, "姓名,部门\n李四,信息中心\n")
	r, err := NewReader(bytes.NewReader(body), ReaderOptions{Encoding: GBK})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rec[0] != "姓名" || rec[1] != "部门" {
		t.Fatalf("gbk header = %v, want 姓名/部门", rec)
	}
}

func TestReaderRejectsUnknownEncoding(t *testing.T) {
	if _, err := NewReader(strings.NewReader("x"), ReaderOptions{Encoding: "big5"}); err == nil {
		t.Fatal("unknown encoding accepted")
	}
}

func TestReaderSupportsCustomDelimiter(t *testing.T) {
	r, err := NewReader(strings.NewReader("a;b\n1;2\n"), ReaderOptions{Delimiter: ';'})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(rec) != 2 || rec[1] != "b" {
		t.Fatalf("record = %v, want semicolon split", rec)
	}
}

func TestWriterRoundTripWithBOM(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, WriterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]string{"姓名", "备注"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]string{"张三", "含,逗号与\n换行"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(buf.Bytes(), bomUTF8) {
		t.Fatal("output has no UTF-8 BOM")
	}
	if !bytes.Contains(buf.Bytes(), []byte("张三")) {
		t.Fatal("chinese text lost")
	}

	r, err := NewReader(bytes.NewReader(buf.Bytes()), ReaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Header(); err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rec[0] != "张三" || rec[1] != "含,逗号与\n换行" {
		t.Fatalf("round trip = %q, want original cells", rec)
	}
}

func TestWriterNoBOMWhenDisabled(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, WriterOptions{NoBOM: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]string{"a"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(buf.Bytes(), bomUTF8) {
		t.Fatal("NoBOM option still wrote BOM")
	}
}

func TestWriterEscapesFormulaCells(t *testing.T) {
	cases := map[string]string{
		"=1+1":     "'=1+1",
		"+86":      "'+86",
		"-1":       "-1", // 负数是数值，不转义，否则整列变文本
		"-1.5":     "-1.5",
		"-1e3":     "-1e3",
		"-.5":      "-.5",
		"-2+3":     "'-2+3", // 混入运算符，按公式转义
		"-":        "'-",
		"-1,000":   "'-1,000",
		"@SUM(A1)": "'@SUM(A1)",
		"\tx":      "'\tx",
		"\rx":      "'\rx",
		"\nx":      "'\nx",
		"normal":   "normal",
		"":         "",
		"中文备注":     "中文备注",
		"a=b":      "a=b",
		// 前导空白不能让公式字符绕过：只检查首字节时这些都是漏洞。
		" =1+1":          "' =1+1",
		"   =1+1":        "'   =1+1",
		"  -1+2":         "'  -1+2",
		"\uFEFF=1+1":     "'\uFEFF=1+1",
		"\u00A0=1+1":     "'\u00A0=1+1",
		"\u3000@SUM(A1)": "'\u3000@SUM(A1)",
		" +86":           "' +86",
		// 前导空白后的纯负数仍然是数值，保持原值（含空白）。
		" -1":    " -1",
		"  -1.5": "  -1.5",
		// 整串空白没有公式风险，原样返回。
		"   ":  "   ",
		"\t\t": "'\t\t",
	}
	for in, want := range cases {
		if got := SafeCell(in); got != want {
			t.Fatalf("SafeCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriterWriteEscapesThroughWriter(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, WriterOptions{NoBOM: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]string{"=cmd|' /C calc'!A0"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	cr := csv.NewReader(bytes.NewReader(buf.Bytes()))
	rec, err := cr.Read()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rec[0], "'=") {
		t.Fatalf("cell = %q, want leading quote", rec[0])
	}
}

func TestColumnIndexIgnoresCaseAndSpace(t *testing.T) {
	header := []string{" 姓名 ", "Name", "备注"}
	if got := ColumnIndex(header, "name"); got != 1 {
		t.Fatalf("ColumnIndex(name) = %d, want 1", got)
	}
	if got := ColumnIndex(header, "姓名"); got != 0 {
		t.Fatalf("ColumnIndex(姓名) = %d, want 0", got)
	}
	if got := ColumnIndex(header, "缺失"); got != -1 {
		t.Fatalf("ColumnIndex(缺失) = %d, want -1", got)
	}
}

func TestSanitiseFilename(t *testing.T) {
	if got := SanitiseFilename("人员/导出", "csv"); got != "export.csv" {
		t.Fatalf("SanitiseFilename = %q, want export.csv", got)
	}
	if got := SanitiseFilename("persons-2026", "csv"); got != "persons-2026.csv" {
		t.Fatalf("SanitiseFilename = %q", got)
	}
}

func encodeUTF16(t *testing.T, s string, endianness unicode.Endianness) []byte {
	t.Helper()
	out, err := unicode.UTF16(endianness, unicode.UseBOM).NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode utf16: %v", err)
	}
	return out
}

// rawUTF16 直接拼裸 UTF-16 码元，用于构造孤立代理项、奇数长度等坏文件。
func rawUTF16(order binary.ByteOrder, units ...uint16) []byte {
	out := make([]byte, len(units)*2)
	for i, u := range units {
		order.PutUint16(out[i*2:], u)
	}
	return out
}

func TestReaderDecodesUTF16WithBOM(t *testing.T) {
	cases := []struct {
		name string
		enc  Encoding
		end  unicode.Endianness
	}{
		{"little endian", UTF16LE, unicode.LittleEndian},
		{"big endian", UTF16BE, unicode.BigEndian},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := encodeUTF16(t, "姓名,部门\n李四,信息中心\n", tc.end)
			r, err := NewReader(bytes.NewReader(body), ReaderOptions{Encoding: tc.enc})
			if err != nil {
				t.Fatal(err)
			}
			header, err := r.Header()
			if err != nil {
				t.Fatal(err)
			}
			if len(header) != 2 || header[0] != "姓名" || header[1] != "部门" {
				t.Fatalf("header = %v", header)
			}
			rec, err := r.Read()
			if err != nil {
				t.Fatal(err)
			}
			if rec[0] != "李四" || rec[1] != "信息中心" {
				t.Fatalf("record = %v", rec)
			}
		})
	}
}

func TestReaderRejectsMismatchedUTF16BOM(t *testing.T) {
	body := encodeUTF16(t, "a,b\n", unicode.BigEndian)
	if _, err := NewReader(bytes.NewReader(body), ReaderOptions{Encoding: UTF16LE}); err == nil {
		t.Fatal("big-endian BOM accepted as utf-16le")
	}
}

func TestReaderSupportsTabDelimiter(t *testing.T) {
	// Windows Excel「Unicode 文本」导出：UTF-16LE + BOM + Tab 分隔。
	body := encodeUTF16(t, "姓名\t部门\n李四\t信息中心\n", unicode.LittleEndian)
	r, err := NewReader(bytes.NewReader(body), ReaderOptions{Encoding: UTF16LE, Delimiter: '\t'})
	if err != nil {
		t.Fatal(err)
	}
	header, err := r.Header()
	if err != nil {
		t.Fatal(err)
	}
	if len(header) != 2 || header[0] != "姓名" || header[1] != "部门" {
		t.Fatalf("header = %v", header)
	}
	rec, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rec[1] != "信息中心" {
		t.Fatalf("record = %v", rec)
	}
}

func TestReaderLazyQuotes(t *testing.T) {
	const src = "a,b\n1,\"x\"y\n"
	strict, err := NewReader(strings.NewReader(src), ReaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strict.Read(); err != nil { // 表头
		t.Fatal(err)
	}
	if _, err := strict.Read(); err == nil {
		t.Fatal("strict mode accepted a bare quote")
	} else {
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Fatalf("error = %T %v, want *ParseError", err, err)
		}
		if pe.Line != 2 || pe.Reason == "" {
			t.Fatalf("parse error = %+v", pe)
		}
	}
	lazy, err := NewReader(strings.NewReader(src), ReaderOptions{LazyQuotes: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lazy.Read(); err != nil {
		t.Fatalf("lazy header: %v", err)
	}
	rec, err := lazy.Read()
	if err != nil {
		t.Fatalf("lazy record: %v", err)
	}
	if len(rec) != 2 || !strings.HasPrefix(rec[1], `x"y`) {
		t.Fatalf("record = %v, want lazy quote handling", rec)
	}
}

func TestParseErrorCarriesPositionAndUnwrap(t *testing.T) {
	r, err := NewReader(strings.NewReader("a,b\n1\n"), ReaderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(); err != nil {
		t.Fatal(err)
	}
	_, err = r.Read()
	if err == nil {
		t.Fatal("mismatched field count accepted")
	}
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("error = %T %v, want *ParseError", err, err)
	}
	if pe.Line != 2 || pe.StartLine != 2 {
		t.Fatalf("parse error position = %+v", pe)
	}
	if !strings.Contains(pe.Reason, "列数") {
		t.Fatalf("reason = %q", pe.Reason)
	}
	var raw *csv.ParseError
	if !errors.As(errors.Unwrap(pe), &raw) {
		t.Fatalf("unwrap = %T, want *csv.ParseError", errors.Unwrap(pe))
	}
	if !strings.Contains(pe.Error(), "第 2 行") {
		t.Fatalf("Error() = %q", pe.Error())
	}
}

func TestSniffDelimiter(t *testing.T) {
	cases := map[string]rune{
		"姓名,部门,电话":          ',',
		"姓名;部门;电话":          ';',
		"姓名\t部门\t电话":        '\t',
		"\"a,b\";c;d":       ';',
		"a,b;c":             ',', // 平局按逗号
		"single":            ',',
		"\"quoted,only\",x": ',',
	}
	for input, want := range cases {
		if got := SniffDelimiter(input); got != want {
			t.Fatalf("SniffDelimiter(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDetectEncodingAndDelimiter(t *testing.T) {
	gbkHeader, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("username,display_name,email\r\n张三,甲,a@example.com\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	utf16le, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().
		Bytes([]byte("username\tdisplay_name\temail\r\n李四\t乙\tb@example.com\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	utf16be, err := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().
		Bytes([]byte("username\tdisplay_name\temail\r\n"))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		data  []byte
		enc   Encoding
		delim rune
	}{
		{"utf8-comma", []byte("username,display_name,email\r\n张三,甲,a@example.com\r\n"), UTF8, ','},
		{"utf8-bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte("username,display_name,email\r\n")...), UTF8, ','},
		{"gbk-comma", gbkHeader, GBK, ','},
		{"utf16le-tab", utf16le, UTF16LE, '\t'},
		{"utf16be-tab", utf16be, UTF16BE, '\t'},
		{"semicolon", []byte("username;display_name;email\r\n"), UTF8, ';'},
	}
	for _, tc := range cases {
		enc, delim := Detect(tc.data)
		if enc != tc.enc || delim != tc.delim {
			t.Fatalf("%s: Detect = %q %q, want %q %q", tc.name, enc, string(delim), tc.enc, string(tc.delim))
		}
	}
}

// 无 BOM 的 UTF-16 也要认出来：Windows 某些工具导出的 "Unicode 文本" 不带 BOM。
func TestSniffEncodingBOMlessUTF16(t *testing.T) {
	body, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder().
		Bytes([]byte("username,display_name,email\r\nzhangsan,张三,zhangsan@example.com\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if enc := SniffEncoding(body); enc != UTF16LE {
		t.Fatalf("SniffEncoding = %q, want utf-16le", enc)
	}
}

// 导入端用文件前 64KiB 做探测。如果这个截断点正好落在汉字的中间，
// 末尾就会留下一个不完整的 UTF-8 字符——那是"样本不完整"，不是"文件不是
// UTF-8"。误判成 GBK 会让整份中文文件解码成乱码。
func TestSniffEncodingTruncatedUTF8Tail(t *testing.T) {
	body := bytes.Repeat([]byte("张三"), 12000) // 72,000 字节
	sample := body[:64<<10]                   // 65536 % 6 == 4，正好切在"三"字的中间
	if utf8.Valid(sample) {
		t.Fatal("test precondition failed: sample is valid UTF-8, tail was not cut mid-character")
	}
	if enc := SniffEncoding(sample); enc != UTF8 {
		t.Fatalf("SniffEncoding(truncated sample) = %q, want utf-8", enc)
	}
	// 但文件内部真正的非法 UTF-8 不能被这条规则放过。
	broken := append([]byte(nil), body...)
	broken[10] = 0xFF
	if enc := SniffEncoding(broken); enc != GBK {
		t.Fatalf("SniffEncoding(invalid interior byte) = %q, want gbk fallback", enc)
	}
}

// DetectFull 面对完整文件时不留"截断样本"的口子：
//   - 前 64KiB 全是 ASCII、后面才有 GBK 中文 → 必须判成 GBK（只看样本会误判 UTF-8）；
//   - 全文合法 UTF-8 只有末尾少了半个字符 → 是文件损坏，必须报错而不是猜 GBK；
//   - 既不是 UTF-8、GBK 也解不通 → 报错，不硬解出乱码。
func TestDetectFull(t *testing.T) {
	asciiPrefix := bytes.Repeat([]byte("a"), 64<<10)
	gbkTail := encodeGBK(t, "username,display_name,email\r\nzhangsan,张三,zhangsan@example.com\r\n")
	gbkFile := append(asciiPrefix, gbkTail...)
	enc, delim, err := DetectFull(gbkFile)
	if err != nil {
		t.Fatalf("DetectFull(gbk after ascii) = %v", err)
	}
	if enc != GBK || delim != ',' {
		t.Fatalf("DetectFull(gbk after ascii) = %q %q, want gbk ,", enc, string(delim))
	}

	// 完整的 UTF-8 文件，最后一个汉字被切掉一半（文件末尾没有换行）：
	// 这是损坏，不是"样本截断"。
	full := []byte("username,display_name,email\r\nzhangsan,张三")
	truncated := full[:len(full)-1]
	if _, _, err := DetectFull(truncated); !errors.Is(err, ErrEncodingTruncatedUTF8) {
		t.Fatalf("DetectFull(truncated utf-8) = %v, want ErrEncodingTruncatedUTF8", err)
	}

	// 中间带非法字节、也不像 GBK 的内容（0xFF 后接 ASCII 文本）必须报错。
	unreadable := append([]byte("username,display_name,email\r\nzhangsan,"),
		append([]byte{0xFF, 0xFF, '\r', '\n'}, []byte("x,x@example.com\r\n")...)...)
	if _, _, err := DetectFull(unreadable); !errors.Is(err, ErrEncodingUnreadable) {
		t.Fatalf("DetectFull(unreadable) = %v, want ErrEncodingUnreadable", err)
	}

	// 正常 UTF-8 与 UTF-16LE 仍然照常识别；无 BOM 的中文 UTF-8 若同时是
	// 合法 GBK，必须报歧义（见 TestDetectFullRejectsAmbiguousEncoding）。
	if _, _, err := DetectFull(full); !errors.Is(err, ErrEncodingAmbiguous) {
		t.Fatalf("DetectFull(no-bom chinese utf-8) = %v, want ErrEncodingAmbiguous", err)
	}
	bomFull := append(append([]byte(nil), bomUTF8...), full...)
	if enc, _, err := DetectFull(bomFull); err != nil || enc != UTF8 {
		t.Fatalf("DetectFull(bom + utf-8) = %q, %v", enc, err)
	}
	utf16Body := encodeUTF16(t, "username\tdisplay_name\temail\r\nleuser\t李四\tle@example.com\r\n", unicode.LittleEndian)
	if enc, delim, err := DetectFull(utf16Body); err != nil || enc != UTF16LE || delim != '\t' {
		t.Fatalf("DetectFull(utf-16le) = %q %q, %v", enc, string(delim), err)
	}
}

// 无 BOM 的文件可能同时是合法 UTF-8 与合法 GBK：GBK「隆」= C2 A1，在 UTF-8
// 里是「¡」。两种解码都成功，但姓名完全不同，不能静默选一个。
func TestDetectFullRejectsAmbiguousEncoding(t *testing.T) {
	data := encodeGBK(t, "username,display_name,email\r\nlonguser,隆,long@example.com\r\n")
	if !utf8.Valid(data) {
		t.Fatal("test precondition failed: bytes are not valid UTF-8")
	}
	if !validGBK(data) {
		t.Fatal("test precondition failed: bytes are not valid GBK")
	}
	if _, _, err := DetectFull(data); !errors.Is(err, ErrEncodingAmbiguous) {
		t.Fatalf("DetectFull(ambiguous) = %v, want ErrEncodingAmbiguous", err)
	}

	// 用户显式选择后按选择解码：UTF-8 视角是「¡」，GBK 视角是「隆」，都不再报错。
	if delim, err := ValidateEncoding(data, UTF8); err != nil || delim != ',' {
		t.Fatalf("ValidateEncoding(utf-8) = %q, %v", string(delim), err)
	}
	if delim, err := ValidateEncoding(data, GBK); err != nil || delim != ',' {
		t.Fatalf("ValidateEncoding(gbk) = %q, %v", string(delim), err)
	}

	// 纯 ASCII 在两种编码下结果一致，不算歧义。
	if enc, _, err := DetectFull([]byte("username,email\r\nu,e@example.com\r\n")); err != nil || enc != UTF8 {
		t.Fatalf("DetectFull(ascii) = %q, %v", enc, err)
	}
	// BOM 已经指明编码，不再报歧义。
	bom := append(append([]byte(nil), bomUTF8...), data...)
	if enc, _, err := DetectFull(bom); err != nil || enc != UTF8 {
		t.Fatalf("DetectFull(bom + ambiguous bytes) = %q, %v", enc, err)
	}
}

func TestValidateEncodingRejectsMismatch(t *testing.T) {
	utf16le := encodeUTF16(t, "a,b\r\n", unicode.LittleEndian)
	cases := []struct {
		name string
		data []byte
		enc  Encoding
	}{
		{"gbk selection on utf-8 bom", append(append([]byte(nil), bomUTF8...), []byte("a,b\r\n")...), GBK},
		{"utf-8 selection on utf-16le bom", utf16le, UTF8},
		{"utf-16be selection on utf-16le bom", utf16le, UTF16BE},
		{"utf-8 selection on invalid bytes", []byte("a,b\r\n\xff\xff"), UTF8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateEncoding(tc.data, tc.enc); !errors.Is(err, ErrEncodingMismatch) {
				t.Fatalf("ValidateEncoding = %v, want ErrEncodingMismatch", err)
			}
		})
	}

	// 无 BOM 的 UTF-16LE 在显式选择时也要接受。
	noBOM, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder().
		Bytes([]byte("a\tb\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if delim, err := ValidateEncoding(noBOM, UTF16LE); err != nil || delim != '\t' {
		t.Fatalf("ValidateEncoding(bomless utf-16le) = %q, %v", string(delim), err)
	}
	// 无 BOM 的 UTF-16 再被误选成 UTF-8 / GBK 时，0x00 必须触发明确拒绝，
	// 而不是把整份文件解成带 NUL 的乱码。
	for _, enc := range []Encoding{UTF8, GBK} {
		if _, err := ValidateEncoding(noBOM, enc); !errors.Is(err, ErrEncodingHasNUL) {
			t.Fatalf("ValidateEncoding(bomless utf-16le as %s) = %v, want ErrEncodingHasNUL", enc, err)
		}
	}
}

// 裸 CR 换行（老式 Mac）没有 \n，分隔符探测必须按第一条逻辑记录截断，
// 否则多条记录一起嗅探，字段里的逗号会把 Tab 分隔顶掉。
func TestDelimiterUsesFirstLogicalRecord(t *testing.T) {
	text := "username\tdisplay_name\temail\r\nlonguser\tSmith,A,B\tlong@example.com\rlonguser2\tSmith,A,B\tlong2@example.com\r"
	bareCR := strings.ReplaceAll(text, "\r\n", "\r")
	if strings.Contains(bareCR, "\n") {
		t.Fatal("test precondition failed: still contains LF")
	}
	cases := []struct {
		name string
		data []byte
	}{
		{"utf-8", []byte(bareCR)},
		{"utf-16le", encodeUTF16(t, bareCR, unicode.LittleEndian)},
		{"utf-16be", encodeUTF16(t, bareCR, unicode.BigEndian)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, delim, err := DetectFull(tc.data); err != nil || delim != '\t' {
				t.Fatalf("DetectFull = %q, %v; want tab", string(delim), err)
			}
		})
	}

	// 引号内的 CR/LF 不是记录结束，不能在这里截断。
	quoted := "username\tdisplay_name\temail\r\nlonguser\t\"Smith,A\r\nB\"\tlong@example.com\r\n"
	if _, delim, err := DetectFull([]byte(quoted)); err != nil || delim != '\t' {
		t.Fatalf("DetectFull(quoted newline) = %q, %v; want tab", string(delim), err)
	}
}

// 合法的 GBK 汉字可能正好长得像"半个 UTF-8 字符"。末尾没有换行时，只要整份
// 文件还能按 GBK 完整解码，就无法证明它是正常的 GBK 还是被截断的 UTF-8，
// 必须报歧义，不能按"文件损坏"拒绝，也不能静默当成 GBK。
func TestDetectFullGBKAmbiguousTail(t *testing.T) {
	head := []byte("username,display_name,email\r\nzhangsan,")
	cases := []struct {
		name string
		tail []byte // 一个完整 GBK 汉字的字节
	}{
		{"唷 E0 A1", []byte{0xE0, 0xA1}},
		{"E4 B8", []byte{0xE4, 0xB8}},
		{"E5 BC", []byte{0xE5, 0xBC}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := append(append([]byte(nil), head...), tc.tail...)
			if utf8.Valid(data) {
				t.Fatal("test precondition failed: data is valid UTF-8")
			}
			if !validGBK(data) {
				t.Fatalf("test precondition failed: % X is not valid GBK", tc.tail)
			}
			if _, _, err := DetectFull(data); !errors.Is(err, ErrEncodingAmbiguous) {
				t.Fatalf("DetectFull(gbk tail % X) = %v, want ErrEncodingAmbiguous", tc.tail, err)
			}
			// 用户选 GBK 后仍能正常按 GBK 解码。
			if delim, err := ValidateEncoding(data, GBK); err != nil || delim != ',' {
				t.Fatalf("ValidateEncoding(gbk tail % X) = %q, %v", tc.tail, string(delim), err)
			}
		})
	}
}

// 前面出现"合法 UTF-8 字节"不能证明文件是 UTF-8：GBK「隆」= C2 A1 在 UTF-8
// 里就是「¡」。整份 GBK「隆唷」去掉末尾 E0 A1 后仍合法 UTF-8，但它是完整
// 的 GBK 文件，不能报"文件被截断"。
func TestDetectFullGBKWithUTF8LookingPrefix(t *testing.T) {
	data := encodeGBK(t, "username,email,display_name\r\nlong,long@example.com,隆唷")
	if utf8.Valid(data) {
		t.Fatal("test precondition failed: data is valid UTF-8")
	}
	if !validGBK(data) {
		t.Fatal("test precondition failed: data is not valid GBK")
	}
	if _, _, err := DetectFull(data); !errors.Is(err, ErrEncodingAmbiguous) {
		t.Fatalf("DetectFull(gbk 隆唷) = %v, want ErrEncodingAmbiguous", err)
	}
	// 选择 GBK 后姓名完整。
	delim, err := ValidateEncoding(data, GBK)
	if err != nil || delim != ',' {
		t.Fatalf("ValidateEncoding(gbk 隆唷) = %q, %v", string(delim), err)
	}
	rd, err := NewReader(bytes.NewReader(data), ReaderOptions{Encoding: GBK, Delimiter: delim})
	if err != nil {
		t.Fatal(err)
	}
	header, err := rd.Header()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := rd.Read()
	if err != nil {
		t.Fatal(err)
	}
	if got := rec[ColumnIndex(header, "display_name")]; got != "隆唷" {
		t.Fatalf("display_name = %q, want 隆唷", got)
	}
}

// x/text 的 UTF-16 解码器会把孤立代理项、奇数长度尾字节替换成 U+FFFD，
// 而不是报错。U+FFFD 是合法 UTF-8，不拦住就会带着「�」入库。
func TestDetectFullValidatesUTF16(t *testing.T) {
	text := "username,display_name,email\r\nzhangsan,张三,zhangsan@example.com\r\n"
	for _, tc := range []struct {
		name string
		end  unicode.Endianness
		enc  Encoding
	}{
		{"le", unicode.LittleEndian, UTF16LE},
		{"be", unicode.BigEndian, UTF16BE},
	} {
		body := encodeUTF16(t, text, tc.end)
		if enc, _, err := DetectFull(body); err != nil || enc != tc.enc {
			t.Fatalf("DetectFull(%s chinese) = %q, %v; want %q", tc.name, enc, err, tc.enc)
		}
		// 合法代理对（Emoji）必须保留，不能被从严校验误伤。
		emoji := encodeUTF16(t, "username,display_name,email\r\nzhangsan,😀,z@example.com\r\n", tc.end)
		if enc, _, err := DetectFull(emoji); err != nil || enc != tc.enc {
			t.Fatalf("DetectFull(%s emoji) = %q, %v; want %q", tc.name, enc, err, tc.enc)
		}
	}

	bad := []struct {
		name string
		data []byte
	}{
		{"lone high le", append([]byte{0xFF, 0xFE}, rawUTF16(binary.LittleEndian, 0xD83D)...)},
		{"lone low le", append([]byte{0xFF, 0xFE}, rawUTF16(binary.LittleEndian, 0xDE00)...)},
		{"odd le", append(append([]byte{0xFF, 0xFE}, rawUTF16(binary.LittleEndian, 'a')...), 0x00)},
		{"lone high be", append([]byte{0xFE, 0xFF}, rawUTF16(binary.BigEndian, 0xD83D)...)},
		{"lone low be", append([]byte{0xFE, 0xFF}, rawUTF16(binary.BigEndian, 0xDE00)...)},
		{"odd be", append(append([]byte{0xFE, 0xFF}, rawUTF16(binary.BigEndian, 'a')...), 0x00)},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := DetectFull(tc.data); !errors.Is(err, ErrEncodingInvalidUTF16) {
				t.Fatalf("DetectFull = %v, want ErrEncodingInvalidUTF16", err)
			}
		})
	}
}

// 显式选择 UTF-16 时也要做同样的严格校验，包括无 BOM 的文件。
func TestValidateEncodingValidatesUTF16(t *testing.T) {
	enc := func(end unicode.Endianness) []byte {
		body, err := unicode.UTF16(end, unicode.IgnoreBOM).NewEncoder().
			Bytes([]byte("username,email\r\n张三,zhang@example.com\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	if _, err := ValidateEncoding(enc(unicode.LittleEndian), UTF16LE); err != nil {
		t.Fatalf("valid bomless utf-16le = %v", err)
	}
	if _, err := ValidateEncoding(enc(unicode.BigEndian), UTF16BE); err != nil {
		t.Fatalf("valid bomless utf-16be = %v", err)
	}
	if _, err := ValidateEncoding(rawUTF16(binary.LittleEndian, 0xD83D), UTF16LE); !errors.Is(err, ErrEncodingInvalidUTF16) {
		t.Fatalf("lone surrogate = %v, want ErrEncodingInvalidUTF16", err)
	}
	if _, err := ValidateEncoding([]byte{'a', 0x00, 0x00}, UTF16LE); !errors.Is(err, ErrEncodingInvalidUTF16) {
		t.Fatalf("odd length = %v, want ErrEncodingInvalidUTF16", err)
	}
}

// NUL 是合法 UTF-8/GBK 字节，但 CSV 文本不该出现；自动识别必须和手动选择
// 一样拒绝，且不能误伤正常的 UTF-16（它的 ASCII 字节天然带 0x00）。
func TestDetectFullRejectsNUL(t *testing.T) {
	cases := map[string][]byte{
		"utf-8 no bom": []byte("username,email\r\nu,u@example.com\x00\r\n"),
		"utf-8 bom":    append(append([]byte(nil), bomUTF8...), []byte("username,email\r\nu,u@example.com\x00\r\n")...),
		"gbk":          encodeGBK(t, "username,email\r\nu,u@example.com\x00\r\n"),
	}
	for name, data := range cases {
		if _, _, err := DetectFull(data); !errors.Is(err, ErrEncodingHasNUL) {
			t.Fatalf("%s: DetectFull = %v, want ErrEncodingHasNUL", name, err)
		}
		if _, err := ValidateEncoding(data, UTF8); !errors.Is(err, ErrEncodingHasNUL) {
			t.Fatalf("%s: ValidateEncoding(utf-8) = %v, want ErrEncodingHasNUL", name, err)
		}
	}

	utf16 := encodeUTF16(t, "username,email\r\n张三,z@example.com\r\n", unicode.LittleEndian)
	if _, _, err := DetectFull(utf16); err != nil {
		t.Fatalf("DetectFull(valid utf-16le) = %v", err)
	}
}

// 带 UTF-8 BOM 只说明"想写成 UTF-8"，不能证明内容合法。
// BOM 后面的非法字节必须当场拒绝，而不是当成 UTF-8 交给 CSV Reader。
func TestDetectFullUTF8BOMValidatesBody(t *testing.T) {
	valid := append(append([]byte(nil), bomUTF8...), []byte("username,display_name,email\r\nzhangsan,张三,z@example.com\r\n")...)
	if enc, delim, err := DetectFull(valid); err != nil || enc != UTF8 || delim != ',' {
		t.Fatalf("DetectFull(bom + valid utf-8) = %q %q, %v", enc, string(delim), err)
	}

	broken := append(append([]byte(nil), bomUTF8...), []byte("username,display_name,email\r\nzhangsan,")...)
	broken = append(broken, 0xFF, 0xFE)
	if enc, _, err := DetectFull(broken); err == nil || enc == UTF8 {
		t.Fatalf("DetectFull(bom + invalid bytes) = %q, %v; want error", enc, err)
	}

	truncated := append(append([]byte(nil), bomUTF8...), []byte("username,display_name,email\r\nzhangsan,张三")...)
	truncated = truncated[:len(truncated)-1]
	if _, _, err := DetectFull(truncated); !errors.Is(err, ErrEncodingTruncatedUTF8) {
		t.Fatalf("DetectFull(bom + truncated utf-8) = %v, want ErrEncodingTruncatedUTF8", err)
	}
}

// Detect 的结果必须能真的被 NewReader 读出来，避免"探测对了、解析还是乱码"。
func TestDetectFeedsReader(t *testing.T) {
	data, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("username,display_name,email\r\nzhangsan,张三,zhangsan@example.com\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	enc, delim := Detect(data)
	rd, err := NewReader(bytes.NewReader(data), ReaderOptions{Encoding: enc, Delimiter: delim})
	if err != nil {
		t.Fatal(err)
	}
	header, err := rd.Header()
	if err != nil {
		t.Fatal(err)
	}
	if ColumnIndex(header, "display_name") != 1 {
		t.Fatalf("header = %v", header)
	}
	rec, err := rd.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(rec) != 3 || rec[1] != "张三" {
		t.Fatalf("record = %v, want Chinese name decoded", rec)
	}
}

func TestNormalizeLineEndings(t *testing.T) {
	out, err := io.ReadAll(NormalizeLineEndings(strings.NewReader("a\rb\r\nc\n")))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "a\nb\r\nc\n" {
		t.Fatalf("normalized = %q", out)
	}
}

// 换行规范化必须在编码转换之后执行：UTF-16 的 CR/LF 是两字节码元，
// 在原始字节上替换匹配不到，整份文件会被读成一条记录。
func TestReaderNormalizesLineEndingsAfterDecoding(t *testing.T) {
	cases := []struct {
		name string
		enc  Encoding
		end  unicode.Endianness
		nl   string
	}{
		{"utf-8 bare cr", UTF8, unicode.LittleEndian, "\r"},
		{"utf-8 crlf", UTF8, unicode.LittleEndian, "\r\n"},
		{"utf-16le bare cr", UTF16LE, unicode.LittleEndian, "\r"},
		{"utf-16le crlf", UTF16LE, unicode.LittleEndian, "\r\n"},
		{"utf-16be bare cr", UTF16BE, unicode.BigEndian, "\r"},
		{"utf-16be crlf", UTF16BE, unicode.BigEndian, "\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := "姓名,部门" + tc.nl + "李四,信息中心" + tc.nl
			var body []byte
			if tc.enc == UTF8 {
				body = []byte(text)
			} else {
				body = encodeUTF16(t, text, tc.end)
			}
			r, err := NewReader(bytes.NewReader(body), ReaderOptions{
				Encoding:             tc.enc,
				NormalizeLineEndings: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			header, err := r.Header()
			if err != nil {
				t.Fatal(err)
			}
			if len(header) != 2 || header[0] != "姓名" || header[1] != "部门" {
				t.Fatalf("header = %q, want two columns", header)
			}
			rec, err := r.Read()
			if err != nil {
				t.Fatal(err)
			}
			if len(rec) != 2 || rec[0] != "李四" || rec[1] != "信息中心" {
				t.Fatalf("record = %q", rec)
			}
			// CRLF 只能算一个换行，末尾换行不得再产生空白记录。
			if _, err := r.Read(); err != io.EOF {
				t.Fatalf("extra record after trailing newline: %v", err)
			}
		})
	}
}

func TestWriterDoesNotMutateInput(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, WriterOptions{NoBOM: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := []string{"=1+1", "-5", "备注"}
	original := append([]string(nil), rec...)
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	for i := range original {
		if rec[i] != original[i] {
			t.Fatalf("Write mutated input: %v, want %v", rec, original)
		}
	}
	written, err := csv.NewReader(bytes.NewReader(buf.Bytes())).Read()
	if err != nil {
		t.Fatal(err)
	}
	if written[0] != "'=1+1" || written[1] != "-5" || written[2] != "备注" {
		t.Fatalf("written = %v", written)
	}
}
