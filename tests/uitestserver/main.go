// Command uitestserver 为 Playwright 浏览器回归测试启动一个隔离的 Base 实例。
//
// 它只用于 UI 自动化：使用临时应用目录、固定测试管理员密码，并预置若干
// 不同大小的备份文件，方便覆盖备份页、系统设置页和列表页底部留白。
package main

import (
	"context"
	"database/sql"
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
	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/backup"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/security"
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
	if err := seedUIWorkbench(db); err != nil {
		return err
	}

	handler, err := app.NewHandlerWithOptions(cfg, db, log, app.Options{})
	if err != nil {
		return fmt.Errorf("build handler: %w", err)
	}
	// 任务中心启动时会把遗留的 queued/running 任务标记为 interrupted；
	// 为了浏览器测试能看到可取消的运行中导入任务，必须在 handler 构建后写入。
	if err := seedRunningImportTasks(db); err != nil {
		return err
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

func seedUIWorkbench(db *sql.DB) error {
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	const roleName = "UI 测试角色"
	roleID, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code: "ui_operator", Name: roleName, NameKey: rbac.RoleNameKey(roleName),
		Description: "浏览器回归测试使用的只读角色",
	})
	if err != nil {
		return fmt.Errorf("seed ui role: %w", err)
	}
	for _, permission := range []string{rbac.PermUsersRead, rbac.PermAuditRead} {
		if err := q.InsertRolePermission(ctx, store.InsertRolePermissionParams{
			RoleID: roleID, Permission: permission,
		}); err != nil {
			return fmt.Errorf("seed ui role permission: %w", err)
		}
	}

	user, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "uitester", DisplayName: "UI 测试员", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
		PasswordChangedAt: now, Email: "uitester@example.com",
	})
	if err != nil {
		return fmt.Errorf("seed ui user: %w", err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: user.ID, RoleID: roleID}); err != nil {
		return fmt.Errorf("seed ui user role: %w", err)
	}

	// 只有用户管理权限、没有任务取消权限的账号，用于验证导入进度页的取消入口权限。
	const writerRoleName = "UI 用户管理员"
	writerRoleID, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code: "ui_user_writer", Name: writerRoleName, NameKey: rbac.RoleNameKey(writerRoleName),
		Description: "浏览器回归测试使用的用户管理角色（无任务取消权限）",
	})
	if err != nil {
		return fmt.Errorf("seed ui writer role: %w", err)
	}
	for _, permission := range []string{rbac.PermUsersRead, rbac.PermUsersWrite} {
		if err := q.InsertRolePermission(ctx, store.InsertRolePermissionParams{
			RoleID: writerRoleID, Permission: permission,
		}); err != nil {
			return fmt.Errorf("seed ui writer role permission: %w", err)
		}
	}
	writerHash, err := security.HashPassword("UITest-Writer-Password-123")
	if err != nil {
		return fmt.Errorf("hash ui writer password: %w", err)
	}
	writer, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "uiwriter", DisplayName: "UI 用户管理员", PasswordHash: writerHash,
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
		PasswordChangedAt: now, Email: "uiwriter@example.com",
	})
	if err != nil {
		return fmt.Errorf("seed ui writer: %w", err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: writer.ID, RoleID: writerRoleID}); err != nil {
		return fmt.Errorf("seed ui writer role: %w", err)
	}

	admin, err := q.GetUserByUsername(ctx, adminUser)
	if err != nil {
		return fmt.Errorf("lookup ui admin: %w", err)
	}
	tasks := []struct {
		id, title, status, module, taskType, message string
		total, done                                  int64
		created                                      int64
	}{
		{"ui-task-empty", "等待执行的任务", "succeeded", "users-import", "users-import", "任务已完成", 1, 1, now - 5},
		{"ui-task-long", "导入用户批次（用于验证很长任务名称在列表和详情中换行且不会撑破页面）", "failed", "users-import", "users-import",
			"第 2 行邮箱格式不正确：a_very_long_unbroken_error_token_that_should_wrap_inside_the_detail_card_without_causing_horizontal_overflow_1234567890", 10, 3, now - 10},
		{"ui-task-backup", "创建备份（UI 回归）", "succeeded", "backup", "backup", "备份完成", 2, 2, now - 20},
	}
	for _, task := range tasks {
		if _, err := db.ExecContext(ctx, `INSERT INTO task_center_tasks
			(id, module, task_type, title, owner_id, owner_name, status, total, done, message, client_ip, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '127.0.0.1', ?, ?)`,
			task.id, task.module, task.taskType, task.title, admin.ID, admin.Username, task.status,
			task.total, task.done, task.message, task.created, task.created); err != nil {
			return fmt.Errorf("seed ui task %s: %w", task.id, err)
		}
	}
	events := []struct {
		taskID, eventType, message string
		offset                     int64
	}{
		{"ui-task-backup", "created", "任务已创建", 20},
		{"ui-task-backup", "started", "任务开始执行", 19},
		{"ui-task-backup", "succeeded", "任务完成", 18},
		{"ui-task-long", "created", "任务已创建", 10},
		{"ui-task-long", "failed", "导入失败：第 2 行邮箱格式不正确", 9},
	}
	for _, event := range events {
		if _, err := db.ExecContext(ctx, `INSERT INTO task_center_events
			(task_id, event_type, stage, message, created_at) VALUES (?, ?, '', ?, ?)`,
			event.taskID, event.eventType, event.message, now-event.offset); err != nil {
			return fmt.Errorf("seed ui event %s: %w", event.taskID, err)
		}
	}
	return nil
}

func seedRunningImportTasks(db *sql.DB) error {
	ctx := context.Background()
	now := time.Now().Unix()
	adminID, err := userIDByUsername(ctx, db, adminUser)
	if err != nil {
		return err
	}
	writerID, err := userIDByUsername(ctx, db, "uiwriter")
	if err != nil {
		return err
	}
	tasks := []struct {
		id, title, ownerName, message string
		ownerID, total, done          int64
	}{
		{"ui-task-running", "导入用户（运行中）", adminUser, "正在创建账号 2 / 5", adminID, 5, 2},
		{"ui-task-writer", "导入用户（无任务写权限）", "uiwriter", "正在校验用户数据 1 / 3", writerID, 3, 1},
	}
	for _, task := range tasks {
		if _, err := db.ExecContext(ctx, `INSERT INTO task_center_tasks
			(id, module, task_type, title, owner_id, owner_name, status, total, done, message, client_ip, created_at, updated_at)
			VALUES (?, 'users-import', 'users-import', ?, ?, ?, 'running', ?, ?, ?, '127.0.0.1', ?, ?)`,
			task.id, task.title, task.ownerID, task.ownerName, task.total, task.done, task.message, now, now); err != nil {
			return fmt.Errorf("seed running import task %s: %w", task.id, err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO task_center_events
			(task_id, event_type, stage, message, created_at) VALUES (?, 'created', '', '任务已创建', ?)`,
			task.id, now); err != nil {
			return fmt.Errorf("seed running import event %s: %w", task.id, err)
		}
	}
	return nil
}

func userIDByUsername(ctx context.Context, db *sql.DB, username string) (int64, error) {
	var id int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id); err != nil {
		return 0, fmt.Errorf("lookup user %s: %w", username, err)
	}
	return id, nil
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
