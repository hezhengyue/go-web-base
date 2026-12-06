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
	"time"

	"goweb/internal/platform/safepath"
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

// Store owns the backup directory. All names coming from HTTP must pass
// Path, which rejects separators, "..", and anything not produced by Create.
type Store struct {
	dir string
}

// NewStore anchors backups under <data>/backups.
func NewStore(dataDir string) *Store {
	return &Store{dir: filepath.Join(dataDir, DirName)}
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
// filesystem operation.
func (s *Store) Delete(name string) error {
	path, err := s.Path(name)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("备份文件不是普通文件")
	}
	return os.Remove(path)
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
	tmp := filepath.Join(s.dir, "."+name+".tmp")
	snapshot := filepath.Join(s.dir, "."+name+".db")
	_ = os.Remove(tmp)
	_ = os.Remove(snapshot)
	defer os.Remove(snapshot)
	defer os.Remove(tmp)

	if err := s.snapshotDB(ctx, db, snapshot); err != nil {
		return File{}, err
	}
	entries, err := s.collect(ctx, snapshot)
	if err != nil {
		return File{}, err
	}

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return File{}, fmt.Errorf("create backup archive: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()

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
		n, err := writeFile(zw, entry.source, entry.name)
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

// collect lists regular files in a deterministic order. Symlinks and special
// files are skipped: a backup should copy bytes, not follow links outside data/.
func (s *Store) collect(ctx context.Context, snapshot string) ([]entry, error) {
	out := []entry{{source: snapshot, name: "db/goweb.db"}}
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
			if d.IsDir() {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dataDir, path)
			if err != nil {
				return err
			}
			out = append(out, entry{source: path, name: filepath.ToSlash(rel)})
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("collect %s: %w", sub, err)
		}
	}
	return out, nil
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

func writeFile(zw *zip.Writer, source, name string) (int64, error) {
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
	n, err := io.Copy(w, f)
	if err != nil {
		return n, fmt.Errorf("write %s: %w", name, err)
	}
	return n, nil
}
