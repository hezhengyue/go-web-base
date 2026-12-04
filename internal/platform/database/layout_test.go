package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goweb/internal/config"
)

// 旧版布局的数据库不会被自动搬迁：搬一半（主库走了、WAL 没走）比直接
// 报错危险得多。启动必须拒绝，并且不能动任何旧文件。
func TestOpenRefusesLegacyDatabaseLayout(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(data, "goweb.db")
	for _, suffix := range legacyDBSuffixes {
		if err := os.WriteFile(legacy+suffix, []byte("legacy"+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open accepted the legacy database layout")
	}
	// 旧文件原地保留，新路径不被创建：不会出现"新空库 + 旧 WAL"的半迁移。
	for _, suffix := range legacyDBSuffixes {
		if _, err := os.Stat(legacy + suffix); err != nil {
			t.Fatalf("legacy %s was touched: %v", suffix, err)
		}
	}
	if _, err := os.Stat(cfg.DBPath); !os.IsNotExist(err) {
		t.Fatalf("new database path was created: %v", err)
	}
}

// 旧库是符号链接时也要命中并拒绝，绝不能跟随链接去打开或改权限。
func TestOpenRefusesSymlinkedLegacyDatabase(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	outside := t.TempDir()
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "real.db")
	if err := os.WriteFile(target, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(data, "goweb.db")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open followed a symlinked legacy database")
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != 0600 {
		t.Fatalf("external file mode changed to %04o", before.Mode().Perm())
	}
}

// 旧品牌目录（data/branding）同样会阻断启动，避免升级后 Logo 静默丢失。
func TestOpenRefusesLegacyBrandingDir(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	if err := os.MkdirAll(filepath.Join(data, "branding"), 0o755); err != nil {
		t.Fatal(err)
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open accepted the legacy branding directory")
	}
	if _, err := os.Stat(filepath.Join(data, "branding")); err != nil {
		t.Fatalf("legacy branding dir was touched: %v", err)
	}
}

// 新布局：库在 data/db 下，Open 直接读写该文件，不额外创建旧路径。
func TestOpenUsesNewDatabasePath(t *testing.T) {
	appDir := t.TempDir()

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	db, err := Open(cfg)
	if err != nil {
		t.Fatalf("open with new layout: %v", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(context.Background(), `CREATE TABLE marker (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		t.Fatalf("database missing at %s: %v", cfg.DBPath, err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "data", "goweb.db")); !os.IsNotExist(err) {
		t.Fatalf("legacy path was created: %v", err)
	}
	// 关闭后还能用同一路径读回，说明打开的就是这个文件。
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT count(*) FROM marker`).Scan(&n); err != nil {
		t.Fatalf("read marker table: %v", err)
	}
}
