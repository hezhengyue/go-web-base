// Package database opens the SQLite database, runs embedded migrations and
// performs idempotent seed initialisation.
package database

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pressly/goose/v3"
	"modernc.org/sqlite"

	dbfiles "github.com/hezhengyue/go-web-base/db"
	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/safepath"
	"github.com/hezhengyue/go-web-base/platform/security"
)

var strictOnce sync.Once

// CheckDataRoot 在创建任何文件之前确认 data/ 可用：真实目录（不是链接）、
// 不是挂载点、位于允许的本地文件系统。返回规范化后的路径，调用方后续的
// MkdirAll、Chmod 都必须用它，检查与操作才是同一个路径。
//
// 启动流程必须在打开日志文件之前调用它。日志目录比数据库更早创建，如果只
// 在 Open 里检查，放在 NFS/SMB 上的 data/ 已经被写入一份日志了，做不到
// "不允许的数据目录里不产生任何文件"。
func CheckDataRoot(dataRoot string) (string, error) {
	clean, err := safepath.Dir(dataRoot, "数据目录")
	if err != nil {
		return "", err
	}
	if err := CheckDataMounts(clean); err != nil {
		return "", err
	}
	if err := CheckLocalFilesystem(clean); err != nil {
		return "", err
	}
	return clean, nil
}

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
	// 启动入口通常已经检查过；这里再检查一次，保证直接调用 Open 的路径
	// （测试、reset-admin）也有相同的保护。
	cleanRoot, err := CheckDataRoot(dataRoot)
	if err != nil {
		return nil, err
	}
	dataRoot = cleanRoot
	if err := os.MkdirAll(dataRoot, 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := chmodPrivateDir(dataRoot); err != nil {
		return nil, fmt.Errorf("chmod data directory: %w", err)
	}
	// 旧布局把库和品牌文件直接放在 data/ 下。这里不做自动搬迁：主库和
	// WAL 必须作为一个整体移动，中途失败会留下"新库 + 旧 WAL"的半迁移
	// 状态，比直接拒绝启动危险得多。检测到旧数据就明确报错，让人工处理。
	if err := checkLegacyLayout(dataRoot); err != nil {
		return nil, err
	}
	dir := filepath.Dir(cfg.DBPath)
	cleanDir, err := safepath.Dir(dir, "数据库目录")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cleanDir, 0700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	if err := chmodPrivateDir(cleanDir); err != nil {
		return nil, fmt.Errorf("chmod database directory: %w", err)
	}
	// 用 safepath.OpenFile 打开：检查与打开是同一个规范化路径，Windows 上
	// 还会在句柄层面再确认一次不是 Reparse Point，不留检查与打开之间的窗口。
	f, err := safepath.OpenFile(cfg.DBPath, os.O_RDWR|os.O_CREATE, 0600, "数据库")
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	// 在已打开的句柄上收紧权限：不再对路径做第二次 Chmod。
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return nil, fmt.Errorf("chmod database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close database file: %w", err)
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

// legacyDBSuffixes 是 SQLite 主库之外的伴生文件。它们和主库是同一个数据库
// 的一部分：只搬主库会丢掉 WAL 里已提交但未 checkpoint 的事务。
var legacyDBSuffixes = []string{"", "-wal", "-shm", "-journal"}

// LegacyDatabaseFiles 返回旧版布局下仍然存在的数据库文件（含伴生文件）。
// CLI 在调用 Open 之前也要给出同样的提示，因此把清单抽出来共用，避免
// reset-admin 与启动流程对"哪些算旧库"各说一套。
//
// Lstat 的错误要区分开：只有"不存在"才算没有旧文件，权限不足、路径过长
// 这类错误必须往上抛，否则会把"检查不了"当成"没有旧库"，接着在新位置
// 建一个空库。
func LegacyDatabaseFiles(dataRoot string) ([]string, error) {
	var found []string
	legacyDB := filepath.Join(dataRoot, "goweb.db")
	for _, suffix := range legacyDBSuffixes {
		path := legacyDB + suffix
		if _, err := os.Lstat(path); err == nil {
			found = append(found, path)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
	}
	return found, nil
}

// checkLegacyLayout 检测旧版布局（data/goweb.db、data/branding）并拒绝启动。
//
// 这里刻意不自动搬迁：主库与 WAL/SHM/JOURNAL 必须作为一个整体移动，如果主库
// 已移走而 WAL 移动失败，下次启动只看主库就会认为"无需迁移"，直接打开新库，
// 旧 WAL 里已提交的事务就永久丢了。测试阶段数据可以直接删，报错成本远低于
// 留下半迁移状态，所以只给出明确指令，不动任何文件。
//
// 用 Lstat 而不是 Stat：旧库是符号链接时也要命中并拒绝，绝不跟随链接。
func checkLegacyLayout(dataRoot string) error {
	stale, err := LegacyDatabaseFiles(dataRoot)
	if err != nil {
		return err
	}
	legacyBranding := filepath.Join(dataRoot, "branding")
	if _, err := os.Lstat(legacyBranding); err == nil {
		stale = append(stale, legacyBranding)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat 旧品牌目录 %s: %w", legacyBranding, err)
	}
	if len(stale) == 0 {
		return nil
	}
	return fmt.Errorf("检测到旧版数据布局：%s。本版本使用 %s 与 %s，不会自动搬迁"+
		"（主库和 WAL 分开移动会留下半迁移状态）。请先停止服务，删除上述旧文件"+
		"（测试数据可直接删除），或按 README 的步骤手工整体移动后重新启动",
		strings.Join(stale, "、"),
		filepath.Join(dataRoot, "db", "goweb.db"),
		filepath.Join(dataRoot, "media", "branding"))
}

// Migration describes one business module migration set. Name must be a stable
// lowercase identifier (for example "inventory" or "billing"); each module gets
// its own goose version table, so business numbering never collides with Base
// migrations or with another module when Base ships new migrations later.
type Migration struct {
	Name string
	FS   fs.FS
	Dir  string
}

var migrationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

// validateMigration checks one migration set and returns its normalized name
// and rooted filesystem. It is shared by MigrateAll's preflight and
// MigrateModule so invalid or conflicting registrations fail before any
// database change is applied.
func validateMigration(m Migration) (string, fs.FS, error) {
	name := strings.TrimSpace(m.Name)
	if !migrationNamePattern.MatchString(name) {
		return "", nil, fmt.Errorf("业务迁移名称不合法：%q（需为小写字母开头，仅含小写字母、数字、下划线，最长 41 字符）", m.Name)
	}
	if m.FS == nil {
		return "", nil, fmt.Errorf("业务迁移 %q 未提供文件系统", name)
	}
	root := m.FS
	dir := strings.Trim(strings.TrimSpace(m.Dir), "/")
	if dir != "" && dir != "." {
		sub, err := fs.Sub(m.FS, dir)
		if err != nil {
			return "", nil, fmt.Errorf("业务迁移 %q 读取目录 %q: %w", name, m.Dir, err)
		}
		root = sub
	}
	return name, root, nil
}

// MigrateModule applies one business module's migration set using its own
// goose version table (goose_<name>_db_version). It never modifies Base's
// goose_db_version table and must only create/alter the module's own tables.
func MigrateModule(db *sql.DB, m Migration) error {
	name, root, err := validateMigration(m)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(
		goose.DialectSQLite3, db, root,
		goose.WithTableName("goose_"+name+"_db_version"),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("业务迁移 %q 初始化: %w", name, err)
	}
	if _, err := provider.Up(context.Background()); err != nil {
		return fmt.Errorf("业务迁移 %q 执行失败: %w", name, err)
	}
	return nil
}

// MigrateAll validates every business module migration set first, then applies
// Base's embedded core migrations, then each business module migration in the
// order supplied by baseapp. Validation before Migrate means a duplicate or
// malformed module migration never leaves the core schema upgraded.
func MigrateAll(db *sql.DB, modules []Migration) error {
	seen := make(map[string]bool, len(modules))
	for _, m := range modules {
		name, _, err := validateMigration(m)
		if err != nil {
			return err
		}
		if seen[name] {
			return fmt.Errorf("业务迁移 %q 重复注册", name)
		}
		seen[name] = true
	}
	if err := Migrate(db); err != nil {
		return err
	}
	for _, m := range modules {
		if err := MigrateModule(db, m); err != nil {
			return err
		}
	}
	return nil
}

// Migrate applies all embedded Base core Goose migrations.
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
		if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
			EventType: audit.EventSystem, Module: "auth", Action: "create", Outcome: audit.OutcomeSuccess,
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
