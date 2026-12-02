// Command server is the intentionally thin entry point: load and validate
// configuration, initialise logging, then hand control to app.Run.
//
// It also carries the only out-of-band administrative escape hatch: -reset-admin
// puts the administrator password back to ADMIN_INIT_PASSWORD from .env, revokes
// every existing session and forces a change on next login. A base template has
// no mail or SMS channel, so self-service recovery is deliberately absent and
// offline recovery is a local operator action instead.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"goweb/internal/app"
	"goweb/internal/config"
	"goweb/internal/platform/database"
	"goweb/internal/platform/logger"
	"goweb/internal/platform/rbac"
	"goweb/internal/platform/security"
	"goweb/internal/store"
	"goweb/internal/users"
)

func main() {
	resetAdmin := flag.Bool("reset-admin", false,
		"把账号密码重置为 .env 里的 ADMIN_INIT_PASSWORD，踢掉旧会话并强制下次登录改密")
	resetUser := flag.String("reset-user", "admin", "配合 -reset-admin 指定要重置的账号名")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		pauseIfInteractive()
		os.Exit(2)
	}
	log := logger.New(cfg.AppEnv)
	if cfg.DotEnvPath != "" {
		log.Info("loaded local configuration file", "path", cfg.DotEnvPath)
	}

	if *resetAdmin {
		if err := resetAccount(cfg, log, *resetUser); err != nil {
			fmt.Fprintln(os.Stderr, "重置失败:", err)
			pauseIfInteractive()
			os.Exit(1)
		}
		pauseIfInteractive()
		return
	}

	if err := app.Run(cfg, log); err != nil {
		log.Error("server stopped with error", "error", err)
		if hint := listenHint(cfg, err); hint != "" {
			log.Error(hint)
		}
		pauseIfInteractive()
		os.Exit(1)
	}
}

// resetAccount restores an account to the bootstrap credential. The new
// password is never printed: it is exactly the value the operator already has
// in .env, so echoing it would only leak it into a terminal scrollback or a
// transcript.
func resetAccount(cfg config.Config, log *slog.Logger, username string) error {
	if err := security.ValidatePasswordForUser(cfg.AdminInitPassword, username); err != nil {
		return fmt.Errorf("ADMIN_INIT_PASSWORD 不满足强度要求（至少 12 位，且包含大小写、数字、符号中的三类）: %w", err)
	}
	db, err := database.Open(cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	q := store.New(db)

	user, err := q.GetUserByUsername(ctx, username)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("账号 %q 不存在；若库里还没有任何用户，直接启动一次服务就会自动创建 admin", username)
	}
	if err != nil {
		return fmt.Errorf("查询账号: %w", err)
	}

	// 复用业务层的重置方法，而不是在这里另写一遍 SQL：改密、踢会话、写审计
	// 三件事共用一个事务，任一步失败就整体回滚，不会出现“密码改了但会话还在”。
	// CLI 是运维逃生通道，按系统管理员身份执行（拥有全部权限点）。
	if err := users.ResetPasswordTx(ctx, db, q, log, user.ID, cfg.AdminInitPassword, true, users.Actor{
		Name: "server-cli", Permissions: rbac.Codes(), Role: rbac.SystemAdminCode,
	}); err != nil {
		return fmt.Errorf("重置密码: %w", err)
	}

	fmt.Fprintf(os.Stderr,
		"已重置账号 %q：密码恢复为 .env 里的 ADMIN_INIT_PASSWORD，旧会话已全部失效，下次登录会强制改密。\n",
		username)
	return nil
}

// listenHint turns the two startup failures a local developer actually hits
// into an actionable sentence. Go's own message is correct but says nothing
// about which port or what to do next.
func listenHint(cfg config.Config, err error) string {
	msg := err.Error()
	busy := strings.Contains(msg, "Only one usage of each socket address") || // Windows
		strings.Contains(msg, "address already in use") // unix
	if busy {
		return fmt.Sprintf("%s 已被占用：可能是本程序已在运行，或同级的另一个项目（例如 baidu-face）也用了这个端口。"+
			"先结束占用进程，或改 .env 里的 ADDR 再启动。", cfg.Addr)
	}
	if strings.Contains(msg, "Permission denied") || strings.Contains(msg, "拒绝访问") {
		return fmt.Sprintf("%s 无法监听：端口小于 1024 时需要管理员权限，或该端口被系统保留。"+
			"建议改用 8080 / 18080 这类高位端口。", cfg.Addr)
	}
	return ""
}

// pauseIfInteractive keeps the console window open when the binary was started
// by double-click and exited immediately, so the error stays readable instead
// of flashing away. It only pauses when stdin is a real terminal: a service, a
// CI run, or any redirected invocation returns immediately and never blocks.
func pauseIfInteractive() {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return
	}
	fmt.Fprint(os.Stderr, "\n按回车键退出…")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
