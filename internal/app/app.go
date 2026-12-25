// Package app assembles the router and manages the HTTP server lifecycle.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/hezhengyue/go-web-base/internal/auditview"
	"github.com/hezhengyue/go-web-base/internal/auth"
	"github.com/hezhengyue/go-web-base/internal/backupview"
	"github.com/hezhengyue/go-web-base/internal/settingsview"
	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/internal/tasksview"
	"github.com/hezhengyue/go-web-base/internal/users"
	"github.com/hezhengyue/go-web-base/platform/appstate"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/backup"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/media"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/session"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/timeouts"
	"github.com/hezhengyue/go-web-base/platform/tlsutil"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
	"github.com/hezhengyue/go-web-base/platform/web/appstatic"
	"github.com/hezhengyue/go-web-base/platform/web/branding"
	"github.com/hezhengyue/go-web-base/platform/web/flash"
	"github.com/hezhengyue/go-web-base/platform/web/middleware"
	"github.com/hezhengyue/go-web-base/platform/worker"
	webuistatic "github.com/hezhengyue/go-web-base/webui/static"
)

// 连接层硬窗口。http.Server 的 ReadTimeout / WriteTimeout 是绝对值，
// 按路由延长 request context 并不能延长它们：慢速上传会先被 ReadTimeout
// 断开，handler 跑过 WriteTimeout 后连响应都写不出去。路由级预算必须落在
// 这个窗口内并留出写响应的余量，否则声明的超时只是纸面数字。
// 数值集中在 internal/platform/timeouts，避免在 app 与 settingsview 里靠
// 注释对齐。别名保留是为了让现有启动期校验继续引用同一份常量。
const (
	serverReadTimeout  = timeouts.ServerRead
	serverWriteTimeout = timeouts.ServerWrite
	maxRouteTimeout    = timeouts.MaxRoute
)

// Runtime owns the database, router and HTTP server for one process. Opening
// it performs one-time initialisation; Run only starts serving and can be
// cancelled by either a console signal or a service manager stop callback.
// Core holds shared Base services created during handler assembly.
type Core struct {
	Session  *session.Manager
	Audit    *audit.Recorder
	Settings *settings.Store
}

type Runtime struct {
	cfg          config.Config
	log          *slog.Logger
	db           *sql.DB
	handler      http.Handler
	workers      *worker.Group
	tasks        *taskcenter.Manager
	core         *Core
	bootstrapped bool
	initialPass  string
	ready        func(string)
	readyCh      chan error
	readyOnce    sync.Once
	closeOnce    sync.Once
}

// Open initialises storage and builds the router. allowBootstrap must be true
// only for an interactive first run or `service install`; a service manager
// starting an uninitialised data directory must fail instead of creating an
// administrator nobody can see.
func Open(cfg config.Config, log *slog.Logger, allowBootstrap bool) (*Runtime, error) {
	return OpenWithOptions(cfg, log, allowBootstrap, Options{})
}

// OpenWithOptions is Open with business-module migration/route/display
// settings supplied by platform/baseapp. Base standalone keeps the zero value.
func OpenWithOptions(cfg config.Config, log *slog.Logger, allowBootstrap bool, opts Options) (*Runtime, error) {
	if log == nil {
		log = slog.Default()
	}
	settings.SetSiteNameDefault(opts.DisplayName)
	db, err := database.Open(cfg)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()

	if err := database.MigrateAll(db, opts.Migrations); err != nil {
		return nil, err
	}
	q := store.New(db)
	count, err := q.CountUsers(context.Background())
	if err != nil {
		return nil, fmt.Errorf("count users: %w", err)
	}
	if count == 0 && !allowBootstrap {
		return nil, errors.New("database is not initialised: run `server service install` or start the program interactively first")
	}
	if cfg.TLSMode {
		if cfg.CertFile == "" || cfg.KeyFile == "" {
			return nil, errors.New("TLS certificate paths are not configured")
		}
		if err := tlsutil.EnsureCertificate(cfg.CertFile, cfg.KeyFile); err != nil {
			return nil, fmt.Errorf("ensure TLS certificate: %w", err)
		}
	}
	workers := worker.NewGroup()
	// 任务中心必须先于 HTTP 服务启动完成遗留任务回收：上次进程遗留的
	// queued/running/cancel_requested 只标记 interrupted，不会自动续跑。
	taskMgr, err := taskcenter.New(db, workers, taskcenter.Options{})
	if err != nil {
		return nil, fmt.Errorf("task center: %w", err)
	}
	if recovered, err := taskMgr.RecoverInterrupted(context.Background()); err != nil {
		return nil, fmt.Errorf("recover interrupted tasks: %w", err)
	} else if recovered > 0 {
		log.Warn("recovered interrupted tasks on startup", "count", recovered)
	}
	core := opts.Core
	if core == nil {
		core = &Core{}
	}
	opts.Core = core
	opts.taskManager = taskMgr
	handler, err := newHandler(cfg, db, log, workers, opts)
	if err != nil {
		return nil, err
	}
	initialPass := ""
	if count == 0 {
		initialPass, err = security.GenerateTemporaryPassword()
		if err != nil {
			return nil, fmt.Errorf("generate initial administrator password: %w", err)
		}
	}
	createdAdmin, err := database.SeedWithResult(context.Background(), db, initialPass, log)
	if err != nil {
		return nil, err
	}
	if !createdAdmin {
		initialPass = ""
	}
	ok = true
	return &Runtime{
		cfg: cfg, log: log, db: db, handler: handler, workers: workers, tasks: taskMgr, core: core,
		bootstrapped: createdAdmin,
		initialPass:  initialPass,
		readyCh:      make(chan error, 1),
	}, nil
}

// Bootstrapped reports whether Open created the first administrator.
func (r *Runtime) Bootstrapped() bool { return r.bootstrapped }

// InitialAdminPassword is the one-time random password generated when Open
// created the first administrator. It is empty for an already-initialised
// database and must be printed only once.
func (r *Runtime) InitialAdminPassword() string { return r.initialPass }

// DB exposes the database for CLI maintenance commands. HTTP code must keep
// using the queries passed into handlers instead of reaching for this.
func (r *Runtime) DB() *sql.DB { return r.db }

// Handler returns the full HTTP handler (Base pages and registered routes).
func (r *Runtime) Handler() http.Handler { return r.handler }

// Config returns the derived runtime configuration.
func (r *Runtime) Config() config.Config { return r.cfg }

// Tasks exposes the process task center for business modules.
func (r *Runtime) Tasks() *taskcenter.Manager { return r.tasks }

// Audit exposes the shared audit recorder.
func (r *Runtime) Audit() *audit.Recorder {
	if r.core != nil && r.core.Audit != nil {
		return r.core.Audit
	}
	return audit.New(r.db, r.log)
}

// Settings exposes the shared settings cache.
func (r *Runtime) Settings() *settings.Store {
	if r.core != nil {
		return r.core.Settings
	}
	return nil
}

// OnReady installs a callback invoked once the listener is bound. Console mode
// uses it to open the browser only after the port is actually serving.
func (r *Runtime) OnReady(fn func(string)) { r.ready = fn }

// WaitReady blocks until Run has bound the listener, or returns the startup
// error that prevented it from doing so. Service managers use this to avoid
// reporting a running service before the HTTP port is actually available.
func (r *Runtime) WaitReady(ctx context.Context) error {
	select {
	case err := <-r.readyCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) signalReady(err error) {
	r.readyOnce.Do(func() {
		r.readyCh <- err
	})
}

// Close stops background workers, waits for them, then releases the database.
// It is safe to call more than once. Run already performs the same sequence on
// graceful shutdown; this covers callers that open and close without serving.
func (r *Runtime) Close() error {
	var err error
	r.closeOnce.Do(func() {
		if r.workers != nil {
			r.workers.Stop()
			r.workers.Wait()
		}
		if r.db != nil {
			err = r.db.Close()
		}
	})
	return err
}

// Run serves until ctx is cancelled or the listener fails. It performs a
// graceful shutdown and waits for the session cleaner before returning.
func (r *Runtime) Run(ctx context.Context) (runErr error) {
	// Any failure before the listener is bound must be visible to WaitReady;
	// otherwise a service manager could see a healthy process with no port.
	defer func() {
		if runErr != nil {
			r.signalReady(runErr)
		}
	}()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var cleanupWG sync.WaitGroup
	cleanupWG.Add(3)
	go func() {
		defer cleanupWG.Done()
		purgeExpiredSessions(runCtx, r.db, r.log)
	}()
	go func() {
		defer cleanupWG.Done()
		purgeAuditLogs(runCtx, r.db, r.log)
	}()
	go func() {
		defer cleanupWG.Done()
		purgeExpiredTasks(runCtx, r.db, r.tasks, r.log)
	}()
	stopWorkers := func() {
		if r.workers != nil {
			r.workers.Stop()
		}
	}
	defer func() {
		cancel()
		// 关机顺序：停止接收新 worker → 取消运行中的 worker → 等它们退出，
		// 最后才让 Run 返回、调用方关闭数据库。cleanup 协程也访问数据库，
		// 同样在 Wait 之前收敛。
		stopWorkers()
		cleanupWG.Wait()
		if r.workers != nil {
			r.workers.Wait()
		}
	}()

	ln, err := net.Listen("tcp", r.cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", r.cfg.Addr, err)
	}
	defer ln.Close()

	srv := &http.Server{
		Addr:              r.cfg.Addr,
		Handler:           r.handler,
		ReadHeaderTimeout: r.cfg.ConnTimeout,
		// 普通表单由 RequestTimeout 限到 10 秒；上传 / 长任务路由最多用
		// maxRouteTimeout，连接层窗口必须能覆盖它并留出写响应时间。
		ReadTimeout:  serverReadTimeout,
		WriteTimeout: serverWriteTimeout,
		IdleTimeout:  timeouts.ServerIdle,
		// 请求上下文必须独立于 runCtx：收到停止信号时父 ctx 立刻 Done，
		// 若把它作为 BaseContext，所有在途请求（尤其是写事务）会在
		// Shutdown 之前就被取消并报 5xx。Shutdown 本身负责等待在途请求
		// 自然结束，超时再由 shutdownCtx + srv.Close 兜底。
		BaseContext: func(net.Listener) context.Context { return context.Background() },
	}

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if r.cfg.TLSMode {
			serveErr = srv.ServeTLS(ln, r.cfg.CertFile, r.cfg.KeyFile)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
	}()

	scheme := "http"
	if r.cfg.TLSMode {
		scheme = "https"
	}
	urls := tlsutil.AccessURLs(r.cfg.Addr, r.cfg.TLSMode)
	for _, u := range urls {
		r.log.Info("server listening", "url", u, "scheme", scheme)
	}
	if r.ready != nil && len(urls) > 0 {
		r.ready(urls[0])
	}
	r.signalReady(nil)

	select {
	case <-runCtx.Done():
		r.log.Info("shutting down", "reason", "context canceled")
	case err := <-errCh:
		// Serve 失败时不会走下面的 Shutdown，必须自己关掉已建立的连接，
		// 否则 Run 返回后这些请求会打到即将被关闭的数据库上。
		_ = srv.Close()
		return fmt.Errorf("listen and serve: %w", err)
	}
	// 先关闭后台任务入口，再让 HTTP 进入 Shutdown 排空在途请求：此时仍在
	// 处理中的导入/备份请求若尝试再起 worker，会明确收到 false，而不是在
	// 数据库即将关闭时又注册一个任务。
	stopWorkers()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), r.cfg.ShutdownTimeout)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// 超时说明仍有在途请求，强制断开，避免 Run 返回、数据库关闭后
		// 请求继续读写已释放的连接。
		_ = srv.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

// purgeExpiredSessions removes expired session rows until ctx is cancelled.
func purgeExpiredSessions(ctx context.Context, db *sql.DB, log *slog.Logger) {
	q := store.New(db)
	st := settings.New(db)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := st.Load(ctx); err != nil {
			if ctx.Err() == nil {
				log.Error("purge sessions: load settings", "error", err)
			}
		} else {
			nowTime := time.Now()
			now := nowTime.Unix()
			idle := time.Duration(st.SessionIdleMinutes()) * time.Minute
			// 与请求路径共用同一套误差：数据库时间最多滞后一个续期间隔，
			// 精确按 idle 清理会误删仍在活跃的会话。
			idleCutoff := session.IdleCutoff(nowTime, idle)
			// 总时限为 0 的会话也要按无操作时间回收，否则 expires_at=0 会
			// 让会话行永久留在库里（登录时虽会被判定失效，但数据一直堆积）。
			// 两个超时都关闭时还有 MaxAgeCutoff 兜底：以创建时间为准回收
			// 超过 session.MaxLifetime 的行，sessions 表不会无限增长。
			if err := q.DeleteStaleSessions(ctx, store.DeleteStaleSessionsParams{
				Now: now, IdleCutoff: idleCutoff, MaxAgeCutoff: session.MaxAgeCutoff(nowTime),
			}); err != nil && ctx.Err() == nil {
				log.Error("purge stale sessions", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// purgeExpiredTasks 按系统设置「任务历史保留天数」清理超过保留期的终态任务
// 及其事件：启动时先跑一次，之后每 24 小时一次，与审计日志清理规则一致。
// 清理不触碰业务模块自己的记录表，也不会清理运行中的任务。
func purgeExpiredTasks(ctx context.Context, db *sql.DB, tasks *taskcenter.Manager, log *slog.Logger) {
	if tasks == nil {
		return
	}
	st := settings.New(db)
	runOnce := func() {
		if err := st.Load(ctx); err != nil {
			if ctx.Err() == nil {
				log.Error("task history purge: load settings", "error", err)
			}
			return
		}
		days := st.TaskRetentionDays()
		if days <= 0 {
			return
		}
		cutoff := time.Now().AddDate(0, 0, -days)
		deleted, err := tasks.PurgeBefore(ctx, cutoff)
		if err != nil {
			if ctx.Err() == nil {
				log.Error("task history purge", "error", err)
			}
			return
		}
		if deleted > 0 {
			if err := audit.New(db, log).Record(ctx, audit.Event{
				EventType: audit.EventSystem, Module: "taskcenter", Action: "purge", Outcome: audit.OutcomeSuccess,
				ActorName:  "system",
				TargetType: "task_center_tasks",
				Detail:     map[string]any{"deleted": deleted, "retention_days": days},
			}); err != nil && ctx.Err() == nil {
				log.Error("task history purge: record audit", "error", err)
			}
			log.Info("task history purged", "deleted", deleted, "retention_days", days)
		}
	}
	runOnce()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

// purgeAuditLogs 按「审计日志保留天数」清理过期记录：启动时先跑一次，
// 之后每 24 小时一次。保留天数下限 180 天，读取时会把历史 0 值抬到 180。
// 清理动作本身写一条审计，方便回答「什么时候清过、删了多少」。
func purgeAuditLogs(ctx context.Context, db *sql.DB, log *slog.Logger) {
	st := settings.New(db)
	runOnce := func() {
		if err := st.Load(ctx); err != nil {
			if ctx.Err() == nil {
				log.Error("audit purge: load settings", "error", err)
			}
			return
		}
		days := st.AuditRetentionDays()
		if days <= 0 {
			return
		}
		cutoff := time.Now().AddDate(0, 0, -days).Unix()
		deleted, err := purgeAuditLogsOnce(ctx, db, log, days, cutoff)
		if err != nil {
			if ctx.Err() == nil {
				log.Error("audit purge: transaction", "error", err)
			}
			return
		}
		if deleted == 0 {
			return
		}
		log.Info("audit logs purged", "deleted", deleted, "retention_days", days)
	}
	runOnce()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

// purgeAuditLogsOnce 把“删除过期日志”和“写入清理审计”放在同一个事务里：
// 审计写失败或进程中途退出时，已删的批次会回滚，不会留下删除无记录的缺口。
func purgeAuditLogsOnce(ctx context.Context, db *sql.DB, log *slog.Logger, days int, cutoff int64) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	qtx := store.New(tx)
	deleted, err := qtx.DeleteAuditLogsBefore(ctx, cutoff)
	if err != nil {
		return 0, fmt.Errorf("delete: %w", err)
	}
	if deleted == 0 {
		return 0, nil
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventSystem, Module: "audit", Action: "purge", Outcome: audit.OutcomeSuccess,
		ActorName:  "system",
		TargetType: "audit_log",
		Detail:     map[string]any{"deleted": deleted, "retention_days": days},
	}); err != nil {
		return 0, fmt.Errorf("record purge event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return deleted, nil
}

// buildUploadPolicy 是体积 / 执行预算的唯一登记表。新增导入或图片路由时
// 加一条 UploadRoute，体积用 middleware.MultipartBodyLimit(单文件上限)
// 换算，不要扩大全局默认上限。详见 docs/import-export.md。
func buildUploadPolicy(cfg config.Config) (*middleware.UploadPolicy, error) {
	p, err := middleware.NewUploadPolicy(
		middleware.UploadRoute{
			Pattern:  "POST /admin/settings",
			MaxBytes: cfg.UploadBodyBytes,
			Timeout:  maxRouteTimeout,
		},
		// 用户批量导入：CSV 通常几十 KB，请求体沿用 cfg.ImportBodyBytes
		// （默认 32 MiB，multipart 额外预留 1 MiB），handler 再按单个文件
		// 16 MiB 校验。30 秒覆盖"上传 + 解析 + 登记任务"这一次 HTTP 请求；
		// 建号和发信在后台 worker 里跑，不受它约束。这里曾写 10 分钟，
		// 但连接层 ReadTimeout/WriteTimeout 是绝对硬限，那个数字永远到不了，
		// 只会让人误以为慢速上传有很长的窗口。
		middleware.UploadRoute{
			Pattern:  "POST /admin/users/import",
			MaxBytes: middleware.MultipartBodyLimit(cfg.ImportBodyBytes),
			Timeout:  maxRouteTimeout,
		},
		// 「测试发信」是 urlencoded 表单、同步等 SMTP 往返，普通表单的
		// 10 秒预算会在慢服务器返回前把 ctx 取消（mail.SMTP.Send 用
		// ctx.Deadline 设连接时限、取消时主动关连接）。AnyBody 让它在非
		// multipart 下也拿到 30 秒预算，但不放宽请求体上限。
		middleware.UploadRoute{
			Pattern: "POST /admin/settings/mail/test",
			Timeout: maxRouteTimeout,
			AnyBody: true,
		},
	)
	if err != nil {
		return nil, err
	}
	// 防止再出现"登记的超时比连接层窗口还长"的纸面预算：那种配置在
	// 启动期看不出问题，运行时却一定被 ReadTimeout/WriteTimeout 截断。
	for _, route := range p.Routes() {
		if route.Timeout > maxRouteTimeout {
			return nil, fmt.Errorf("路由 %q 的执行预算 %s 超过连接层窗口 %s",
				route.Pattern, route.Timeout, maxRouteTimeout)
		}
	}
	return p, nil
}

// Options lets tests replace the filesystem boundary of backup downloads.
// Production always uses the zero value, which keeps safepath.OpenFile as the
// only opener for archives.
type Options struct {
	BackupOpener backupview.Opener
	// DisplayName is used as the initial site_name default on first bootstrap.
	// Empty keeps Base's "GoWeb".
	DisplayName string
	// Migrations are business module migrations applied after Base core
	// migrations using independent goose version tables.
	Migrations []database.Migration
	// Routes are business module routes mounted through the unified security
	// chain and route/permission validation.
	Routes []RouteSpec
	// Core receives the shared session/audit/settings instances created while
	// assembling the handler, so baseapp can expose them to business modules.
	Core *Core
	// WrapHandler lets baseapp wrap the final handler (for example to inject
	// the Runtime into request context) without changing the middleware chain.
	WrapHandler func(http.Handler) http.Handler
	// taskManager 只供 Open 注入已创建并在 HTTP 启动前完成恢复的任务中心；
	// 其余调用方留空，newHandler 会自行创建并回收遗留任务。
	taskManager *taskcenter.Manager
}

// NewHandler builds the full HTTP handler tree. It is exported so tests can
// exercise the exact production routing and middleware chain with httptest.
// 测试路径不绑定进程级 worker 生命周期：这里建一个独立的 worker.Group 即可。
func NewHandler(cfg config.Config, db *sql.DB, log *slog.Logger) (http.Handler, error) {
	return NewHandlerWithOptions(cfg, db, log, Options{})
}

// NewHandlerWithOptions is NewHandler with explicit injection points; only the
// test suite and special deployments should pass non-zero options.
func NewHandlerWithOptions(cfg config.Config, db *sql.DB, log *slog.Logger, opts Options) (http.Handler, error) {
	return newHandler(cfg, db, log, worker.NewGroup(), opts)
}

// assemblyMu serializes handler assembly: the process-wide appstate snapshot
// is shared, so two concurrent assemblies must not interleave their publishes.
var assemblyMu sync.Mutex

func newHandler(cfg config.Config, db *sql.DB, log *slog.Logger, workers *worker.Group, opts Options) (http.Handler, error) {
	assemblyMu.Lock()
	defer assemblyMu.Unlock()
	q := store.New(db)
	// Cookie 名带端口是为了同机多「进程」隔离；同一进程内的运行时状态是
	// 单例。发现另一个地址时明确告警，避免误以为进程内可以多实例。
	if previous := appstate.Current().BoundAddr; previous != "" && previous != cfg.Addr {
		log.Warn("同一进程装配了不同监听地址的 handler；进程级运行时状态为单例，同机多实例请分别启动进程",
			"previous", previous, "current", cfg.Addr)
	}
	// Flash 提示 Cookie 也要按端口区分，否则同机多实例会互相读到并清掉提示。
	flash.UseAddr(cfg.Addr)
	appstate.Update(func(s *appstate.Snapshot) { s.BoundAddr = cfg.Addr })
	sm := session.New(db, cfg.SessionTTL, cfg.CookieSecure, cfg.Addr)
	rec := audit.New(db, log)
	limiter := middleware.NewBoundedLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst, 4096)
	loginLimiter := middleware.NewBoundedLimiter(cfg.LoginRateLimitRPS, cfg.LoginRateLimitBurst, 4096)

	cop := http.NewCrossOriginProtection()
	for _, origin := range cfg.TrustedOrigins {
		// Config already validated these; a second failure is a programming
		// error and must abort startup.
		if err := cop.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("trusted origin %q: %w", origin, err)
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "拒绝访问：跨站请求", http.StatusForbidden)
	}))

	settingsStore := settings.New(db)
	if opts.Core != nil {
		opts.Core.Session = sm
		opts.Core.Audit = rec
		opts.Core.Settings = settingsStore
	}
	// 配置刷新时把新值推给其他组件：口令复杂度、无操作自动退出。设置页保存
	// 或恢复默认后都会重新 Load，所以改完立即生效，不需要重启进程。
	settingsStore.Subscribe(func(st *settings.Store) {
		// 一次发布整份快照：站点名、品牌、口令策略不会出现半更新组合。
		policy := security.NormalizePasswordPolicy(security.PasswordPolicy{
			MinLength: st.PasswordMinLength(),
			Classes:   st.PasswordClasses(),
		})
		appstate.Update(func(s *appstate.Snapshot) {
			s.SiteName = st.Get("site_name")
			s.Logo = appstate.SafeBrandName(st.Get("site_logo"))
			s.Favicon = appstate.SafeBrandName(st.Get("site_favicon"))
			s.PasswordMinLength = policy.MinLength
			s.PasswordClasses = policy.Classes
		})
		var idle time.Duration
		if minutes := st.SessionIdleMinutes(); minutes > 0 {
			idle = time.Duration(minutes) * time.Minute
		}
		var ttl time.Duration
		if hours := st.SessionTotalHours(); hours > 0 {
			ttl = time.Duration(hours) * time.Hour
		}
		// 一次发布整份快照；登录请求不会读到三个字段的中间状态。
		sm.SetLimits(session.Limits{
			IdleTimeout: idle,
			TotalTTL:    ttl,
			MaxSessions: st.MaxSessionsPerUser(),
		})
		// 站点名称与品牌图片已在上面的 appstate.Update 中同步：设置页保存、
		// 恢复默认或 API 更新都会走 Load → notify，不需要各 handler 再抄一遍。
	})
	// 先把登记表里缺失的键写进库（只补缺、不覆盖），再读缓存：这样首次启动
	// 就有完整的一行一配置，备份数据库时设置跟着走。
	if _, err := settings.EnsureDefaults(context.Background(), db, log); err != nil {
		return nil, fmt.Errorf("seed settings defaults: %w", err)
	}
	if err := settingsStore.Load(context.Background()); err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}

	authH := auth.New(db, q, sm, rec, settingsStore, loginLimiter, cfg, log)
	taskMgr := opts.taskManager
	if taskMgr == nil {
		var err error
		taskMgr, err = taskcenter.New(db, workers, taskcenter.Options{})
		if err != nil {
			return nil, fmt.Errorf("task center: %w", err)
		}
		if recovered, err := taskMgr.RecoverInterrupted(context.Background()); err != nil {
			return nil, fmt.Errorf("recover interrupted tasks: %w", err)
		} else if recovered > 0 {
			log.Warn("recovered interrupted tasks on startup", "count", recovered)
		}
	}
	// 批量导入依赖任务中心与设置缓存：两者都显式注入，缺任意一个时
	// 导入入口会明确报错。任务主记录与事件持久化在数据库中，进程重启后
	// 遗留任务由任务中心标记为 interrupted，不会自动续跑。
	usersH := users.New(db, q, sm, rec, cfg, log, taskMgr, workers, settingsStore)
	auditH := auditview.New(q, rec, log)
	tasksH := tasksview.New(taskMgr, log)
	// 媒体变更（Logo/favicon 及业务上传的图片）和备份快照共用一把协调锁：
	// 上传先落新文件、再改库、最后删旧文件；备份在同一把共享锁内拍数据库
	// 快照并暂存媒体集合，避免归档里出现“库指向旧图、媒体只有新图”。
	mediaCoord := media.NewCoordinator()
	settingsH, err := settingsview.New(db, q, settingsStore, log, branding.Dir(cfg.AppDir), mediaCoord)
	if err != nil {
		return nil, err
	}
	// 备份是系统级数据导出：只允许超级管理员（路由 guardAdmin），不进入
	// 可分配权限目录。数据库快照用 VACUUM INTO，媒体与证书从 data/ 暂存，
	// 备份目录本身不递归打包。
	backupH := backupview.New(backup.NewStore(cfg.DataDir, mediaCoord), db, rec, taskMgr, workers, log)
	if opts.BackupOpener != nil {
		backupH = backupH.WithOpener(opts.BackupOpener)
	}
	backupRoutes := backupH.Routes()
	// ServeMux instances are immutable once built; reuse them instead of
	// constructing a fresh one for every route prefix.
	authRoutes := authH.Routes()
	usersRoutes := usersH.Routes()
	settingsRoutes := settingsH.Routes()
	auditRoutes := auditH.Routes()
	tasksRoutes := tasksH.Routes()

	authOnly := func(h http.Handler) http.Handler { return middleware.Require(sm, rec, "")(h) }
	need := func(p string, h http.Handler) http.Handler { return middleware.Require(sm, rec, p)(h) }
	adminOnly := func(h http.Handler) http.Handler { return middleware.RequireAdmin(sm, rec)(h) }
	// 权限声明与路由注册合并为一张表：漏写权限包装会在装配时直接报错，
	// 而不是留下一条只登录即可访问的管理路由。
	business, err := registerBusiness(
		businessRouteTable(authRoutes, usersRoutes, settingsRoutes, auditRoutes, backupRoutes, tasksRoutes, opts.Routes),
		guards{authOnly: authOnly, need: need, adminOnly: adminOnly},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target := "/account"
			if !ctxutil.Session(r.Context()).Authenticated() {
				target = "/login"
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
		}),
	)
	if err != nil {
		return nil, err
	}

	isTrusted := cfg.IsTrustedProxy
	// Order matters: resolve the client IP, then derive/validate the request
	// ID, and only THEN install the access logger so it can read both values
	// from the context. RequestLogger stays outside Recover so the recovery
	// middleware still sees the shared statusRecorder.
	// MaxBody 与 RequestTimeoutWithUpload 共用同一个 policy，避免两个
	// 中间件的路径集合漂移。登记表与校验见 buildUploadPolicy。
	uploadPolicy, err := buildUploadPolicy(cfg)
	if err != nil {
		return nil, err
	}
	chain := middleware.Chain(business,
		middleware.ClientIP(isTrusted),
		middleware.RequestID(log, isTrusted),
		middleware.RequestLogger(log),
		middleware.Recover(log),
		middleware.SecurityHeaders(cfg.CookieSecure),
		middleware.MaxBody(cfg.MaxBodyBytes, uploadPolicy),
		middleware.RequestTimeoutWithUpload(cfg.RequestTimeout, maxRouteTimeout, uploadPolicy),
		middleware.CrossOrigin(cop),
		middleware.RateLimit(limiter),
		middleware.SessionLoad(sm, log),
		middleware.CSRF(sm),
	)

	// 公共链只覆盖"可观测性与 panic 兜底"：健康检查、静态资源和品牌文件
	// 依然不进业务限流、会话与 CSRF，但同样有请求 ID、访问日志、Recover
	// 与安全响应头。以前这些路径只有 SecurityHeaders，品牌文件读取既没有
	// 访问日志也没有统一 panic 兜底。
	publicChain := func(h http.Handler) http.Handler {
		return middleware.Chain(h,
			middleware.ClientIP(isTrusted),
			middleware.RequestID(log, isTrusted),
			middleware.RequestLogger(log),
			middleware.Recover(log),
			middleware.SecurityHeaders(cfg.CookieSecure),
		)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", publicChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})))
	mux.Handle("GET /readyz", publicChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), cfg.ConnTimeout)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ready\n"))
	})))
	// Public webui assets and project-owned assets use separate, unambiguous
	// path spaces; neither is subject to the business rate limiter.
	mux.Handle("GET /webui/static/", publicChain(webuistatic.Handler()))
	mux.Handle("GET /app-static/", publicChain(appstatic.Handler()))
	// 品牌图片是公开资源（登录页也要显示 Logo），和静态资源一样挂在业务链
	// 之外；文件名由程序生成且服务端只认平铺文件名，不暴露目录结构。
	mux.Handle("/branding/", publicChain(branding.Handler(branding.Dir(cfg.AppDir))))
	// 浏览器在没看到 <link rel="icon"> 时会自动请求 /favicon.ico：配置了图标
	// 就跳过去，没配置保持 404，由浏览器显示默认图标。
	mux.Handle("GET /favicon.ico", publicChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := applayout.FaviconName(); name != "" {
			http.Redirect(w, r, "/branding/"+name, http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})))
	mux.Handle("/", chain)
	var root http.Handler = mux
	if opts.WrapHandler != nil {
		root = opts.WrapHandler(root)
	}
	return root, nil
}
