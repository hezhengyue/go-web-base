package csvx

import (
	"bytes"
	"encoding/csv"
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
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
	src := bom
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
	if !bytes.HasPrefix(buf.Bytes(), bom) {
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
	if bytes.HasPrefix(buf.Bytes(), bom) {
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
