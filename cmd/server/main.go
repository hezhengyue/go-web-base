// Command server is the single entry point for the console application, the
// operating-system service, and the offline administrative commands.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	kservice "github.com/kardianos/service"

	"github.com/your-org/go-web-base/internal/app"
	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/logger"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/service"
	"github.com/your-org/go-web-base/internal/platform/tlsutil"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "service":
			if err := runServiceCommand(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				pauseIfInteractive()
				os.Exit(1)
			}
			return
		case "reset-admin":
			if err := runResetAdmin(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				pauseIfInteractive()
				os.Exit(1)
			}
			return
		case "help", "-h", "--help":
			printUsage()
			return
		default:
			printUsage()
			os.Exit(2)
		}
	}

	// The service manager starts the executable with no arguments. In that
	// mode kardianos owns the process lifecycle. A double-click or terminal
	// invocation takes the console path and handles Ctrl+C itself.
	if kservice.Interactive() {
		runConsole()
		return
	}
	runServiceLoop()
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `用法:
  server                         前台运行（自动初始化、HTTPS、打开浏览器地址）
  server service install         安装并启动系统服务
  server service uninstall       停止并卸载系统服务（保留数据）
  server service start|stop|restart|status
  server reset-admin [用户名]
                                 为超级管理员重置密码；只生成随机临时密码并强制改密`)
}

func runConsole() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		pauseIfInteractive()
		os.Exit(2)
	}
	// 数据目录的挂载点与文件系统检查必须早于日志初始化：日志文件是启动
	// 过程中第一个落盘的东西，先建日志再检查 data/ 会留下痕迹。
	if _, err := database.CheckDataRoot(cfg.DataDir); err != nil {
		fmt.Fprintln(os.Stderr, "数据目录不可用:", err)
		pauseIfInteractive()
		os.Exit(1)
	}
	log := logger.NewWithDir(cfg.AppEnv, cfg.AppDir)
	log.Info("application directory", "path", cfg.AppDir, "addr", cfg.Addr, "tls", cfg.TLSMode)
	if cfg.DotEnvPath != "" {
		log.Info("configuration file", "path", cfg.DotEnvPath)
	}
	if cfg.IsProduction() && !cfg.TLSMode {
		log.Warn("production TLS_MODE=false: login cookies require an HTTPS reverse proxy")
	}

	rt, err := app.Open(cfg, log, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		pauseIfInteractive()
		os.Exit(1)
	}
	defer rt.Close()
	if rt.Bootstrapped() {
		writeInitialCredentials(rt.InitialAdminPassword())
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	rt.OnReady(func(url string) {
		if err := openBrowser(url); err != nil {
			log.Warn("open browser", "url", url, "error", err)
		}
	})
	if err := rt.Run(ctx); err != nil {
		log.Error("server stopped with error", "error", err)
		if hint := listenHint(cfg, err); hint != "" {
			log.Error(hint)
		}
		pauseIfInteractive()
		os.Exit(1)
	}
}

func runServiceLoop() {
	// 服务已经安装过，.env 必须存在。不要用 config.Load 在这里补建文件：
	// 服务账号只需要读配置。
	cfg, err := config.LoadExisting()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		os.Exit(2)
	}
	// 与前台启动同一个顺序：先确认 data/ 可用，再让 SystemLogger 创建日志
	// 目录和文件。服务账号跑在 NFS/SMB 或挂载目录上时必须立刻失败。
	if _, err := database.CheckDataRoot(cfg.DataDir); err != nil {
		fmt.Fprintln(os.Stderr, "数据目录不可用:", err)
		os.Exit(1)
	}
	prg := service.NewProgram(cfg, nil)
	s, err := kservice.New(prg, service.OSConfig(cfg))
	if err != nil {
		fmt.Fprintln(os.Stderr, "创建服务对象失败:", err)
		os.Exit(1)
	}
	prg.SetLogger(service.SystemLogger(s, cfg))
	prg.SetExitOnError(true)
	if err := s.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "服务运行失败:", err)
		os.Exit(1)
	}
}

func runServiceCommand(args []string) error {
	if len(args) != 1 {
		return errors.New(service.Usage())
	}
	action := args[0]
	switch action {
	case "install", "uninstall", "start", "stop", "restart", "status":
	default:
		return errors.New(service.Usage())
	}

	if action == "install" {
		// Resolve and protect the install directory before config.Load creates
		// .env and before app.Open creates the database or certificate.
		appDir, _, err := config.ResolveAppDir()
		if err != nil {
			return fmt.Errorf("解析应用目录失败: %w", err)
		}
		if err := service.ValidateInstallPath(appDir); err != nil {
			return err
		}
		if err := service.PreflightInstallPath(appDir); err != nil {
			return err
		}
	}

	var cfg config.Config
	var err error
	switch action {
	case "install":
		// 只有安装需要创建 .env 和初始化数据库。
		cfg, err = config.Load()
	case "start", "restart":
		// 启动/重启要用真实 ADDR/TLS_MODE 等待服务就绪，必须读到 .env。
		cfg, err = config.LoadExisting()
	default:
		// status/stop/uninstall 只依赖服务名和可执行文件路径。.env 缺失或
		// 损坏时也必须能查询或卸载旧服务，因此使用纯默认配置，不创建文件。
		cfg, err = config.LoadDefaults()
	}
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	// 控制命令只写终端/平台日志；真正运行服务时由 SystemLogger 打开
	// app-YYYYMMDD.log，确保文件属于服务账号。
	log := logger.New(cfg.AppEnv)
	prg := service.NewProgram(cfg, log)
	s, err := kservice.New(prg, service.OSConfig(cfg))
	if err != nil {
		return fmt.Errorf("创建服务对象失败: %w", err)
	}

	switch action {
	case "install":
		if _, err := s.Status(); err == nil {
			return errors.New("服务已经安装；如需重新安装，请先执行 service uninstall")
		}
		log.Info("initialising application before service install", "path", cfg.AppDir)
		rt, err := app.Open(cfg, log, true)
		if err != nil {
			return fmt.Errorf("初始化失败: %w", err)
		}
		if rt.Bootstrapped() {
			writeInitialCredentials(rt.InitialAdminPassword())
		}
		_ = rt.Close()
		if cfg.IsProduction() && !cfg.TLSMode {
			log.Warn("production TLS_MODE=false: login cookies require an HTTPS reverse proxy")
		}
		if err := service.Prepare(cfg); err != nil {
			return err
		}
		if err := s.Install(); err != nil {
			return service.InstallError(err)
		}
		if err := service.AfterInstall(); err != nil {
			return rollbackInstalledService(s, fmt.Errorf("服务已安装，但配置运行账号失败: %w", err))
		}
		if err := s.Start(); err != nil {
			return rollbackInstalledService(s, fmt.Errorf("服务已安装，但启动失败: %w", err))
		}
		if err := waitServiceRunning(s, cfg); err != nil {
			return rollbackInstalledService(s, fmt.Errorf("服务已安装，但没有保持运行: %w", err))
		}
		fmt.Println("服务已安装并运行。")
		return nil
	case "uninstall":
		if err := s.Stop(); err != nil && !errors.Is(err, kservice.ErrNotInstalled) {
			fmt.Fprintln(os.Stderr, "停止服务:", err)
		}
		if err := s.Uninstall(); err != nil {
			return service.InstallError(err)
		}
		fmt.Println("服务已卸载；.env、data 和证书均已保留。")
		return nil
	case "status":
		st, err := s.Status()
		if errors.Is(err, kservice.ErrNotInstalled) {
			fmt.Println("服务未安装")
			return nil
		}
		if err != nil {
			return fmt.Errorf("查询服务状态失败: %w", err)
		}
		fmt.Println("服务状态:", service.StatusText(st))
		return nil
	case "start":
		if err := service.InstallError(s.Start()); err != nil {
			return err
		}
		if err := waitServiceRunning(s, cfg); err != nil {
			return fmt.Errorf("服务没有保持运行: %w", err)
		}
		fmt.Println("服务已启动。")
		return nil
	case "stop":
		return service.InstallError(s.Stop())
	case "restart":
		if err := service.InstallError(s.Restart()); err != nil {
			return err
		}
		if err := waitServiceRunning(s, cfg); err != nil {
			return fmt.Errorf("服务重启后未就绪: %w", err)
		}
		fmt.Println("服务已重启。")
		return nil
	}
	return nil
}

// rollbackInstalledService disables and removes a service that was created but
// could not be configured or started, so a LocalSystem auto-start service is
// not left behind after a failed install.
func rollbackInstalledService(s kservice.Service, cause error) error {
	if err := service.RollbackInstall(s); err != nil {
		return fmt.Errorf("%w；回滚失败: %v", cause, err)
	}
	return fmt.Errorf("%w；已回滚已创建的服务", cause)
}

// waitServiceRunning catches the Windows case where Start returns before the
// service process exits a moment later; without it install prints success for
// a service that is already stopped. It also probes /readyz, because a
// service manager can report Running while the HTTP listener or database
// readiness check failed.
func waitServiceRunning(s kservice.Service, cfg config.Config) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := s.Status()
		if err == nil && st == kservice.StatusRunning {
			time.Sleep(300 * time.Millisecond)
			if st2, err2 := s.Status(); err2 == nil && st2 == kservice.StatusRunning {
				if err := waitWebReady(cfg); err != nil {
					return fmt.Errorf("服务状态为运行中，但 HTTP 未就绪: %w", err)
				}
				return nil
			}
		}
		if time.Now().After(deadline) {
			st, _ := s.Status()
			msg := "服务状态: " + service.StatusText(st)
			if detail := service.LastError(cfg); detail != "" {
				msg += "；最近错误: " + detail
			}
			return errors.New(msg)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// waitWebReady verifies the actual HTTP endpoint instead of trusting only the
// service manager. The certificate is local and self-signed, so verification
// is intentionally skipped for this loopback health check.
func waitWebReady(cfg config.Config) error {
	urls := tlsutil.AccessURLs(cfg.Addr, cfg.TLSMode)
	if len(urls) == 0 {
		return errors.New("无法推导本机访问地址")
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- loopback self-signed cert
		},
	}
	defer client.CloseIdleConnections()
	endpoint := strings.TrimRight(urls[0], "/") + "/readyz"
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for {
		resp, err := client.Get(endpoint)
		if err == nil {
			code := resp.StatusCode
			_ = resp.Body.Close()
			if code == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("GET %s 返回 HTTP %d", endpoint, code)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if detail := service.LastError(cfg); detail != "" {
				return fmt.Errorf("%v；最近错误: %s", lastErr, detail)
			}
			return lastErr
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func runResetAdmin(args []string) error {
	username, err := parseResetAdminArgs(args)
	if err != nil {
		return err
	}
	cfg, err := config.LoadExisting()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	// reset-admin 只碰数据库：不要调用 app.Open，否则会顺带执行 TLS 证书
	// 检查和 HTTP Handler 构建。运维用 sudo 跑一次重置，不应该以 root 身份
	// 重签 server.key，也不应该在 data/logs 下留下 root 所有的日志文件。
	if _, err := os.Stat(cfg.DBPath); err != nil {
		// 旧布局的库不会被自动搬迁，这里单独说明；否则"请先运行一次 server"
		// 会把人引到一个同样会拒绝启动的路径上。用 Lstat 并覆盖全部伴生
		// 文件：失效的符号链接、只剩 -wal 的残留也要能命中。
		if legacy, legacyErr := database.LegacyDatabaseFiles(cfg.DataDir); legacyErr != nil {
			return fmt.Errorf("检查旧版数据库失败: %w", legacyErr)
		} else if len(legacy) > 0 {
			return fmt.Errorf("检测到旧版数据库 %s；本版本使用 %s，请先删除旧文件（测试数据可直接删除）或按 README 手工整体迁移后重试",
				strings.Join(legacy, "、"), cfg.DBPath)
		}
		return fmt.Errorf("数据库不存在，请先运行一次 server 完成初始化: %w", err)
	}
	db, err := database.Open(cfg)
	if err != nil {
		return fmt.Errorf("打开数据库失败（服务尚未初始化时请先运行一次 server）: %w", err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		return fmt.Errorf("升级数据库结构失败: %w", err)
	}
	// CLI 的日志只打 stderr，不落 data/logs。
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	q := store.New(db)
	user, err := q.GetUserByUsername(ctx, username)
	if err != nil {
		return fmt.Errorf("账号 %q 不存在: %w", username, err)
	}
	codes, err := q.ListRoleCodesForUser(ctx, user.ID)
	if err != nil {
		return fmt.Errorf("查询账号 %q 的角色: %w", username, err)
	}
	isAdmin := false
	for _, code := range codes {
		if code == rbac.SystemAdminCode {
			isAdmin = true
			break
		}
	}
	if !isAdmin {
		return fmt.Errorf("账号 %q 不是超级管理员；reset-admin 只允许重置超级管理员账号", username)
	}
	password, err := security.GenerateTemporaryPassword()
	if err != nil {
		return fmt.Errorf("生成临时密码: %w", err)
	}
	if err := users.ResetPasswordUncheckedTx(ctx, db, q, log, user.ID,
		password, true, users.Actor{
			ID: user.ID, Name: "server-cli", Role: rbac.SystemAdminCode, Permissions: rbac.Codes(),
		}); err != nil {
		return fmt.Errorf("重置管理员密码: %w", err)
	}
	fmt.Fprintf(os.Stderr, "已重置账号 %q：临时密码为 %s，旧会话已全部失效，下次登录必须修改密码。\n",
		username, password)
	return nil
}

// parseResetAdminArgs 解析 reset-admin 参数：只接受一个可选用户名，不接受
// 任何密码参数。密码统一由程序生成随机临时值，避免 shell history 或进程
// 列表泄露固定密码。
func parseResetAdminArgs(args []string) (username string, err error) {
	username = security.DefaultAdminUsername
	usernameSet := false
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			return "", errors.New("用法：server reset-admin [用户名]")
		default:
			if strings.HasPrefix(arg, "-") {
				return "", fmt.Errorf("未知参数 %q；用法：server reset-admin [用户名]", arg)
			}
			if usernameSet {
				return "", errors.New("reset-admin 只接受一个用户名")
			}
			username = strings.TrimSpace(arg)
			usernameSet = true
		}
	}
	if username == "" {
		username = security.DefaultAdminUsername
	}
	return username, nil
}

func printInitialCredentials(password string) {
	fmt.Fprintf(os.Stderr, "\n首次初始化完成。\n  管理员账号：%s\n  临时密码：%s\n  临时密码只显示这一次；首次登录必须修改密码。\n\n",
		security.DefaultAdminUsername, password)
}

// writeInitialCredentials 把初始账号打印到 stderr。服务模式下 stderr 进不了
// 任何窗口，但临时密码绝不落盘：管理员错过输出时用 reset-admin 重新生成。
func writeInitialCredentials(password string) {
	printInitialCredentials(password)
}

// listenHint turns common listener failures into actionable text.
func listenHint(cfg config.Config, err error) string {
	msg := err.Error()
	busy := strings.Contains(msg, "Only one usage of each socket address") || // Windows
		strings.Contains(msg, "address already in use") // unix
	if busy {
		return fmt.Sprintf("%s 已被占用：可能程序已在运行，或同机的其他程序占用了该端口。先结束占用进程，或改 .env 里的 ADDR。", cfg.Addr)
	}
	if strings.Contains(msg, "Permission denied") || strings.Contains(msg, "拒绝访问") {
		return fmt.Sprintf("%s 无法监听：端口小于 1024 时需要管理员权限，或该端口被系统保留。建议使用 24443。", cfg.Addr)
	}
	return ""
}

// pauseIfInteractive keeps a double-clicked window open after an error. A
// service, CI run, or redirected invocation returns immediately.
func pauseIfInteractive() {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return
	}
	fmt.Fprint(os.Stderr, "\n按回车键退出…")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
