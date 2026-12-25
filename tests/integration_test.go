package tests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	dbfiles "github.com/your-org/go-web-base/db"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

func TestMigrationAndIdempotentSeed(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	roles, err := q.ListRoles(ctx)
	if err != nil || len(roles) != 1 {
		t.Fatalf("roles: %v %v", roles, err)
	}
	byCode := map[string]bool{}
	for _, r := range roles {
		byCode[r.Code] = true
	}
	// 出厂只预置超级管理员；业务角色由管理员按需创建。
	if !byCode[rbac.SystemAdminCode] {
		t.Fatalf("seed missing role %q: %v", rbac.SystemAdminCode, roles)
	}
	if byCode[testOperatorCode] || byCode["viewer"] {
		t.Fatalf("默认只应预置超级管理员: %v", roles)
	}
	perms, err := q.ListPermissionsForUser(ctx, 1)
	if err != nil || len(perms) == 0 {
		t.Fatalf("admin permissions: %v %v", perms, err)
	}
	// admin 必须拿到权限目录里的全部权限点，否则新加的页面自己都进不去。
	if len(perms) != len(rbac.Codes()) {
		t.Fatalf("admin permissions = %v, want all %v", perms, rbac.Codes())
	}
	if count, err := q.CountUsers(ctx); err != nil || count != 1 {
		t.Fatalf("user count = %d, %v", count, err)
	}

	// 种子插入时就必须算好 name_key，不能留空等唯一索引冲突。
	for _, r := range roles {
		if r.NameKey != rbac.RoleNameKey(r.Name) {
			t.Fatalf("role %q name_key = %q, want %q", r.Name, r.NameKey, rbac.RoleNameKey(r.Name))
		}
	}

	// Re-running seed must not duplicate anything.
	if err := database.Seed(ctx, db, testPassword, nil); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if count, err := q.CountUsers(ctx); err != nil || count != 1 {
		t.Fatalf("seed is not idempotent: %d, %v", count, err)
	}
	if roles, err := q.ListRoles(ctx); err != nil || len(roles) != 1 {
		t.Fatalf("seed duplicated roles: %d, %v", len(roles), err)
	}

	// 结构版本：00001 基线 + 00002 登录保护 + 00003 口令有效期 + 00004 空闲超时
	// + 00005 角色名唯一键 + 00006 用户邮箱 + 00007 任务中心，不允许再回放出历史补丁。
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != 7 {
		t.Fatalf("schema version = %d, want 7", version)
	}
	// 结构层保证“一用户一角色”：user_id 是 user_roles 的主键。
	var pkCols int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('user_roles') WHERE pk > 0`).Scan(&pkCols); err != nil {
		t.Fatal(err)
	}
	if pkCols != 1 {
		t.Fatalf("user_roles 主键列数 = %d, want 1（user_id）", pkCols)
	}
}

// 迁移 SQL 的 lower() 只处理 ASCII；升级已有角色时，Migrate 里的 Go
// 回填必须把 Σ 的旧键 ς 修正成简单折叠后的 Σ。
func TestMigrateBackfillsUnicodeRoleNameKey(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	if _, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code: "legacy_unicode", Name: "Σ", NameKey: "ς", Description: "旧数据",
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := db.QueryRowContext(ctx, `SELECT name_key FROM roles WHERE code = 'legacy_unicode'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != rbac.RoleNameKey("Σ") {
		t.Fatalf("name_key = %q, want %q", key, rbac.RoleNameKey("Σ"))
	}
}

// 真正模拟旧库升级：先停在迁移 4（roles 还没有 name_key），写入 Σ/ς，再跑
// 00005 的 SQL 初始化和 Go 回填。冲突时 SQL 已经给 name_key 写入 lower(name)，
// 但 Go 层不应再改任何行；提示必须说明这一点，并给出可执行的数据库恢复方式。
func TestMigrateFromVersion4ReportsUnicodeRoleNameConflict(t *testing.T) {
	cfg := loadTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	goose.SetBaseFS(dbfiles.FS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 4); err != nil {
		t.Fatalf("migrate to v4: %v", err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx,
		`INSERT INTO roles (code, name, description) VALUES
		 ('legacy_sigma', 'Σ', '旧数据'), ('legacy_final_sigma', 'ς', '旧数据')`); err != nil {
		t.Fatal(err)
	}

	err = database.Migrate(db)
	if err == nil {
		t.Fatal("migration accepted conflicting Unicode role names")
	}
	msg := err.Error()
	for _, want := range []string{"Unicode 大小写冲突", "Go 层没有更新任何角色行", "UPDATE roles SET name="} {
		if !strings.Contains(msg, want) {
			t.Fatalf("migration error %q does not contain %q", msg, want)
		}
	}
	// 00005 已由 Goose 提交，版本应是 5；Go 层检测冲突后才失败。
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT max(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("goose version = %d, want 7", version)
	}
	// SQL 初始化把 name_key 写成 SQLite lower(name)，Σ/ς 都保持原样；
	// 角色名称不能被动过。
	keys := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT code, name_key FROM roles`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var code, key string
		if err := rows.Scan(&code, &key); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		keys[code] = key
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if keys["legacy_sigma"] != "Σ" || keys["legacy_final_sigma"] != "ς" {
		t.Fatalf("unexpected SQL-initialised name_keys: %#v", keys)
	}

	// 按错误提示改库后重启：Go 回填应能完成，两个键变成简单折叠后的唯一值。
	if _, err := db.ExecContext(ctx,
		`UPDATE roles SET name = 'Sigma' WHERE code = 'legacy_sigma'`); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate after fixing conflict: %v", err)
	}
	var recovered string
	if err := db.QueryRowContext(ctx,
		`SELECT name_key FROM roles WHERE code = 'legacy_sigma'`).Scan(&recovered); err != nil {
		t.Fatal(err)
	}
	if recovered != rbac.RoleNameKey("Sigma") {
		t.Fatalf("recovered name_key = %q, want %q", recovered, rbac.RoleNameKey("Sigma"))
	}
}

// 已升级到 v5 的库如果再次出现同名冲突（例如手工改库），Go 回填也必须先
// 检测并拒绝，不出现部分更新。
func TestMigrateReportsUnicodeRoleNameConflict(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	ids := map[string]int64{}
	for _, r := range []store.CreateRoleParams{
		{Code: "legacy_sigma", Name: "Σ", NameKey: "Σ", Description: "旧数据"},
		{Code: "legacy_final_sigma", Name: "ς", NameKey: "ς", Description: "旧数据"},
	} {
		id, err := q.CreateRole(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		ids[r.Name] = id
	}
	err := database.Migrate(db)
	if err == nil {
		t.Fatal("migration accepted conflicting Unicode role names")
	}
	msg := err.Error()
	for _, want := range []string{"Unicode 大小写冲突", "Σ", "ς", "ID"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("migration error %q does not contain %q", msg, want)
		}
	}
	// 检测阶段就返回，两行的旧 name_key 都不能被部分改写。
	for name, id := range ids {
		var key string
		if err := db.QueryRowContext(ctx, `SELECT name_key FROM roles WHERE id = ?`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if key != name {
			t.Fatalf("role %q name_key changed to %q before conflict was reported", name, key)
		}
	}
}

func TestSeedRemovesUnusedLegacyOperatorRole(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	if _, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code: testOperatorCode, Name: testOperatorName,
		NameKey: rbac.RoleNameKey(testOperatorName), Description: "旧默认模板",
	}); err != nil {
		t.Fatalf("create legacy role: %v", err)
	}
	if err := database.Seed(ctx, db, testPassword, nil); err != nil {
		t.Fatalf("seed: %v", err)
	}
	roles, err := q.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 1 || roles[0].Code != rbac.SystemAdminCode {
		t.Fatalf("未使用的旧业务管理员角色应被清理: %v", roles)
	}
}

func TestCreateUserTransactionRollsBack(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	countRows := func() (int, int, int) {
		var usersN, rolesN, auditN int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&usersN); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_roles`).Scan(&rolesN); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&auditN); err != nil {
			t.Fatal(err)
		}
		return usersN, rolesN, auditN
	}
	beforeUsers, beforeRoles, beforeAudit := countRows()
	_, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "rollback-user", DisplayName: "Rollback", Password: testPassword,
		RoleID: 99999, Actor: adminActor(),
	})
	if err == nil || !errors.Is(err, users.ErrUnknownRole) {
		t.Fatalf("expected unknown role error, got %v", err)
	}
	afterUsers, afterRoles, afterAudit := countRows()
	if afterUsers != beforeUsers || afterRoles != beforeRoles || afterAudit != beforeAudit {
		t.Fatalf("transaction did not roll back: before=(%d,%d,%d) after=(%d,%d,%d)",
			beforeUsers, beforeRoles, beforeAudit, afterUsers, afterRoles, afterAudit)
	}
}

// 一个账号在列表里只出现一次，角色列只显示唯一那个角色；
// 再次分配角色是覆盖（唯一索引 + upsert），不是追加。
func TestUserHasExactlyOneRole(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "single", DisplayName: "Single Role", Password: testPassword,
		RoleID: roleIDByName(t, q, testOperatorCode), Actor: adminActor(),
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := users.SetRoleTx(ctx, db, q, nil, id, roleIDByName(t, q, rbac.SystemAdminCode), adminActor()); err != nil {
		t.Fatalf("replace role: %v", err)
	}
	rows, err := q.ListUsersFiltered(ctx, store.ListUsersFilteredParams{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range rows {
		if row.ID == id {
			found++
			if strings.TrimSpace(row.RoleNames) != "超级管理员" {
				t.Fatalf("role column = %q, want 超级管理员", row.RoleNames)
			}
		}
	}
	if found != 1 {
		t.Fatalf("user appeared %d times, want exactly 1", found)
	}
}

func TestStatusChangeRevokesSessionsInSameTransaction(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, cfg.Addr)
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// The last-active-admin guard requires a second admin before disabling
	// this one.
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "admin-two", DisplayName: "Admin Two", Password: testPassword,
		RoleID: roleIDByName(t, q, rbac.SystemAdminCode), Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetStatusTx(ctx, db, q, nil, user.ID, "disabled", adminActor()); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.GetSession(ctx, token); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("session survived disable: %v", err)
	}
	updated, err := q.GetUserByID(ctx, user.ID)
	if err != nil || updated.Status != "disabled" {
		t.Fatalf("status not updated: %+v %v", updated, err)
	}
	logs, err := q.ListAuditLogsFiltered(ctx, store.ListAuditLogsFilteredParams{Limit: 10})
	if err != nil || len(logs) == 0 || logs[0].Action != "disable" {
		t.Fatalf("audit action not recorded: %+v %v", logs, err)
	}
}
