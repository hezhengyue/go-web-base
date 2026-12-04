package logger

import (
	"os"
	"strings"
	"testing"
)

// 写超过阈值后必须产生 .gz 轮转文件，且原文件重新从小开始。
func TestRotatingWriterCompressesOnSize(t *testing.T) {
	dir := t.TempDir()
	rw, err := newRotatingWriter(dir, 1024, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.closeLocked()

	line := []byte(strings.Repeat("x", 600) + "\n")
	if _, err := rw.Write(line); err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Write(line); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var active, gz int
	for _, entry := range entries {
		switch {
		case strings.HasSuffix(entry.Name(), ".log.gz"):
			gz++
		case strings.HasSuffix(entry.Name(), ".log"):
			active++
		}
	}
	if gz != 1 || active != 1 {
		t.Fatalf("after rotation active=%d gz=%d, want 1/1", active, gz)
	}
}
