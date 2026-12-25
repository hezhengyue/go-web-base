package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 同一天写入必须追加到同一个 app-YYYYMMDD.log，不再按大小切段。
func TestDailyWriterUsesOneFilePerDay(t *testing.T) {
	dir := t.TempDir()
	dw, err := newDailyWriter(dir, logKeepDays)
	if err != nil {
		t.Fatal(err)
	}
	defer dw.closeLocked()

	line := []byte("hello\n")
	if _, err := dw.Write(line); err != nil {
		t.Fatal(err)
	}
	if _, err := dw.Write(line); err != nil {
		t.Fatal(err)
	}

	name := "app-" + time.Now().Format("20060102") + ".log"
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "hello"); got != 2 {
		t.Fatalf("log lines = %d, want 2", got)
	}
}

// 超过 180 天的日志（含旧版 .log.gz）要在启动/跨天清理时删除。
func TestDailyWriterCleanupRemovesOldLogs(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "app-20200101.log")
	if err := os.WriteFile(old, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldGz := filepath.Join(dir, "app-20200101-120000.log.gz")
	if err := os.WriteFile(oldGz, []byte("old-gz"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-200 * 24 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldGz, past, past); err != nil {
		t.Fatal(err)
	}

	dw, err := newDailyWriter(dir, logKeepDays)
	if err != nil {
		t.Fatal(err)
	}
	defer dw.closeLocked()

	for _, path := range []string{old, oldGz} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still exists, err=%v", filepath.Base(path), err)
		}
	}
}
