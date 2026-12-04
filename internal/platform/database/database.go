// Package database opens the SQLite database, runs embedded migrations and
// performs idempotent seed initialisation.
package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pressly/goose/v3"
	"modernc.org/sqlite"

	dbfiles "goweb/db"
	"goweb/internal/config"
	"goweb/internal/platform/audit"
	"goweb/internal/platform/rbac"
	"goweb/internal/platform/security"
	"goweb/internal/store"
)

var strictOnce sync.Once

// Open creates the data directory (0700), tightens the database file to 0600,
// enables StrictPragmas and returns a connection pool sized for a single
// local SQLite writer. A single connection reduces write lock contention; WAL
// is only safe on a local filesystem and must never be shared over NFS/SMB.
//
// 存储布局（data/ 是唯一需要备份的目录，也是权限与挂载检查的边界）：
//
//	data/db/goweb.db     数据库（含 WAL/SHM）
//	data/media/…         全部媒体文件，按用途分子目录
//	data/logs/           应用日志
//	data/certs/          TLS 证书
func Open(cfg config.Config) (*sql.DB, error) {
	dataRoot := cfg.DataDir
	if dataRoot == "" {
		dataRoot = filepath.Dir(cfg.DBPath)
	}
	// 必须按 data/ 而不是 data/db 检查：data 被 bind mount 时，只检查子目录
	// 会漏掉挂载点，随后递归 chown/chmod 就会改到外部目录。
	if err := CheckDataMounts(dataRoot); err != nil {
		return nil, err
	}
	if err := CheckLocalFilesystem(dataRoot); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataRoot, 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := chmodPrivateDir(dataRoot); err != nil {
		return nil, fmt.Errorf("chmod data directory: %w", err)
	}
	// 旧布局把库和品牌文件直接放在 data/ 下。先搬到新位置再打开库，否则
	// 新路径会建一个空库，用户看到的就是"数据没了"。
	if err := migrateLegacyLayout(dataRoot); err != nil {
		return nil, err
	}
	dir := filepath.Dir(cfg.DBPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	if err := chmodPrivateDir(dir); err != nil {
		return nil, fmt.Errorf("chmod database directory: %w", err)
	}
	f, err := os.OpenFile(cfg.DBPath, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close database file: %w", err)
	}
	if err := os.Chmod(cfg.DBPath, 0600); err != nil {
		return nil, fmt.Errorf("chmod database file: %w", err)
	}
	strictOnce.Do(func() { sqlite.StrictPragmas(true) })

	db, err := sql.Open("sqlite", cfg.DBDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ConnTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	return db, nil
}

// chmodPrivateDir 把专用目录收紧到 0700。MkdirAll 不会改动已存在目录的
// 权限，所以旧版 0755 的 data/ 必须显式收紧一次。
// "."、文件系统根、os.TempDir()、/tmp 是共享目录，不属于我们：非 root
// chmod 会 EPERM，root 会把 /tmp 的 1777 改坏。macOS 的 os.TempDir() 在
// /var/folders/... 下，而 /tmp 是指向 /private/tmp 的链接，所以单独判断。
func chmodPrivateDir(dir string) error {
	cleanDir := filepath.Clean(dir)
	vol := filepath.VolumeName(cleanDir)
	isRoot := cleanDir == string(filepath.Separator) ||
		(vol != "" && cleanDir == vol+string(filepath.Separator))
	isShared := cleanDir == "." || isRoot ||
		cleanDir == filepath.Clean(os.TempDir()) ||
		cleanDir == filepath.Join(string(filepath.Separator), "tmp")
	if isShared {
		return nil
	}
	return os.Chmod(cleanDir, 0700)
}

// legacyDBSuffixes 是 SQLite 主库之外的伴生文件。搬迁必须连 -wal 一起搬，
// 否则旧库 WAL 里已提交但未 checkpoint 的事务会丢。
var legacyDBSuffixes = []string{"", "-wal", "-shm", "-journal"}

// migrateLegacyLayout 把旧版布局搬到 data/db 与 data/media/branding。
// 只在目标不存在时搬迁，幂等；两边同时存在时宁可启动失败也不覆盖数据。
func migrateLegacyLayout(dataRoot string) error {
	if err := migrateLegacyDatabase(dataRoot); err != nil {
		return err
	}
	return migrateLegacyBranding(dataRoot)
}

func migrateLegacyDatabase(dataRoot string) error {
	legacy := filepath.Join(dataRoot, "goweb.db")
	newDir := filepath.Join(dataRoot, "db")
	newPath := filepath.Join(newDir, "goweb.db")
	if _, err := os.Lstat(legacy); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat 旧数据库 %s: %w", legacy, err)
	}
	if _, err := os.Lstat(newPath); err == nil {
		return fmt.Errorf("同时存在旧布局 %s 和新布局 %s：请确认保留哪一份（改名的那个不会被读取），再重新启动", legacy, newPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", newPath, err)
	}
	if err := os.MkdirAll(newDir, 0700); err != nil {
		return fmt.Errorf("create database directory: %w", err)
	}
	for _, suffix := range legacyDBSuffixes {
		src := legacy + suffix
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("stat %s: %w", src, err)
		}
		dst := newPath + suffix
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("搬迁 %s -> %s: %w", src, dst, err)
		}
	}
	return nil
}

func migrateLegacyBranding(dataRoot string) error {
	legacy := filepath.Join(dataRoot, "branding")
	fi, err := os.Lstat(legacy)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat 旧品牌目录 %s: %w", legacy, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("旧品牌目录 %s 不是目录：请人工确认后再启动", legacy)
	}
	target := filepath.Join(dataRoot, "media", "branding")
	if _, err := os.Lstat(target); os.IsNotExist(err) {
		// 同一个 data 树内 rename 是原子的，不会出现搬一半的目录。
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return fmt.Errorf("create media directory: %w", err)
		}
		if err := os.Rename(legacy, target); err != nil {
			return fmt.Errorf("搬迁品牌目录 %s -> %s: %w", legacy, target, err)
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", target, err)
	}
	// 两边都在（例如目标目录已被手工创建）：逐个搬文件，不覆盖同名文件。
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return fmt.Errorf("read %s: %w", legacy, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		src := filepath.Join(legacy, e.Name())
		dst := filepath.Join(target, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat %s: %w", dst, err)
		}
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("搬迁 %s -> %s: %w", src, dst, err)
		}
	}
	// 只删空目录；还有内容就留着，不冒险删用户文件。
	_ = os.Remove(legacy)
	return nil
}

// Migrate applies all embedded Goose migrations.
func Migrate(db *sql.DB) error {
	goose.SetBaseFS(dbfiles.FS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		return fmt.Errorf("goose dialect: %w", err)
	}
	if err := goose.Up(db, "migrations"); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	if err := backfillRoleNameKeys(db); err != nil {
		return fmt.Errorf("backfill role name keys: %w", err)
	}
	return nil
}

// backfillRoleNameKeys 修正迁移 SQL 无法计算的非 ASCII 大小写：升级前已有的
// 角色用 Go 的同一规则重算唯一键。先整体检测新规则下的重名冲突，再在一个
// 事务里更新全部行；发现冲突时不做任何修改，并给出可操作的恢复提示。
func backfillRoleNameKeys(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT id, name FROM roles ORDER BY id`)
	if err != nil {
		return err
	}
	type roleName struct {
		id   int64
		name string
		key  string
	}
	var roles []roleName
	for rows.Next() {
		var r roleName
		if err := rows.Scan(&r.id, &r.name); err != nil {
			rows.Close()
			return err
		}
		r.key = rbac.RoleNameKey(r.name)
		roles = append(roles, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	// db 的 MaxOpenConns=1，先释放唯一连接再逐行 UPDATE，否则会卡死。
	if err := rows.Close(); err != nil {
		return err
	}
	if len(roles) == 0 {
		return nil
	}

	groups := make(map[string][]roleName, len(roles))
	for _, r := range roles {
		groups[r.key] = append(groups[r.key], r)
	}
	var conflicts []string
	for key, group := range groups {
		if len(group) < 2 {
			continue
		}
		parts := make([]string, 0, len(group))
		for _, r := range group {
			parts = append(parts, fmt.Sprintf("ID %d %q", r.id, r.name))
		}
		conflicts = append(conflicts, fmt.Sprintf("%s（%s）", key, strings.Join(parts, "、")))
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return fmt.Errorf(
			"角色名称存在 Unicode 大小写冲突：%s。为避免部分回填，Go 层没有更新任何角色行；00005 迁移的 SQL 初始化已在本次或之前的迁移中执行（name_key 按 SQLite lower(name) 写入，角色名称未变）。角色名称创建后不能在后台修改，请先停服务，直接改数据库后重启，例如 UPDATE roles SET name='唯一名称' WHERE id=<冲突ID>；重启会按新名称重新计算 name_key",
			strings.Join(conflicts, "；"))
	}

	for _, r := range roles {
		if _, err := tx.Exec(`UPDATE roles SET name_key = ? WHERE id = ?`, r.key, r.id); err != nil {
			return fmt.Errorf("update role %d: %w", r.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Seed inserts the built-in roles/permissions and, only when the users table
// is empty, bootstraps the first administrator. It is safe to call repeatedly.
func Seed(ctx context.Context, db *sql.DB, adminPassword string, log *slog.Logger) error {
	_, err := SeedWithResult(ctx, db, adminPassword, log)
	return err
}

// SeedWithResult is Seed with a reliable report of whether this call actually
// created the first administrator. Callers that print a one-time password must
// use this result rather than a pre-transaction user count: another process can
// win the initialisation race.
func SeedWithResult(ctx context.Context, db *sql.DB, adminPassword string, log *slog.Logger) (bool, error) {
	created := false
	err := seed(ctx, db, adminPassword, log, &created)
	return created, err
}

func seed(ctx context.Context, db *sql.DB, adminPassword string, log *slog.Logger, created *bool) error {
	adminCreated := false
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("seed begin: %w", err)
	}
	defer tx.Rollback()
	qt := store.New(tx)

	// 出厂只预置超级管理员。业务角色由管理员在「角色与权限」页面按需
	// 创建，避免默认模板被误当成固定权限组。
	roles := []struct {
		code, name, desc string
		perms            []string
	}{
		{rbac.SystemAdminCode, "超级管理员", "固定的全部权限；新增模块的权限自动生效", rbac.Codes()},
	}
	for _, role := range roles {
		// Only seed default permissions when the built-in role is first
		// created. On later boots neither the role's name/description nor its
		// permission set is touched, so administrator edits survive restarts.
		res, err := tx.ExecContext(ctx,
			`INSERT INTO roles (code, name, name_key, description) VALUES (?, ?, ?, ?)
			 ON CONFLICT(code) DO NOTHING`,
			role.code, role.name, rbac.RoleNameKey(role.name), role.desc)
		if err != nil {
			return fmt.Errorf("seed role %s: %w", role.code, err)
		}
		created, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("seed role %s rows: %w", role.code, err)
		}
		if created == 0 {
			continue
		}
		r, err := qt.GetRoleByCode(ctx, role.code)
		if err != nil {
			return fmt.Errorf("seed role lookup %s: %w", role.code, err)
		}
		for _, p := range role.perms {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO role_permissions (role_id, permission) VALUES (?, ?)
				 ON CONFLICT DO NOTHING`, r.ID, p); err != nil {
				return fmt.Errorf("seed permission %s: %w", p, err)
			}
		}
	}

	if err := pruneLegacyOperatorRole(ctx, tx, log); err != nil {
		return err
	}

	count, err := qt.CountUsers(ctx)
	if err != nil {
		return fmt.Errorf("seed count users: %w", err)
	}
	if count == 0 {
		if err := security.ValidatePasswordStrength(adminPassword); err != nil {
			return fmt.Errorf("bootstrap admin password: %w", err)
		}
		// The initial password is random and policy-compliant, generated by
		// app.Open. Hash it and force a change after first login.
		hash, err := security.HashPassword(adminPassword)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		user, err := qt.CreateUser(ctx, store.CreateUserParams{
			Username:           security.DefaultAdminUsername,
			DisplayName:        "Administrator",
			PasswordHash:       hash,
			Status:             "active",
			MustChangePassword: 1,
			CreatedAt:          now,
			UpdatedAt:          now,
		})
		if err != nil {
			return fmt.Errorf("bootstrap admin: %w", err)
		}
		adminCreated = true
		adminRole, err := qt.GetRoleByCode(ctx, "admin")
		if err != nil {
			return fmt.Errorf("bootstrap admin role: %w", err)
		}
		if err := qt.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: user.ID, RoleID: adminRole.ID}); err != nil {
			return fmt.Errorf("bootstrap admin role assignment: %w", err)
		}
		if err := audit.New(qt, log).Record(ctx, audit.Event{
			EventType: "system", Module: "auth", Action: "create", Outcome: "success",
			ActorID: user.ID, ActorName: user.Username, TargetType: "user",
			TargetID: fmt.Sprint(user.ID), Detail: map[string]any{"username": user.Username},
		}); err != nil {
			return fmt.Errorf("bootstrap audit: %w", err)
		}
		if log != nil {
			log.Info("bootstrap administrator created; password change required")
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("seed commit: %w", err)
	}
	*created = adminCreated
	return nil
}

const legacyOperatorCode = "operator"

// pruneLegacyOperatorRole removes the old unused default template. If an
// administrator has already assigned it to users, it is left in place so a
// software upgrade cannot silently remove those accounts' role.
func pruneLegacyOperatorRole(ctx context.Context, tx *sql.Tx, log *slog.Logger) error {
	var assigned int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_roles WHERE role_id = (SELECT id FROM roles WHERE code = ?)`,
		legacyOperatorCode).Scan(&assigned); err != nil {
		return fmt.Errorf("count legacy operator users: %w", err)
	}
	if assigned > 0 {
		if log != nil {
			log.Warn("legacy operator role is still assigned; left unchanged",
				"role", legacyOperatorCode, "users", assigned)
		}
		return nil
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE code = ?`, legacyOperatorCode)
	if err != nil {
		return fmt.Errorf("delete legacy operator role: %w", err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("legacy operator rows: %w", err)
	}
	if removed > 0 && log != nil {
		log.Info("removed unused legacy operator role")
	}
	return nil
}
