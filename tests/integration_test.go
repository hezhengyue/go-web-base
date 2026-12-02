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
	if err != nil || len(roles) != 2 {
		t.Fatalf("roles: %v %v", roles, err)
	}
	byCode := map[string]bool{}
	for _, r := range roles {
		byCode[r.Code] = true
	}
	// 出厂两个角色：超级管理员（固定全部权限）与业务管理员（模板）。
	for _, want := range []string{rbac.SystemAdminCode, rbac.DefaultOperator} {
		if !byCode[want] {
			t.Fatalf("seed missing role %q: %v", want, roles)
		}
	}
	if byCode["viewer"] {
		t.Fatalf("默认只读角色不应再预置: %v", roles)
	}
	perms, err := q.ListPermissionsForUser(ctx, 1)
	if err != nil || len(perms) == 0 {
		t.Fatalf("admin permissions: %v %v", perms, err)
	}
	// admin 必须拿到权限目录里的全部权限点，否则新加的页面自己都进不去。
	if len(perms) != len(rbac.Codes()) {
		t.Fatalf("admin permissions = %v, want all %v", perms, rbac.Codes())
	}
	operator, err := q.GetRoleByCode(ctx, rbac.DefaultOperator)
	if err != nil {
		t.Fatal(err)
	}
	operatorPerms, err := q.ListRolePermissions(ctx, operator.ID)
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, row := range operatorPerms {
		has[row.Permission] = true
	}
	for _, want := range []string{rbac.PermUsersRead, rbac.PermUsersWrite, rbac.PermAuditRead} {
		if !has[want] {
			t.Fatalf("operator 模板缺少 %s：%v", want, operatorPerms)
		}
	}
	for _, denied := range []string{rbac.PermSettingsRead, rbac.PermSettingsWrite} {
		if has[denied] {
			t.Fatalf("operator 模板不应默认拥有 %s", denied)
		}
	}
	if has["roles:read"] || has["roles:write"] {
		t.Fatalf("operator 不应拥有角色配置权限：%v", operatorPerms)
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
	if roles, err := q.ListRoles(ctx); err != nil || len(roles) != 2 {
		t.Fatalf("seed duplicated roles: %d, %v", len(roles), err)
	}

	// 迁移只有一份基线：schema version 必须是 1，没有历史补丁可回放。
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != 1 {
		t.Fatalf("schema version = %d, want 1（唯一基线）", version)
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
		RoleID: roleIDByName(t, q, rbac.DefaultOperator), Actor: adminActor(),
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
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure)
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
