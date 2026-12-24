package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/media"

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
	// The unique staging directory must be removed after the archive is
	// published; a leaked .backup-* directory could hold hardlinked media.
	entries, err := os.ReadDir(store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("staging directory leaked: %s", e.Name())
		}
	}
	if err := store.Delete(file.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), file.Name)); !os.IsNotExist(err) {
		t.Fatalf("delete left file: %v", err)
	}
}

func TestCreateSnapshotStaysConsistentDuringMediaMutation(t *testing.T) {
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
	if _, err := db.ExecContext(ctx, `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('logo', 'old.png')`); err != nil {
		t.Fatal(err)
	}
	brand := filepath.Join(data, "media", "branding")
	if err := os.MkdirAll(brand, 0700); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(brand, "old.png")
	if err := os.WriteFile(oldPath, []byte("old-bytes"), 0600); err != nil {
		t.Fatal(err)
	}

	coord := media.NewCoordinator()
	store := NewStore(data, coord)
	var mutateErr error
	var once sync.Once
	file, err := store.Create(ctx, db, func(done, total int, _ int64) {
		if done != 1 {
			return
		}
		once.Do(func() {
			mutateErr = coord.Mutate(func() error {
				if err := os.WriteFile(filepath.Join(brand, "new.png"), []byte("new-bytes"), 0600); err != nil {
					return err
				}
				if _, err := db.ExecContext(ctx, `UPDATE meta SET value = 'new.png' WHERE key = 'logo'`); err != nil {
					return err
				}
				return os.Remove(oldPath)
			})
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if mutateErr != nil {
		t.Fatalf("mutate during backup: %v", mutateErr)
	}

	archive, err := zip.OpenReader(filepath.Join(store.Dir(), file.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	got := map[string]bool{}
	var snapshot []byte
	for _, f := range archive.File {
		got[f.Name] = true
		if f.Name == "db/goweb.db" {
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
	}
	if !got["media/branding/old.png"] || got["media/branding/new.png"] {
		t.Fatalf("archive media set = %v, want old only", got)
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
	var value string
	if err := snap.QueryRow(`SELECT value FROM meta WHERE key = 'logo'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "old.png" {
		t.Fatalf("snapshot logo = %q, want old.png", value)
	}
}

func TestRestoreArchiveContents(t *testing.T) {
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
	if _, err := db.ExecContext(ctx, `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('logo', 'old.png')`); err != nil {
		t.Fatal(err)
	}
	mediaDir := filepath.Join(data, "media", "branding")
	if err := os.MkdirAll(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "old.png"), []byte("old-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	certsDir := filepath.Join(data, "certs")
	if err := os.MkdirAll(certsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certsDir, "server.crt"), []byte("cert"), 0600); err != nil {
		t.Fatal(err)
	}

	store := NewStore(data)
	file, err := store.Create(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(filepath.Join(store.Dir(), file.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()

	restore := t.TempDir()
	for _, f := range archive.File {
		if strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(filepath.Join(restore, filepath.FromSlash(f.Name)), 0700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		dest := filepath.Join(restore, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(rc)
		rc.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(dest, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(restore, "db", "goweb.db")); err != nil {
		t.Fatalf("restored database missing: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(restore, "media", "branding", "old.png")); err != nil || string(body) != "old-bytes" {
		t.Fatalf("restored media=%q err=%v", body, err)
	}
	if body, err := os.ReadFile(filepath.Join(restore, "certs", "server.crt")); err != nil || string(body) != "cert" {
		t.Fatalf("restored cert=%q err=%v", body, err)
	}
	if _, err := os.Stat(filepath.Join(restore, "data")); !os.IsNotExist(err) {
		t.Fatalf("archive unexpectedly contains data/ prefix: %v", err)
	}
	restored, err := sql.Open("sqlite", filepath.Join(restore, "db", "goweb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var value string
	if err := restored.QueryRow(`SELECT value FROM meta WHERE key = 'logo'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "old.png" {
		t.Fatalf("restored metadata logo=%q, want old.png", value)
	}
}

func TestCreateRejectsConcurrentBackup(t *testing.T) {
	store := NewStore(t.TempDir())
	store.createMu.Lock()
	defer store.createMu.Unlock()
	if _, err := store.Create(context.Background(), nil, nil); !errors.Is(err, ErrBackupRunning) {
		t.Fatalf("Create error = %v, want ErrBackupRunning", err)
	}
}

func TestCollectRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privilege on Windows")
	}
	data := t.TempDir()
	media := filepath.Join(data, "media")
	if err := os.MkdirAll(media, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(media, "link")); err != nil {
		t.Fatal(err)
	}
	store := NewStore(data)
	if _, err := store.collect(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "不支持的条目") {
		t.Fatalf("collect symlink error = %v", err)
	}
}

func TestCopyContextStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, err := copyContext(ctx, io.Discard, strings.NewReader("payload"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copy error = %v, want context.Canceled", err)
	}
	if n != 0 {
		t.Fatalf("copied %d bytes after cancellation", n)
	}
}

func TestEnsureTightensExistingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows permissions are ACLs, not Unix mode bits")
	}
	data := t.TempDir()
	dir := filepath.Join(data, DirName)
	if err := os.MkdirAll(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	store := NewStore(data)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0700 {
		t.Fatalf("backup dir mode = %o, want 700", got)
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
