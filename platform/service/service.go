// Package service integrates the application with the operating system service
// manager through github.com/kardianos/service. The dependency is compiled into
// the single binary; there is no WinSW or wrapper executable.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	kservice "github.com/kardianos/service"

	"github.com/hezhengyue/go-web-base/internal/app"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/logger"
	"github.com/hezhengyue/go-web-base/platform/safepath"
)

const (
	Name        = "goweb"
	DisplayName = "GoWeb"
	Description = "GoWeb web application with built-in HTTPS"

	// startupTimeout bounds how long the service manager waits for the HTTP
	// listener. It is a readiness deadline, not a fixed sleep.
	startupTimeout = 8 * time.Second
)

// Metadata parameterizes the OS service identity. Base standalone uses
// DefaultMetadata (goweb); business projects derive their own metadata from
// their AppID/DisplayName so independent products do not collide.
type Metadata struct {
	Name        string
	DisplayName string
	Description string
	LinuxUser   string
}

// DefaultMetadata returns Base's built-in service identity.
func DefaultMetadata() Metadata {
	return Metadata{Name: Name, DisplayName: DisplayName, Description: Description, LinuxUser: "goweb"}
}

// NormalizeMetadata fills empty defaults from Base and validates names.
func NormalizeMetadata(m Metadata) (Metadata, error) {
	m.Name = strings.TrimSpace(m.Name)
	m.DisplayName = strings.TrimSpace(m.DisplayName)
	m.Description = strings.TrimSpace(m.Description)
	m.LinuxUser = strings.TrimSpace(m.LinuxUser)
	if m.Name == "" {
		m.Name = Name
	}
	if m.DisplayName == "" {
		m.DisplayName = Name
	}
	if m.Description == "" {
		m.Description = m.DisplayName + " web application with built-in HTTPS"
	}
	if m.LinuxUser == "" {
		m.LinuxUser = m.Name
	}
	for label, value := range map[string]string{"服务名": m.Name, "Linux 服务账号": m.LinuxUser} {
		if !serviceNamePattern.MatchString(value) {
			return Metadata{}, fmt.Errorf("%s %q 不合法：仅允许小写字母、数字、下划线和连字符，且以字母开头", label, value)
		}
	}
	return m, nil
}

var serviceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,40}$`)

// OSConfig builds the kardianos configuration for Base's default identity.
func OSConfig(cfg config.Config) *kservice.Config {
	return OSConfigFor(cfg, DefaultMetadata())
}

// OSConfigFor builds the kardianos configuration with custom service metadata.
func OSConfigFor(cfg config.Config, meta Metadata) *kservice.Config {
	exe, err := os.Executable()
	if err == nil {
		if resolved, e := filepath.EvalSymlinks(exe); e == nil {
			exe = resolved
		}
		exe = filepath.Clean(exe)
	}

	if m, err := NormalizeMetadata(meta); err == nil {
		meta = m
	}
	user := ""
	switch runtime.GOOS {
	case "windows":
		// Windows CreateService returns a misleading 1115 "shutdown in progress"
		// when a built-in account is supplied during creation. Install with the
		// default LocalSystem account, then switch to LocalService through
		// sc.exe in AfterInstall.
		user = ""
	case "linux":
		user = meta.LinuxUser
	}

	options := kservice.KeyValue{}
	if runtime.GOOS == "linux" {
		options["SystemdScript"] = systemdScript
		options["Restart"] = "on-failure"
	}
	if runtime.GOOS == "windows" {
		// Create the service disabled. AfterInstall switches it to
		// LocalService and only then enables delayed automatic startup, so a
		// crash between Install and AfterInstall cannot leave an auto-start
		// LocalSystem service behind.
		options["StartType"] = "disabled"
		options["DelayedAutoStart"] = false
		options["OnFailure"] = "restart"
		options["OnFailureDelayDuration"] = "5s"
		options["OnFailureResetPeriod"] = 60
	}

	return &kservice.Config{
		Name:             meta.Name,
		DisplayName:      meta.DisplayName,
		Description:      meta.Description,
		Executable:       exe,
		WorkingDirectory: cfg.AppDir,
		UserName:         user,
		Option:           options,
	}
}

// RollbackInstall removes a service created earlier in the same install
// transaction when post-install configuration fails. It disables automatic
// startup first, then stops and uninstalls, so a service that was created as
// LocalSystem cannot survive as an auto-start SYSTEM service.
func RollbackInstall(s kservice.Service) error {
	return RollbackInstallFor(s, Name)
}

// RollbackInstallFor is RollbackInstall for custom service names.
func RollbackInstallFor(s kservice.Service, serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = Name
	}
	disableErr := DisableAutoStartFor(serviceName)
	// Stop is best-effort: the service may never have started. Uninstall is the
	// operation that decides whether the rollback actually succeeded.
	_ = s.Stop()
	uninstallErr := s.Uninstall()
	if uninstallErr == nil || errors.Is(uninstallErr, kservice.ErrNotInstalled) {
		return nil
	}
	if disableErr != nil {
		return errors.Join(disableErr, fmt.Errorf("卸载服务: %w", uninstallErr))
	}
	return fmt.Errorf("卸载服务: %w", uninstallErr)
}

// Program is the kardianos service lifecycle adapter. Start launches the HTTP
// server in a goroutine and waits for the listener to become ready before it
// reports success; Stop cancels it.
// Runner is the started application lifecycle used by Program. Base's
// internal app.Runtime and platform/baseapp.Runtime both satisfy it.
type Runner interface {
	Run(context.Context) error
	WaitReady(context.Context) error
	Close() error
}

// OpenFunc builds a Runner without triggering first-run bootstrap.
type OpenFunc func(cfg config.Config, log *slog.Logger, allowBootstrap bool) (Runner, error)

type Program struct {
	cfg config.Config
	log *slog.Logger

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	rt     Runner
	open   OpenFunc

	// exitOnError makes a fatal runtime failure end the service process with a
	// non-zero status, so systemd/Windows can apply restart policy instead of
	// showing a healthy service that no longer serves HTTP.
	exitOnError bool
}

// NewProgram creates a lifecycle adapter for Base standalone (internal app.Open).
// Business projects should use NewProgramWith with their baseapp opener.
func NewProgram(cfg config.Config, log *slog.Logger) *Program {
	return NewProgramWith(cfg, log, func(c config.Config, l *slog.Logger, allowBootstrap bool) (Runner, error) {
		return app.Open(c, l, allowBootstrap)
	})
}

// NewProgramWith creates a lifecycle adapter backed by a custom application
// opener (for example baseapp.Open).
func NewProgramWith(cfg config.Config, log *slog.Logger, open OpenFunc) *Program {
	if log == nil {
		log = slog.Default()
	}
	if open == nil {
		open = func(c config.Config, l *slog.Logger, allowBootstrap bool) (Runner, error) {
			return app.Open(c, l, allowBootstrap)
		}
	}
	return &Program{cfg: cfg, log: log, open: open}
}

// SetLogger replaces the logger before the service starts.
func (p *Program) SetLogger(log *slog.Logger) {
	if log != nil {
		p.log = log
	}
}

// SetExitOnError enables process termination on a fatal runtime failure. It is
// set once by the service entry point before Start; tests can leave it off.
func (p *Program) SetExitOnError(enabled bool) { p.exitOnError = enabled }

// Start opens the already-initialised database and starts serving. A service
// manager must never trigger first-run initialisation: there is no terminal to
// show the factory credentials.
func (p *Program) Start(s kservice.Service) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done != nil {
		return errors.New("service is already running")
	}
	// 服务管理器可能直接调用 Start（不经过 main 的前置检查）：在打开数据库、
	// 证书和品牌目录之前再确认一次 data/ 可用。
	if _, err := database.CheckDataRoot(p.cfg.DataDir); err != nil {
		// 数据目录不可用时连错误日志都不写进去：这里正是那条不可用的路径，
		// 写 breadcrumb 会把文件落进挂载目录或链接目标。只走服务日志/stderr。
		p.log.Error("service start failed", "app_dir", p.cfg.AppDir, "error", err)
		return err
	}
	rt, err := p.open(p.cfg, p.log, false)
	if err != nil {
		p.log.Error("service start failed", "app_dir", p.cfg.AppDir, "error", err)
		writeServiceError(p.cfg, "app.Open", err)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.rt = rt
	p.done = make(chan struct{})
	go func() {
		defer close(p.done)
		defer rt.Close()
		if err := rt.Run(ctx); err != nil && ctx.Err() == nil {
			p.log.Error("service stopped with error", "error", err)
			writeServiceError(p.cfg, "runtime", err)
			if p.exitOnError {
				os.Exit(1)
			}
		}
	}()

	// Do not report success until the TCP listener is actually bound. This is
	// what closes the "service Running but port closed" race.
	readyCtx, cancelReady := context.WithTimeout(context.Background(), startupTimeout)
	err = rt.WaitReady(readyCtx)
	cancelReady()
	if err != nil {
		cancel()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
		}
		p.cancel, p.done, p.rt = nil, nil, nil
		p.log.Error("service did not become ready", "app_dir", p.cfg.AppDir, "error", err)
		writeServiceError(p.cfg, "ready", err)
		return fmt.Errorf("web listener did not become ready: %w", err)
	}
	return nil
}

// Stop cancels the HTTP server and waits for graceful shutdown.
func (p *Program) Stop(s kservice.Service) error {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.cancel, p.done, p.rt = nil, nil, nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return nil
}

// Shutdown uses the same path as Stop; kardianos calls it when the machine is
// being shut down or restarted.
func (p *Program) Shutdown(s kservice.Service) error { return p.Stop(s) }

// 服务错误日志只作为启动失败的 breadcrumb：单文件上限 256 KiB，超过就截断
// 重写，避免反复重启时无限增长；单条记录也有上限，防止一个超长 error 自己
// 就把文件撑爆；LastError 只读末尾一小段。
const (
	serviceErrorMaxBytes  = 256 << 10
	serviceErrorTailBytes = 8 << 10
	// serviceErrorMaxLineBytes 是单条 breadcrumb 的上限。错误文本往往来自
	// 底层库（可能带上整段响应体），不截断的话 trim 之后仍会写进一条
	// 超过文件上限的记录。
	serviceErrorMaxLineBytes = 64 << 10
)

// writeServiceError leaves a small breadcrumb for failures that happen before
// the service logger or the HTTP server is available. 它跑在启动最早阶段，
// 所以自己也走完整的 data/ 检查（目录、挂载点、文件系统、链接）：目录不可用
// 时宁可不记录，也不能把文件写进挂载目录或链接目标。
func writeServiceError(cfg config.Config, stage string, err error) {
	dir := filepath.Join(cfg.AppDir, "data")
	cleanDir, checkErr := database.CheckDataRoot(dir)
	if checkErr != nil {
		return
	}
	if err := os.MkdirAll(cleanDir, 0700); err != nil {
		return
	}
	path := filepath.Join(cleanDir, "service-error.log")
	f, openErr := safepath.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600, "服务错误日志")
	if openErr != nil {
		return
	}
	defer f.Close()
	// 这里没有可用的 logger，写失败只能放弃；但不能在截断失败后继续追加，
	// 那样文件会重新长过上限。
	_ = appendServiceError(f, serviceErrorLine(cfg, stage, err))
}

// serviceErrorLine 格式化一条 breadcrumb：错误文本里的 CR/LF 换成空格，
// 保证一条错误只占一行，lastLine 读到的永远是完整记录。
func serviceErrorLine(cfg config.Config, stage string, err error) string {
	msg := "unknown error"
	if err != nil {
		// 先按单条上限砍掉尾巴，再做空白折叠：错误文本可能有几 MB，
		// 直接 Fields 会切出成百上千万个片段。
		msg = strings.Join(strings.Fields(truncateBytes(err.Error(), serviceErrorMaxLineBytes)), " ")
	}
	if msg == "" {
		msg = "unknown error"
	}
	line := fmt.Sprintf("%s pid=%d stage=%s app_dir=%s error=%s",
		time.Now().Format(time.RFC3339), os.Getpid(), stage, cfg.AppDir, strings.Join(strings.Fields(msg), " "))
	// 换行符也算进单条上限：先按 max-1 截断，否则整行会超出 1 字节。
	return truncateBytes(line, serviceErrorMaxLineBytes-len("\n")) + "\n"
}

// truncateBytes 把 s 截到不超过 max 字节，截断点回退到 UTF-8 字符边界，
// 末尾加省略号，避免导出非法 UTF-8。
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const ellipsis = "…"
	cut := max - len(ellipsis)
	if cut < 0 {
		cut = 0
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}

// appendServiceError 截断超限的旧内容后追加一行。任何一步失败都返回错误，
// 调用方不再继续写，避免文件在错误状态下继续膨胀。
func appendServiceError(f *os.File, line string) error {
	if len(line) > serviceErrorMaxBytes {
		line = truncateBytes(line, serviceErrorMaxBytes-len("\n")) + "\n"
	}
	if err := trimServiceErrorLog(f, int64(len(line))); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return fmt.Errorf("定位服务错误日志末尾: %w", err)
	}
	if _, err := f.WriteString(line); err != nil {
		return fmt.Errorf("写入服务错误日志: %w", err)
	}
	return nil
}

// trimServiceErrorLog 在追加后超过上限时清空文件，只保留接下来写入的这一条。
// 不做多文件轮转：这里的目标是"不让文件无限长"，不是完整日志归档。
func trimServiceErrorLog(f *os.File, incoming int64) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("读取服务错误日志大小: %w", err)
	}
	if info.Size()+incoming <= serviceErrorMaxBytes {
		return nil
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("截断服务错误日志: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("重置服务错误日志写位置: %w", err)
	}
	return nil
}

// lastLine 从文件末尾读取最多 serviceErrorTailBytes 字节，返回最后一条非空行。
// 只读尾部，查询成本不随文件历史长度增长。
func lastLine(f *os.File) string {
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := int64(0)
	if info.Size() > serviceErrorTailBytes {
		start = info.Size() - serviceErrorTailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// LastError returns the last breadcrumb written by writeServiceError.
func LastError(cfg config.Config) string {
	path := filepath.Join(cfg.AppDir, "data", "service-error.log")
	// 与写入用同一个打开入口：检查与打开之间不再有第二步 os.ReadFile。
	f, err := safepath.OpenFile(path, os.O_RDONLY, 0, "服务错误日志")
	if err != nil {
		return ""
	}
	defer f.Close()
	return lastLine(f)
}

// serviceWriter adapts kservice.Logger to io.Writer so slog output lands in
// the Windows Event Log or Linux syslog/journal.
type serviceWriter struct {
	l kservice.Logger
}

func (w serviceWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg == "" {
		return len(p), nil
	}
	if err := w.l.Info(msg); err != nil {
		return 0, err
	}
	return len(p), nil
}

// SystemLogger returns a slog logger backed by the platform service log and
// the same daily file used by console mode. Sharing logger.NewWithWriters keeps
// JSON/level behaviour identical and gives service mode the 180-day cleanup
// without a second logging implementation.
func SystemLogger(s kservice.Service, cfg config.Config) *slog.Logger {
	writers := make([]io.Writer, 0, 1)
	if l, err := s.Logger(nil); err == nil && l != nil {
		writers = append(writers, serviceWriter{l: l})
	}
	return logger.NewWithWriters(cfg.AppEnv, cfg.AppDir, writers...)
}

// StatusText renders a status for the CLI.
func StatusText(st kservice.Status) string {
	switch st {
	case kservice.StatusRunning:
		return "运行中"
	case kservice.StatusStopped:
		return "已停止"
	default:
		return "未知"
	}
}

// Usage describes the supported service commands.
func Usage() string {
	return UsageFor(Name)
}

// UsageFor renders the supported service commands for a custom service name.
func UsageFor(name string) string {
	if strings.TrimSpace(name) == "" {
		name = Name
	}
	return fmt.Sprintf("用法: %s service install|uninstall|start|stop|restart|status", name)
}

// InstallError explains a common failure without hiding the original error.
func InstallError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("服务操作失败（Windows 请用管理员终端，Linux 请用 sudo）：%w", err)
}
