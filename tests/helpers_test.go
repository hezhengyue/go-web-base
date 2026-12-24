package tests

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/app"
	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

// testPassword 必须是默认策略（12 位，大写 + 小写 + 数字）的合规样本；
// 早期版本只数类别数量，所以这个样本改成显式含大写。
const testPassword = "A-Very-Strong-Password-123"

const (
	testOperatorCode = "operator"
	testOperatorName = "业务管理员"
)

// testEnv returns the three public settings used by the test configuration.
// Storage paths are anchored separately with Config.SetAppDir so one test
// cannot accidentally use another test's database.
func testEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"APP_ENV":  "dev",
		"ADDR":     "127.0.0.1:24443",
		"TLS_MODE": "false",
	}
}

func loadTestConfig(t *testing.T) config.Config {
	t.Helper()
	env := testEnv(t)
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("load test config: %v", err)
	}
	cfg.SetAppDir(t.TempDir())
	// Tests seed a strong, known password directly; production initialisation
	// generates a random one-time password instead.
	// Production defaults are intentionally strict; tests issue many requests
	// from one address and would otherwise trip the login limiter.
	cfg.RateLimitRPS = 200
	cfg.RateLimitBurst = 400
	cfg.LoginRateLimitRPS = 200
	cfg.LoginRateLimitBurst = 400
	return cfg
}

// newDB opens, migrates and seeds a fresh database for one test.
func newDB(t *testing.T) (*sql.DB, config.Config) {
	t.Helper()
	cfg := loadTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := database.Seed(context.Background(), db, testPassword, nil); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return db, cfg
}

// buildHandler produces the exact production router with a quiet logger.
func buildHandler(cfg config.Config, db *sql.DB) (http.Handler, error) {
	return buildHandlerWithOptions(cfg, db, app.Options{})
}

// buildHandlerWithOptions is the same router with explicit injection points,
// used where an OS-level failure cannot be reproduced reliably (Windows share
// modes, for example).
func buildHandlerWithOptions(cfg config.Config, db *sql.DB, opts app.Options) (http.Handler, error) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return app.NewHandlerWithOptions(cfg, db, log, opts)
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// adminActor 是系统管理员的服务层身份：持有 admin 角色即拥有全部权限点，
// 与 session 层的 EffectivePermissions 行为一致。
func adminActor() users.Actor {
	return users.Actor{
		Name: "admin", Role: rbac.SystemAdminCode, Permissions: rbac.Codes(),
	}
}

// adminID 返回已存在的 admin 账号 ID；测试里给"改自己"的场景用。
func adminID(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	u, err := store.New(db).GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatalf("lookup admin: %v", err)
	}
	return u.ID
}

// actorWith 构造一个只有指定权限、角色为业务管理员的普通操作者。
func actorWith(perms ...string) users.Actor {
	return users.Actor{ID: 999, Name: "hr", Role: testOperatorCode, Permissions: perms}
}

// roleIDByName 按「角色名称」查角色主键；内置超管也接受它的代码 "admin"，
// 因为它的名称是中文。角色名称创建后不可修改，所以这是测试里稳定的定位方式。
func roleIDByName(t *testing.T, q *store.Queries, name string) int64 {
	t.Helper()
	roles, err := q.ListRoles(context.Background())
	if err != nil {
		t.Fatalf("list roles: %v", err)
	}
	for _, r := range roles {
		if r.Name == name || r.Code == name {
			return r.ID
		}
	}
	if name == testOperatorCode || name == testOperatorName {
		return createTestOperatorRole(t, q)
	}
	t.Fatalf("role %q not found", name)
	return 0
}

// createTestOperatorRole explicitly creates the old template for tests that
// need a non-admin role. Production no longer seeds this role.
func createTestOperatorRole(t *testing.T, q *store.Queries) int64 {
	t.Helper()
	ctx := context.Background()
	id, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code:        testOperatorCode,
		Name:        testOperatorName,
		NameKey:     rbac.RoleNameKey(testOperatorName),
		Description: "测试用业务管理员",
	})
	if err != nil {
		t.Fatalf("create test operator role: %v", err)
	}
	for _, permission := range []string{
		rbac.PermUsersRead, rbac.PermUsersWrite, rbac.PermAuditRead,
	} {
		if err := q.InsertRolePermission(ctx, store.InsertRolePermissionParams{
			RoleID: id, Permission: permission,
		}); err != nil {
			t.Fatalf("insert test operator permission %s: %v", permission, err)
		}
	}
	return id
}

// roleNameOf 返回账号当前角色的名称，用于断言"角色显示名称而不是内部代码"。
func roleNameOf(t *testing.T, q *store.Queries, userID int64) string {
	t.Helper()
	rows, err := q.ListRolesForUser(context.Background(), userID)
	if err != nil {
		t.Fatalf("list roles for user: %v", err)
	}
	if len(rows) == 0 {
		return ""
	}
	return rows[0].Name
}

// installFailSessionTouchTrigger 让所有 sessions.last_seen_at 更新都失败，
// 用来验证活动续期失败不会被伪装成「会话正常失效」。
func installFailSessionTouchTrigger(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `CREATE TRIGGER fail_session_touch
		BEFORE UPDATE OF last_seen_at ON sessions
		BEGIN
			SELECT RAISE(ABORT, 'forced touch failure');
		END`)
}
