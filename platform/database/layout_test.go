package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/config"
)

// 建符号链接需要特权：Windows 上非管理员会被系统策略拦下，而且个别机器上
// 这一步会被安全软件拖到 30 秒。Linux CI 上没有这个问题，所以只在 Windows
// 上默认跳过，需要时用 GOWEB_TEST_SYMLINK=1 强制跑（提权终端里可用）。
func symlinkAvailable(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" && os.Getenv("GOWEB_TEST_SYMLINK") == "" {
		t.Skip("Windows 下创建符号链接需要特权且可能极慢；设置 GOWEB_TEST_SYMLINK=1 强制执行")
	}
}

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
// 外部文件故意用 0644：程序会把数据库收紧到 0600，如果它跟随了链接，
// 这个权限变化就是可见的证据（用 0600 起手则测不出任何东西）。
func TestOpenRefusesSymlinkedLegacyDatabase(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	outside := t.TempDir()
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "real.db")
	if err := os.WriteFile(target, []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	symlinkAvailable(t)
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
	if before.Mode().Perm() != 0644 {
		t.Fatalf("external file mode changed to %04o, link was followed", before.Mode().Perm())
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

// data/ 被替换成符号链接时必须在 chmod 之前拒绝：普通前台启动不走服务
// 安装预检查，这条路径只能靠 Open 自己守。
func TestOpenRefusesSymlinkedDataRoot(t *testing.T) {
	appDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkAvailable(t)
	if err := os.Symlink(outside, filepath.Join(appDir, "data")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open followed a symlinked data root")
	}
	fi, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("external directory mode changed to %04o, link was followed", fi.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(outside, "db")); !os.IsNotExist(err) {
		t.Fatalf("database directory was created outside: %v", err)
	}
}

// 数据库文件本身被换成符号链接时拒绝，且不改动链接目标。
func TestOpenRefusesSymlinkedDatabaseFile(t *testing.T) {
	appDir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(appDir, "data", "db"), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "real.db")
	if err := os.WriteFile(target, []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	symlinkAvailable(t)
	if err := os.Symlink(target, filepath.Join(appDir, "data", "db", "goweb.db")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open followed a symlinked database file")
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("external file mode changed to %04o, link was followed", fi.Mode().Perm())
	}
}

// 数据库路径被换成目录时拒绝，而不是让 sqlite 去打开一个目录。
func TestOpenRefusesDirectoryAsDatabase(t *testing.T) {
	appDir := t.TempDir()

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	if err := os.MkdirAll(cfg.DBPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open accepted a directory as the database file")
	}
}
