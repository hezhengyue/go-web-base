//go:build unix

package database

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/config"
)

// 数据库存在第二个硬链接时拒绝启动：chmod 0600 会连带改掉同一 inode 的
// 另一个路径，写入也会被对方看见。
func TestOpenRefusesHardlinkedDatabase(t *testing.T) {
	appDir := t.TempDir()
	outside := t.TempDir()

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "shared.db")
	if err := os.WriteFile(target, []byte("shared"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, cfg.DBPath); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}

	if _, err := Open(cfg); err == nil {
		t.Fatal("Open accepted a hardlinked database file")
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("shared inode mode changed to %04o", fi.Mode().Perm())
	}
}
