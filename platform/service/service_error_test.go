package service

import (
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hezhengyue/go-web-base/platform/config"
)

// service-error.log 超过上限时必须被截断，否则反复启动失败会让文件无限增长。
func TestTrimServiceErrorLogTruncatesOversizeFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	filler := strings.Repeat("x", serviceErrorMaxBytes-16)
	if _, err := f.WriteString(filler); err != nil {
		t.Fatal(err)
	}
	if err := trimServiceErrorLog(f, 64); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("size = %d, want 0 after trim", info.Size())
	}
}

func TestTrimServiceErrorLogKeepsSmallFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	const content = "keep me\n"
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := trimServiceErrorLog(f, 32); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(content)) {
		t.Fatalf("size = %d, want %d", info.Size(), len(content))
	}
}

// LastError 只读末尾一段，不能因为文件里还有大量历史记录就把整个文件读进内存；
// 无论文件多大，返回的都必须是最后一条非空记录。
func TestLastLineReadsTailOnly(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// 10 个 8 KiB 的块，远大于尾部窗口，最后一行才是要展示的记录。
	block := strings.Repeat("y", serviceErrorTailBytes-1) + "\n"
	for i := 0; i < 10; i++ {
		if _, err := f.WriteString(block); err != nil {
			t.Fatal(err)
		}
	}
	const last = "2026-12-05T10:00:00+08:00 pid=1 stage=serve error=boom\n"
	if _, err := f.WriteString(last); err != nil {
		t.Fatal(err)
	}

	got := lastLine(f)
	if got != strings.TrimSpace(last) {
		t.Fatalf("lastLine = %q, want %q", got, strings.TrimSpace(last))
	}
}

// 空文件或只有换行时返回空串，不能返回残留的半行。
func TestLastLineEmptyFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := lastLine(f); got != "" {
		t.Fatalf("lastLine = %q, want empty", got)
	}
	if _, err := f.WriteString("\n\n"); err != nil {
		t.Fatal(err)
	}
	if got := lastLine(f); got != "" {
		t.Fatalf("lastLine = %q, want empty", got)
	}
}

// 一条错误只能占一行：错误文本里的 CR/LF 换成空格，lastLine 取到的才是
// 完整记录，而不是被换行截断的半句话。
func TestServiceErrorLineSingleLine(t *testing.T) {
	cfg := config.Config{AppDir: `C:\app`}
	line := serviceErrorLine(cfg, "app.Open", errors.New("open data/db: boom\r\nsecond line\nthird"))
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("line = %q, want exactly one trailing newline", line)
	}
	if strings.Contains(line, "\r") {
		t.Fatalf("line = %q, CR was not folded", line)
	}
	if !strings.Contains(line, "boom second line third") {
		t.Fatalf("line = %q, want CR/LF folded into spaces", line)
	}
	if !strings.Contains(line, "stage=app.Open") {
		t.Fatalf("line lost its stage: %q", line)
	}
}

// 单条 error 自己就能超过文件上限（例如底层库把整段响应体放进 error），
// 必须压到单条上限以内，并且截断点保持 UTF-8 合法。
func TestServiceErrorLineTruncatesHugeMessage(t *testing.T) {
	cfg := config.Config{AppDir: "/srv/app"}
	line := serviceErrorLine(cfg, "runtime", errors.New(strings.Repeat("错误", 100_000)))
	if len(line) > serviceErrorMaxLineBytes {
		t.Fatalf("line is %d bytes, want <= %d", len(line), serviceErrorMaxLineBytes)
	}
	if !utf8.ValidString(line) {
		t.Fatal("truncated line is not valid UTF-8")
	}
	if !strings.HasSuffix(line, "…\n") {
		t.Fatalf("line does not end with an ellipsis: %q", line[len(line)-16:])
	}
	if !strings.Contains(line, "stage=runtime") {
		t.Fatalf("line lost its metadata: %q", line[:64])
	}
}

// 直接追加一条比整个文件上限还长的记录，文件也不能超过上限；
// 之后的正常记录仍然能被 lastLine 读到。
func TestAppendServiceErrorCapsFileSize(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	huge := strings.Repeat("x", serviceErrorMaxBytes*2) + "\n"
	if err := appendServiceError(f, huge); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > serviceErrorMaxBytes {
		t.Fatalf("size = %d, want <= %d", info.Size(), serviceErrorMaxBytes)
	}

	if err := appendServiceError(f, "last line\n"); err != nil {
		t.Fatal(err)
	}
	if got := lastLine(f); got != "last line" {
		t.Fatalf("lastLine = %q, want %q", got, "last line")
	}
}

// 截断失败必须变成错误，调用方据此停止追加，而不是继续往坏文件里写。
func TestTrimServiceErrorLogReportsFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "service-error-*.log")
	if err != nil {
		t.Fatal(err)
	}
	f.Close() // 关闭后再 Stat/Truncate 都会失败
	if err := trimServiceErrorLog(f, serviceErrorMaxBytes+1); err == nil {
		t.Fatal("expected an error for an unusable file")
	}
	if err := appendServiceError(f, "line\n"); err == nil {
		t.Fatal("appendServiceError wrote to an unusable file")
	}
}
