// Command uitestserver 为 Playwright 浏览器回归测试启动一个隔离的 Base 实例。
//
// 它只用于 UI 自动化：使用临时应用目录、固定测试管理员密码，并预置若干
// 不同大小的备份文件，方便覆盖备份页、系统设置页和列表页底部留白。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hezhengyue/go-web-base/internal/app"
	"github.com/hezhengyue/go-web-base/platform/backup"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/database"
)

const (
	defaultAddr  = "127.0.0.1:18099"
	adminUser    = "admin"
	adminPass    = "UITest-Password-123"
	backupPrefix = "backup-20261201-"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "uitestserver: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	addr := os.Getenv("GOWEB_UITEST_ADDR")
	if addr == "" {
		addr = defaultAddr
	}
	appDir, err := os.MkdirTemp("", "goweb-uitest-*")
	if err != nil {
		return fmt.Errorf("create temp app dir: %w", err)
	}
	defer os.RemoveAll(appDir)

	cfg, err := config.LoadFrom(func(key string) string {
		switch key {
		case "APP_ENV":
			return "dev"
		case "ADDR":
			return addr
		case "TLS_MODE":
			return "false"
		default:
			return ""
		}
	})
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	cfg.SetAppDir(appDir)
	cfg.RateLimitRPS = 200
	cfg.RateLimitBurst = 400
	cfg.LoginRateLimitRPS = 200
	cfg.LoginRateLimitBurst = 400
	cfg.SessionTTL = 2 * time.Hour

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := database.Open(cfg)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	if err := database.Migrate(db); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if err := database.Seed(context.Background(), db, adminPass, log); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	if _, err := db.ExecContext(context.Background(),
		`UPDATE users SET must_change_password = 0 WHERE username = ?`, adminUser); err != nil {
		return fmt.Errorf("allow test admin login: %w", err)
	}
	if err := seedBackups(cfg.DataDir); err != nil {
		return err
	}

	handler, err := app.NewHandlerWithOptions(cfg, db, log, app.Options{})
	if err != nil {
		return fmt.Errorf("build handler: %w", err)
	}

	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	fmt.Fprintf(os.Stderr, "uitestserver listening on http://%s (app dir %s)\n", addr, appDir)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func seedBackups(dataDir string) error {
	dir := filepath.Join(dataDir, backup.DirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("%s%02d0000.zip", backupPrefix, i)
		if err := os.WriteFile(filepath.Join(dir, name), append([]byte("PK\x05\x06"), make([]byte, 18)...), 0600); err != nil {
			return fmt.Errorf("write seed backup: %w", err)
		}
	}
	return nil
}
