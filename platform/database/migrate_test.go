package database

import (
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"
)

func testMigrationFS(table string) fstest.MapFS {
	return fstest.MapFS{
		"migrations/00001_init.sql": &fstest.MapFile{Data: []byte(
			"-- +goose Up\nCREATE TABLE " + table + " (id INTEGER PRIMARY KEY);\n" +
				"-- +goose Down\nDROP TABLE " + table + ";\n")},
	}
}

func TestMigrateAllRejectsDuplicateModulesBeforeCoreMigration(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	err = MigrateAll(db, []Migration{
		{Name: "billing", FS: testMigrationFS("billing_invoices"), Dir: "migrations"},
		{Name: " billing ", FS: testMigrationFS("billing_links"), Dir: "migrations"},
	})
	if err == nil || !strings.Contains(err.Error(), "重复注册") {
		t.Fatalf("duplicate module migration not rejected: %v", err)
	}
	var coreVersionTables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='goose_db_version'`).Scan(&coreVersionTables); err != nil {
		t.Fatal(err)
	}
	if coreVersionTables != 0 {
		t.Fatal("core migration ran despite invalid business migration registration")
	}
}

func TestMigrateAllIsolatesBusinessVersionTableAndIsIdempotent(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	modules := []Migration{{
		Name: "billing", FS: testMigrationFS("billing_invoices"), Dir: "migrations",
	}}
	for i := 0; i < 2; i++ {
		if err := MigrateAll(db, modules); err != nil {
			t.Fatalf("MigrateAll run %d: %v", i+1, err)
		}
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('goose_db_version','goose_billing_db_version','billing_invoices')`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 3 {
		t.Fatalf("expected core version, module version and business tables, got %d", tables)
	}
	var moduleVersion int
	if err := db.QueryRow(`SELECT MAX(version_id) FROM goose_billing_db_version`).Scan(&moduleVersion); err != nil {
		t.Fatal(err)
	}
	if moduleVersion != 1 {
		t.Fatalf("module migration version = %d, want 1", moduleVersion)
	}
}
