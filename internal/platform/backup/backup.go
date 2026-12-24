// Package backup creates and manages whole-instance backups: one ZIP with a
// consistent SQLite snapshot plus media and TLS material. It deliberately does
// not restore anything; restore stays a stop-the-service, manual operation.
package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/your-org/go-web-base/internal/platform/media"
	"github.com/your-org/go-web-base/internal/platform/safepath"
)

const (
	// DirName is the backup directory under data/. It is excluded from backups
	// so a backup never contains previous backups.
	DirName = "backups"
	// FormatVersion is written into manifest.json and checked by restores.
	FormatVersion = 1
	// MaxNameLen bounds a backup filename accepted from the URL.
	MaxNameLen = 96
)

var namePattern = regexp.MustCompile(`^backup-[0-9]{8}-[0-9]{6}(-[0-9]+)?\.zip$`)

// File describes one completed backup.
type File struct {
	Name    string
	Size    int64
	ModTime time.Time
}

// Manifest is the first entry of every archive. It lets a restore tool tell a
// GOWeb backup apart from an arbitrary ZIP before touching data.
type Manifest struct {
	Format    string    `json:"format"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Database  string    `json:"database"`
	Includes  []string  `json:"includes"`
}

// ErrBackupRunning means another Create is already writing an archive. Backups
// are deliberately single-flight: the files are large and the temporary staging
// directory must never be shared between two jobs.
var ErrBackupRunning = errors.New("另一个备份任务正在运行")

// Store owns the backup directory. All names coming from HTTP must pass
// Path, which rejects separators, "..", and anything not produced by Create.
type Store struct {
	dir      string
	media    *media.Coordinator
	createMu sync.Mutex
}

// NewStore anchors backups under <data>/backups. The coordinator must be the
// same instance injected into every module that mutates data/media; omitting it
// creates a private one, which is only appropriate for isolated tests.
func NewStore(dataDir string, coord ...*media.Coordinator) *Store {
	var c *media.Coordinator
	if len(coord) > 0 {
		c = coord[0]
	}
	if c == nil {
		c = media.NewCoordinator()
	}
	return &Store{dir: filepath.Join(dataDir, DirName), media: c}
}

// Dir returns the backup directory.
func (s *Store) Dir() string { return s.dir }

// Ensure creates the backup directory with owner-only permissions. The path is
// checked with safepath first: a symlink or junction here would let archive
// writes escape data/.
func (s *Store) Ensure() error {
	clean, err := safepath.Dir(s.dir, "备份目录")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(clean, 0700); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	// MkdirAll does not tighten a directory that already exists with broader
	// permissions. chmod is a no-op for Windows ACLs (handled by service
	// Prepare), but it matters on Unix and for directories created by hand.
	if err := os.Chmod(clean, 0700); err != nil {
		return fmt.Errorf("tighten backup directory permissions: %w", err)
	}
	return nil
}

// Path validates name and returns its absolute path. It never follows a
// caller-supplied directory component.
func (s *Store) Path(name string) (string, error) {
	if name == "" || len(name) > MaxNameLen || !namePattern.MatchString(name) {
		return "", errors.New("备份文件名不合法")
	}
	dir, err := safepath.Dir(s.dir, "备份目录")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// List returns completed backups, newest first.
func (s *Store) List() ([]File, error) {
	if err := s.Ensure(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read backup directory: %w", err)
	}
	out := make([]File, 0, len(entries))
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if _, err := s.Path(e.Name()); err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{Name: e.Name(), Size: info.Size(), ModTime: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// Delete removes one completed backup. The name is validated before any
// filesystem operation, and safepath.File re-checks the whole path chain
// (symlinks, junctions, extra hard links) before remove: os.Remove follows
// the same path resolution as os.Open, so download and delete must share
// this check. No handle is opened here because Windows cannot remove an
// open file.
func (s *Store) Delete(name string) error {
	path, err := s.Path(name)
	if err != nil {
		return err
	}
	clean, err := safepath.File(path, "备份文件")
	if err != nil {
		return err
	}
	return os.Remove(clean)
}

// Progress receives completed file counts. total is the number of archive
// entries known before writing starts (manifest included).
type Progress func(done, total int, bytes int64)

// Create writes a new backup and returns its metadata. The database snapshot
// uses VACUUM INTO, so it is transactionally consistent even while the service
// keeps serving requests. The archive contains:
//
//	manifest.json
//	db/goweb.db
//	media/...
//	certs/...
//
// Logs and the backups directory are intentionally excluded.
func (s *Store) Create(ctx context.Context, db *sql.DB, report Progress) (File, error) {
	if err := s.Ensure(); err != nil {
		return File{}, err
	}
	// Single-flight: a failed TryLock must not touch any file. This also makes
	// the final-name check below safe from another backup in this process.
	if !s.createMu.TryLock() {
		return File{}, ErrBackupRunning
	}
	defer s.createMu.Unlock()

	now := time.Now()
	name := "backup-" + now.Format("20060102-150405") + ".zip"
	for i := 2; ; i++ {
		_, statErr := os.Lstat(filepath.Join(s.dir, name))
		if errors.Is(statErr, os.ErrNotExist) {
			break
		}
		if statErr != nil {
			return File{}, fmt.Errorf("check backup name: %w", statErr)
		}
		name = fmt.Sprintf("backup-%s-%d.zip", now.Format("20060102-150405"), i)
	}
	final, err := s.Path(name)
	if err != nil {
		return File{}, err
	}
	// Every intermediate media/DB file lives in this unique staging directory.
	// It is outside data/ so service preflight never sees a temporary hardlink,
	// and a second job cannot delete or reuse another job's files. The archive
	// temp file is created separately inside data/backups, so publishing is a
	// same-directory rename.
	stage, err := os.MkdirTemp("", "goweb-backup-")
	if err != nil {
		return File{}, fmt.Errorf("create backup staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	snapshot := filepath.Join(stage, "db", "goweb.db")
	if err := os.MkdirAll(filepath.Dir(snapshot), 0700); err != nil {
		return File{}, fmt.Errorf("create snapshot directory: %w", err)
	}

	// Hold the shared media lock while the database snapshot and the media tree
	// are staged. Media mutations (save new file → update DB → delete old file)
	// take the exclusive side of the same lock, so the archive cannot pair a
	// database pointing at old.png with a media tree containing only new.png.
	var entries []entry
	err = s.media.Snapshot(func() error {
		if err := s.snapshotDB(ctx, db, snapshot); err != nil {
			return err
		}
		var collectErr error
		entries, collectErr = s.collect(ctx, stage)
		return collectErr
	})
	if err != nil {
		return File{}, err
	}

	tmpFile, err := os.CreateTemp(s.dir, "."+name+"-*.zip")
	if err != nil {
		return File{}, fmt.Errorf("create backup archive: %w", err)
	}
	tmp := tmpFile.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmpFile.Close()
			_ = os.Remove(tmp)
		}
	}()
	f := tmpFile

	zw := zip.NewWriter(f)
	done := 0
	var written int64
	total := len(entries) + 1 // manifest
	if err := writeManifest(zw, now); err != nil {
		_ = zw.Close()
		return File{}, err
	}
	done++
	if report != nil {
		report(done, total, written)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return File{}, err
		}
		n, err := writeFile(ctx, zw, entry.source, entry.name)
		if err != nil {
			_ = zw.Close()
			return File{}, err
		}
		written += n
		done++
		if report != nil {
			report(done, total, written)
		}
	}
	if err := zw.Close(); err != nil {
		return File{}, fmt.Errorf("finish backup archive: %w", err)
	}
	if err := f.Sync(); err != nil {
		return File{}, fmt.Errorf("sync backup archive: %w", err)
	}
	if err := f.Close(); err != nil {
		return File{}, fmt.Errorf("close backup archive: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		return File{}, fmt.Errorf("publish backup archive: %w", err)
	}
	ok = true
	info, err := os.Stat(final)
	if err != nil {
		return File{}, err
	}
	return File{Name: name, Size: info.Size(), ModTime: info.ModTime()}, nil
}

// snapshotDB writes a consistent copy of the live database. VACUUM INTO takes
// a read lock and produces a standalone file without WAL/SHM sidecars.
func (s *Store) snapshotDB(ctx context.Context, db *sql.DB, dest string) error {
	// SQLite requires the destination not to exist. The path is fully under
	// our control (data/backups, generated name), so quoting is sufficient.
	quoted := strings.ReplaceAll(dest, "'", "''")
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+quoted+"'"); err != nil {
		return fmt.Errorf("snapshot database: %w", err)
	}
	return nil
}

type entry struct {
	source string
	name   string
}

// collect stages every regular file under media/ and certs/ into stage, then
// returns archive entries pointing at the staged copies. Symlinks, junction-like
// entries and special files are errors: silently skipping them would produce an
// incomplete backup that still looks successful. A missing media/ or certs/
// directory is allowed because a fresh instance may not have created it yet.
func (s *Store) collect(ctx context.Context, stage string) ([]entry, error) {
	out := []entry{{source: filepath.Join(stage, "db", "goweb.db"), name: "db/goweb.db"}}
	dataDir := filepath.Dir(s.dir)
	for _, sub := range []string{"media", "certs"} {
		root := filepath.Join(dataDir, sub)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if path == root && !d.IsDir() {
				return fmt.Errorf("备份目录 %s 不是目录（%s）", root, d.Type())
			}
			if d.IsDir() {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
				return fmt.Errorf("备份目录 %s 包含不支持的条目 %s（%s）；请先清理后再备份", sub, path, d.Type())
			}
			rel, err := filepath.Rel(dataDir, path)
			if err != nil {
				return err
			}
			dest := filepath.Join(stage, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return fmt.Errorf("create staging directory for %s: %w", rel, err)
			}
			if err := stageFile(ctx, path, dest); err != nil {
				return fmt.Errorf("stage %s: %w", rel, err)
			}
			out = append(out, entry{source: dest, name: filepath.ToSlash(rel)})
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("collect %s: %w", sub, err)
		}
	}
	return out, nil
}

// stageFile prefers a hard link: media files are immutable, and the link keeps
// the bytes alive after a later mutation deletes the original path. Filesystems
// without hard-link support (or cross-device links) fall back to a context-aware
// copy while the media snapshot lock is still held.
func stageFile(ctx context.Context, source, dest string) error {
	if err := os.Link(source, dest); err == nil {
		return nil
	}
	return copyFile(ctx, source, dest)
}

func copyFile(ctx context.Context, source, dest string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dest)
		}
	}()
	if _, err := copyContext(ctx, out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

// contextReader stops a copy at chunk boundaries once the worker is cancelled.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func copyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	return io.CopyBuffer(dst, contextReader{ctx: ctx, r: src}, make([]byte, 256<<10))
}

func writeManifest(zw *zip.Writer, now time.Time) error {
	m := Manifest{
		Format: "goweb-backup", Version: FormatVersion, CreatedAt: now,
		Database: "db/goweb.db", Includes: []string{"db", "media", "certs"},
	}
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	w, err := zw.Create("manifest.json")
	if err != nil {
		return err
	}
	_, err = w.Write(append(body, '\n'))
	return err
}

func writeFile(ctx context.Context, zw *zip.Writer, source, name string) (int64, error) {
	info, err := os.Stat(source)
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", name, err)
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return 0, err
	}
	header.Name = name
	header.Method = zip.Deflate
	w, err := zw.CreateHeader(header)
	if err != nil {
		return 0, err
	}
	f, err := os.Open(source)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", name, err)
	}
	defer f.Close()
	n, err := copyContext(ctx, w, f)
	if err != nil {
		return n, fmt.Errorf("write %s: %w", name, err)
	}
	return n, nil
}
