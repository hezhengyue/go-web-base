package logger

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/your-org/go-web-base/internal/platform/safepath"
)

// logKeepDays 保留最近 180 天的按天日志。日志不压缩：文件名本身就是日期，
// 清理和排障都比按大小切段更直接。
const logKeepDays = 180

// dailyWriter 把日志写入 <dir>/app-YYYYMMDD.log：
//   - 启动时打开当天文件；
//   - 跨天自动切到新文件，并清理超过保留期的旧日志；
//   - 旧版本遗留的 .log.gz 也会在清理时一并删除。
//
// 全部同步执行：日志量不大，避免后台 goroutine 在进程退出时丢最后几行。
type dailyWriter struct {
	dir      string
	keepDays int

	mu   sync.Mutex
	f    *os.File
	name string
	day  string
}

func newDailyWriter(dir string, keepDays int) (*dailyWriter, error) {
	if keepDays <= 0 {
		keepDays = logKeepDays
	}
	w := &dailyWriter{dir: dir, keepDays: keepDays}
	w.cleanup(time.Now())
	if err := w.openDay(time.Now()); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *dailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := time.Now()
	if w.f == nil {
		if err := w.openDay(now); err != nil {
			return 0, err
		}
	}
	if w.day != now.Format("20060102") {
		// 先关旧文件再开新文件；旧文件就是昨天的日志，不能在这里删掉。
		w.closeLocked()
		if err := w.openDay(now); err != nil {
			return 0, err
		}
		w.cleanup(now)
	}
	return w.f.Write(p)
}

func (w *dailyWriter) openDay(now time.Time) error {
	w.day = now.Format("20060102")
	w.name = filepath.Join(w.dir, "app-"+w.day+".log")
	// 目录已经是 0700，但同账号或历史遗留的文件仍可能是符号链接：
	// safepath.OpenFile 先确认是普通文件、无多余硬链接，Unix 下再带
	// O_NOFOLLOW 关掉检查之后被替换的窗口。
	f, err := safepath.OpenFile(w.name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600, "日志文件")
	if err != nil {
		return err
	}
	w.f = f
	return nil
}

func (w *dailyWriter) closeLocked() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

// cleanup 删除保留期之外的 app-*.log 和 app-*.log.gz。按修改时间判断，
// 不依赖文件名格式，旧版本留下的压缩文件也能被回收。
func (w *dailyWriter) cleanup(now time.Time) {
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
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(w.dir, entry.Name()))
	}
}
