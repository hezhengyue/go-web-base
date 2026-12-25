package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 当天日志与外部文件是硬链接时拒绝打开：写日志会改到同一 inode 的另一个
// 路径。Windows 上 os.Link 不需要特权，所以这条用例两边都跑。
func TestNewWithDirRefusesHardlinkedLogFile(t *testing.T) {
	appDir := t.TempDir()
	dir := filepath.Join(appDir, "data", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "shared.log")
	if err := os.WriteFile(target, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "app-"+time.Now().Format("20060102")+".log")
	if err := os.Link(target, name); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}

	NewWithDir("dev", appDir).Info("secret-marker")

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret-marker") {
		t.Fatal("log was written through a hardlink to an external file")
	}
	if string(data) != "original\n" {
		t.Fatalf("external file changed: %q", data)
	}
}

// 正常路径不能被误判：普通日志文件照常创建并写入。
func TestNewWithDirWritesNormalLogFile(t *testing.T) {
	// 日志文件在整个进程生命周期内保持打开（没有 Close API），Windows 上
	// 无法删除仍被占用的文件，所以这里不用 t.TempDir 的强制清理。
	appDir, err := os.MkdirTemp("", "goweb-logtest")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(appDir) })

	NewWithDir("dev", appDir).Info("plain-marker")

	name := filepath.Join(appDir, "data", "logs", "app-"+time.Now().Format("20060102")+".log")
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(data), "plain-marker") {
		t.Fatalf("log file missing content: %q", data)
	}
}
