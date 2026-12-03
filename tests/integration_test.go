package tests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goweb/internal/platform/database"
	"goweb/internal/platform/rbac"
	"goweb/internal/platform/session"
	"goweb/internal/store"
	"goweb/internal/users"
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

	// 结构版本：00001 基线 + 00002 登录保护 + 00003 口令有效期 + 00004 空闲超时，
	// 不允许再回放出历史补丁。
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != 4 {
		t.Fatalf("schema version = %d, want 4", version)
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

func TestSeedRemovesUnusedLegacyOperatorRole(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	if _, err := q.CreateRole(ctx, store.CreateRoleParams{
		Code: testOperatorCode, Name: testOperatorName, Description: "旧默认模板",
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
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, cfg.Addr)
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
