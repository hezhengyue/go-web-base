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

// 旧版本把库和品牌文件直接放在 data/ 下。升级后第一次启动必须整体搬到
// data/db 与 data/media/branding，并且 -wal 要跟着走，否则已提交的日志会丢。
func TestMigrateLegacyLayoutMovesDatabaseAndBranding(t *testing.T) {
	data := t.TempDir()
	legacyDB := filepath.Join(data, "goweb.db")
	for _, suffix := range legacyDBSuffixes {
		if err := os.WriteFile(legacyDB+suffix, []byte("legacy"+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	legacyBrand := filepath.Join(data, "branding")
	if err := os.MkdirAll(legacyBrand, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyBrand, "logo-abc.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := migrateLegacyLayout(data); err != nil {
		t.Fatalf("migrate legacy layout: %v", err)
	}

	for _, suffix := range legacyDBSuffixes {
		got, err := os.ReadFile(filepath.Join(data, "db", "goweb.db"+suffix))
		if err != nil {
			t.Fatalf("read migrated %s: %v", suffix, err)
		}
		if string(got) != "legacy"+suffix {
			t.Fatalf("migrated %s = %q", suffix, got)
		}
		if _, err := os.Lstat(filepath.Join(data, "goweb.db"+suffix)); !os.IsNotExist(err) {
			t.Fatalf("legacy %s still present", suffix)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "media", "branding", "logo-abc.png")); err != nil {
		t.Fatalf("branding file not moved: %v", err)
	}
	if _, err := os.Stat(legacyBrand); !os.IsNotExist(err) {
		t.Fatalf("legacy branding dir still present: %v", err)
	}
}

// 新布局和旧布局同时存在时，说明有人手工拷过库。宁可启动失败并提示，
// 也不能覆盖任何一份：静默选一边等于丢数据。
func TestMigrateLegacyLayoutRefusesWhenBothDatabasesExist(t *testing.T) {
	data := t.TempDir()
	for _, path := range []string{
		filepath.Join(data, "goweb.db"),
		filepath.Join(data, "db", "goweb.db"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("db"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := migrateLegacyLayout(data)
	if err == nil {
		t.Fatal("migrate accepted two databases")
	}
	for _, path := range []string{
		filepath.Join(data, "goweb.db"),
		filepath.Join(data, "db", "goweb.db"),
	} {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatalf("%s was touched: %v", path, statErr)
		}
	}
}

// 目标目录已存在（例如先手工建过）时只补搬缺失的文件，不覆盖同名文件。
func TestMigrateLegacyBrandingMergesIntoExistingDir(t *testing.T) {
	data := t.TempDir()
	legacy := filepath.Join(data, "branding")
	target := filepath.Join(data, "media", "branding")
	for _, dir := range []string{legacy, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(legacy, "old.png"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 同名文件以新目录里的为准。
	if err := os.WriteFile(filepath.Join(legacy, "same.png"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "same.png"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := migrateLegacyLayout(data); err != nil {
		t.Fatalf("merge branding: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "old.png")); err != nil || string(b) != "old" {
		t.Fatalf("old.png = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "same.png")); err != nil || string(b) != "new" {
		t.Fatalf("same.png was overwritten: %q, %v", b, err)
	}
}

// 端到端：旧路径上的既有数据库必须被搬到 data/db，Open 之后读到的仍是原来
// 那些数据，而不是在 data/db 新建一个空库。
func TestOpenMigratesLegacyDatabaseInPlace(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(data, "goweb.db")
	raw, err := sql.Open("sqlite", config.SQLiteDSN(legacyPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE marker (v TEXT NOT NULL); INSERT INTO marker VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	var cfg config.Config
	cfg.SetAppDir(appDir)
	cfg.ConnTimeout = 5 * time.Second
	db, err := Open(cfg)
	if err != nil {
		t.Fatalf("open after layout change: %v", err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRowContext(context.Background(), `SELECT v FROM marker`).Scan(&got); err != nil {
		t.Fatalf("read migrated row: %v", err)
	}
	if got != "kept" {
		t.Fatalf("migrated row = %q", got)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy database still at %s", legacyPath)
	}
}
