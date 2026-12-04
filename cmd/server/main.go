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

	"goweb/internal/app"
	"goweb/internal/config"
	"goweb/internal/platform/database"
	"goweb/internal/platform/logger"
	"goweb/internal/platform/rbac"
	"goweb/internal/platform/security"
	"goweb/internal/platform/service"
	"goweb/internal/platform/settings"
	"goweb/internal/platform/tlsutil"
	"goweb/internal/store"
	"goweb/internal/users"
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
  server reset-admin [用户名] [--password-stdin]
                                 为超级管理员重置密码；默认生成随机临时密码并强制改密，
                                 加 --password-stdin 可设置自定义密码（从标准输入读，不进命令行）`)
}

func runConsole() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		pauseIfInteractive()
		os.Exit(2)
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
	if action == "install" {
		// 只有安装需要创建 .env 和初始化数据库；status/stop/restart 等
		// 控制命令只读取已有配置，不能以 root 在 data/logs 下留文件。
		cfg, err = config.Load()
	} else {
		cfg, err = config.LoadExisting()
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
	username, passwordFromStdin, err := parseResetAdminArgs(args)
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
	password := ""
	mustChange := true
	if passwordFromStdin {
		password, err = readPasswordFromStdin()
		if err != nil {
			return err
		}
		st := settings.New(q)
		if err := st.Load(ctx); err != nil {
			return fmt.Errorf("读取口令策略失败: %w", err)
		}
		policy := security.PasswordPolicy{MinLength: st.PasswordMinLength(), Classes: st.PasswordClasses()}
		if err := security.ValidatePassword(password, policy); err != nil {
			return fmt.Errorf("自定义密码不符合当前口令策略: %w", err)
		}
		if strings.EqualFold(strings.TrimSpace(password), security.NormaliseUsername(username)) {
			return errors.New("自定义密码不能与用户名相同")
		}
		// 自定义密码已由操作者按当前策略校验，不再强制下次登录改密。
		mustChange = false
	} else {
		password, err = security.GenerateTemporaryPassword()
		if err != nil {
			return fmt.Errorf("生成临时密码: %w", err)
		}
	}
	if err := users.ResetPasswordUncheckedTx(ctx, db, q, log, user.ID,
		password, mustChange, users.Actor{
			ID: user.ID, Name: "server-cli", Role: rbac.SystemAdminCode, Permissions: rbac.Codes(),
		}); err != nil {
		return fmt.Errorf("重置管理员密码: %w", err)
	}
	if passwordFromStdin {
		fmt.Fprintf(os.Stderr, "已重置账号 %q：自定义密码已从标准输入读取并生效，旧会话已全部失效。\n", username)
	} else {
		fmt.Fprintf(os.Stderr, "已重置账号 %q：临时密码为 %s，旧会话已全部失效，下次登录必须修改密码。\n",
			username, password)
	}
	return nil
}

// parseResetAdminArgs 解析 reset-admin 参数：位置参数只有用户名，密码永远
// 不从命令行读，避免进 shell history / 进程列表；需要固定密码时用
// --password-stdin 从标准输入读一行。
func parseResetAdminArgs(args []string) (username string, passwordFromStdin bool, err error) {
	username = security.DefaultAdminUsername
	usernameSet := false
	for _, arg := range args {
		switch arg {
		case "--password-stdin":
			passwordFromStdin = true
		case "-h", "--help":
			return "", false, errors.New("用法：server reset-admin [用户名] [--password-stdin]")
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, fmt.Errorf("未知参数 %q；用法：server reset-admin [用户名] [--password-stdin]", arg)
			}
			if usernameSet {
				return "", false, errors.New("reset-admin 只接受一个用户名")
			}
			username = strings.TrimSpace(arg)
			usernameSet = true
		}
	}
	if username == "" {
		username = security.DefaultAdminUsername
	}
	return username, passwordFromStdin, nil
}

// readPasswordFromStdin 只读取第一行；空行、含空格或超长密码交给
// ValidatePassword 给出具体错误。
func readPasswordFromStdin() (string, error) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 256), 4096)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("读取标准输入失败: %w", err)
		}
		return "", errors.New("标准输入没有提供密码；示例：echo '新密码' | server reset-admin admin --password-stdin")
	}
	password := strings.TrimRight(scanner.Text(), "\r\n")
	if password == "" {
		return "", errors.New("从标准输入读到的密码为空")
	}
	return password, nil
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
