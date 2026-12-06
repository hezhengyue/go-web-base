package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestCreateArchivesConsistentSnapshot(t *testing.T) {
	data := t.TempDir()
	dbPath := filepath.Join(data, "db", "goweb.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (name) VALUES ('alice')`); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(data, "media", "branding")
	if err := os.MkdirAll(media, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(media, "logo.png"), []byte("png-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "logs", "app.log"), []byte("secret-log"), 0600); err != nil {
		t.Fatal(err)
	}
	// A symlink must not be followed into the archive. Windows needs an
	// elevated privilege to create one, so this part is Unix-only.
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(data, "logs", "app.log"),
			filepath.Join(media, "link.log")); err != nil {
			t.Fatal(err)
		}
	}

	store := NewStore(data)
	var done, total int
	file, err := store.Create(ctx, db, func(d, tt int, _ int64) { done, total = d, tt })
	if err != nil {
		t.Fatal(err)
	}
	if done != total || total == 0 {
		t.Fatalf("progress done=%d total=%d", done, total)
	}
	if !strings.HasPrefix(file.Name, "backup-") || !strings.HasSuffix(file.Name, ".zip") {
		t.Fatalf("name = %q", file.Name)
	}

	archive, err := zip.OpenReader(filepath.Join(store.Dir(), file.Name))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range archive.File {
		got[f.Name] = true
	}
	for _, want := range []string{"manifest.json", "db/goweb.db", "media/branding/logo.png"} {
		if !got[want] {
			t.Fatalf("archive missing %s: %v", want, got)
		}
	}
	if got["logs/app.log"] || got["media/branding/link.log"] {
		t.Fatalf("archive contains excluded files: %v", got)
	}

	var manifest Manifest
	for _, f := range archive.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewDecoder(rc).Decode(&manifest); err != nil {
			t.Fatal(err)
		}
		rc.Close()
	}
	if manifest.Format != "goweb-backup" || manifest.Version != FormatVersion {
		t.Fatalf("manifest = %+v", manifest)
	}

	// The snapshot must be a standalone database with the committed row.
	var snapshot []byte
	for _, f := range archive.File {
		if f.Name != "db/goweb.db" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err = io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	snapPath := filepath.Join(t.TempDir(), "snap.db")
	if err := os.WriteFile(snapPath, snapshot, 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := sql.Open("sqlite", snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var name string
	if err := snap.QueryRow(`SELECT name FROM users WHERE id = 1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "alice" {
		t.Fatalf("snapshot row = %q", name)
	}

	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := store.List()
	if err != nil || len(files) != 1 || files[0].Name != file.Name {
		t.Fatalf("List = %v, %v", files, err)
	}
	if err := store.Delete(file.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), file.Name)); !os.IsNotExist(err) {
		t.Fatalf("delete left file: %v", err)
	}
}

func TestPathRejectsTraversal(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, name := range []string{"", "../x.zip", "a/b.zip", `..\x.zip`, "backup-2026.zip", "backup-20260101-120000.txt"} {
		if _, err := store.Path(name); err == nil {
			t.Fatalf("Path(%q) accepted", name)
		}
	}
	if _, err := store.Path("backup-20260101-120000.zip"); err != nil {
		t.Fatalf("valid name rejected: %v", err)
	}
}
