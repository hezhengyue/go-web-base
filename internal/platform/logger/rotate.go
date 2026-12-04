package logger

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// logMaxBytes 控制单个日志文件的大小。轮转后旧文件 gzip 压缩，
	// 保留 logKeepDays 天；每天首次写入时也会切到新日期文件。
	logMaxBytes = 10 << 20
	logKeepDays = 30
)

// rotatingWriter 把日志写入 <dir>/app-YYYYMMDD.log：
//   - 跨天自动切文件；
//   - 单文件超过 logMaxBytes 时压缩成 app-YYYYMMDD-时分秒.log.gz 并重开；
//   - 每次打开/轮转清理超过保留期的旧日志。
//
// 全部同步执行：日志量不大，避免后台 goroutine 在进程退出时丢最后几行。
type rotatingWriter struct {
	dir      string
	maxBytes int64
	keepDays int

	mu   sync.Mutex
	f    *os.File
	name string
	day  string
	size int64
}

func newRotatingWriter(dir string, maxBytes int64, keepDays int) (*rotatingWriter, error) {
	if maxBytes <= 0 {
		maxBytes = logMaxBytes
	}
	if keepDays <= 0 {
		keepDays = logKeepDays
	}
	w := &rotatingWriter{dir: dir, maxBytes: maxBytes, keepDays: keepDays}
	w.cleanup(time.Now())
	if err := w.openDay(time.Now()); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := time.Now()
	if w.f == nil {
		if err := w.openDay(now); err != nil {
			return 0, err
		}
	}
	if w.day != now.Format("20060102") {
		w.closeLocked()
		w.compressLocked(w.name)
		if err := w.openDay(now); err != nil {
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		w.closeLocked()
		if err := w.compressLocked(w.name); err != nil {
			// 压缩失败时继续追加原文件，宁可单文件变大也不丢日志。
			f, openErr := os.OpenFile(w.name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if openErr != nil {
				return 0, openErr
			}
			w.f = f
			if info, statErr := f.Stat(); statErr == nil {
				w.size = info.Size()
			}
		} else if err := w.openDay(now); err != nil {
			return 0, err
		}
		w.cleanup(now)
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingWriter) openDay(now time.Time) error {
	w.day = now.Format("20060102")
	w.name = filepath.Join(w.dir, "app-"+w.day+".log")
	f, err := os.OpenFile(w.name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.f = f
	if info, err := f.Stat(); err == nil {
		w.size = info.Size()
	} else {
		w.size = 0
	}
	return nil
}

func (w *rotatingWriter) closeLocked() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

// compressLocked 把当前日志压缩成 app-YYYYMMDD-HHMMSS.log.gz 并删除原文件。
func (w *rotatingWriter) compressLocked(name string) error {
	if name == "" {
		return nil
	}
	info, err := os.Stat(name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Size() == 0 {
		return os.Remove(name)
	}
	src, err := os.Open(name)
	if err != nil {
		return err
	}

	base := strings.TrimSuffix(name, ".log")
	dstName := fmt.Sprintf("%s-%d.log.gz", base, time.Now().UnixNano())
	dst, err := os.OpenFile(dstName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = src.Close()
		return err
	}
	gz := gzip.NewWriter(dst)
	if _, err := io.Copy(gz, src); err != nil {
		_ = gz.Close()
		_ = dst.Close()
		_ = src.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = dst.Close()
		_ = src.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		_ = src.Close()
		return err
	}
	// Windows 不允许删除仍打开的文件，先关源文件再删。
	if err := src.Close(); err != nil {
		return err
	}
	return os.Remove(name)
}

// cleanup 删除保留期之外的 app-*.log 和 app-*.log.gz。
func (w *rotatingWriter) cleanup(now time.Time) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-time.Duration(w.keepDays) * 24 * time.Hour)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "app-") {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".log") && !strings.HasSuffix(entry.Name(), ".log.gz") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(w.dir, entry.Name()))
	}
}
