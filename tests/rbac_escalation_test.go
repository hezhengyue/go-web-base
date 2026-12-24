package tests

// 简化 RBAC 的越权回归。规则分两层：
//
//   - 路由层：users:read / users:write 管用户；角色与权限配置只允许超级管理员。
//   - 服务层：不能操作超级管理员账号；不能分配高于自己有效权限的角色；
//     不能改自己的角色；admin 角色不可改不可删；最后一个管理员受保护。
//
// 这里逐条锁住，避免以后重构时把某一层删掉。

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
	"github.com/your-org/go-web-base/internal/web/labels"
)

// seedRole 用管理员身份建一个角色（权限点已按目录校验）。
func seedRole(t *testing.T, db *sql.DB, code string, perms []string) int64 {
	t.Helper()
	id, err := users.CreateRoleTx(context.Background(), db, store.New(db), nil, users.RoleInput{
		Name: code, Permissions: perms, Actor: adminActor(),
	})
	if err != nil {
		t.Fatalf("seed role %s: %v", code, err)
	}
	return id
}

// seedUser 直接建号并绑定角色，返回账号 ID。
func seedUser(t *testing.T, db *sql.DB, username string, roleID int64) int64 {
	t.Helper()
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()
	u, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: username, DisplayName: username, PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("seed user %s: %v", username, err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
		t.Fatalf("assign role to %s: %v", username, err)
	}
	return u.ID
}

// rbacFixture：
//   - hr1：users:read + users:write（业务管理员）
//   - ops1：users:read（只读用户，作为被分配角色的普通目标）
func rbacFixture(t *testing.T) (db *sql.DB, cfg config.Config, h http.Handler, ids map[string]int64) {
	t.Helper()
	db, cfg = newDB(t)
	ids = map[string]int64{}
	ids["hr"] = seedUser(t, db, "hr1", seedRole(t, db, "hr", []string{
		rbac.PermUsersRead, rbac.PermUsersWrite,
	}))
	ids["ops"] = seedUser(t, db, "ops1", seedRole(t, db, "ops", []string{
		rbac.PermUsersRead,
	}))
	ids["admin"] = adminID(t, db)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	return db, cfg, h, ids
}

// 建号时夹带 admin 角色必须被拒，且不留下半成品账号。
func TestCreateUserCannotAssignAdminRole(t *testing.T) {
	db, cfg, h, _ := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")
	q := store.New(db)

	form := url.Values{
		"username": {"smuggled"}, "display_name": {"Smuggled"},
		"password": {testPassword},
		"role_id":  {strconv.FormatInt(roleIDByName(t, q, rbac.SystemAdminCode), 10)},
	}
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create user with admin role = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	if _, err := q.GetUserByUsername(ctx, "smuggled"); err == nil {
		t.Fatal("user was created despite the rejected role assignment")
	}

	// 不带角色时，同一个账号可以正常建号。
	form.Del("role_id")
	if rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("create user without role = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	u, err := q.GetUserByUsername(ctx, "smuggled")
	if err != nil {
		t.Fatalf("plain user not created: %v", err)
	}
	if got := roleNameOf(t, q, u.ID); got != "" {
		t.Fatalf("new user got role %q without asking for one", got)
	}
}

// 业务管理员不能给别人分配 admin 角色。
func TestUserWriteCannotAssignAdminRole(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")

	path := "/admin/users/" + strconv.FormatInt(ids["ops"], 10) + "/roles"
	q := store.New(db)
	rec := request(h, http.MethodPost, path,
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, rbac.SystemAdminCode), 10)}}.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("assign admin = %d, want 403", rec.Code)
	}
	if got := roleNameOf(t, q, ids["ops"]); got != "ops" {
		t.Fatalf("target role changed unexpectedly: %q", got)
	}
}

// 不能把超出自己有效权限的角色分配给别人。
func TestUserWriteCannotAssignRoleBeyondScope(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")
	// sysops 带 settings:write，hr 没有系统设置权限。
	seedRole(t, db, "sysops", []string{rbac.PermUsersRead, rbac.PermSettingsWrite})

	path := "/admin/users/" + strconv.FormatInt(ids["ops"], 10) + "/roles"
	rec := request(h, http.MethodPost, path,
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, store.New(db), "sysops"), 10)}}.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("assign out-of-scope role = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

// 普通用户不能修改自己的角色。
func TestNonAdminCannotChangeOwnRole(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")

	path := "/admin/users/" + strconv.FormatInt(ids["hr"], 10) + "/roles"
	q := store.New(db)
	rec := request(h, http.MethodPost, path,
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, "ops"), 10)}}.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("change own role = %d, want 403", rec.Code)
	}
	if got := roleNameOf(t, q, ids["hr"]); got != "hr" {
		t.Fatalf("own role changed: %q", got)
	}
}

// 角色与权限配置只允许超级管理员：普通业务管理员连页面都进不去，
// 服务层也拒绝其建/改/删角色。
func TestRoleConfigIsAdminOnly(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")
	adminRole, err := store.New(db).GetRoleByCode(context.Background(), rbac.SystemAdminCode)
	if err != nil {
		t.Fatal(err)
	}
	rolePath := "/admin/roles/" + strconv.FormatInt(adminRole.ID, 10)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/roles", ""},
		{http.MethodGet, "/admin/roles/new", ""},
		{http.MethodGet, rolePath, ""},
		{http.MethodPost, "/admin/roles", "code=x1&name=x1"},
		{http.MethodPost, rolePath, "name=x1"},
		{http.MethodPost, rolePath + "/delete", ""},
	} {
		rec := request(h, tc.method, tc.path, strings.NewReader(tc.body), cookie, csrf, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// 服务层再兜一层：即使有人绕过路由直接调用，也不能建角色。
	hrActor := users.Actor{ID: ids["hr"], Name: "hr1", Role: "hr",
		Permissions: []string{rbac.PermUsersRead, rbac.PermUsersWrite}}
	if _, err := users.CreateRoleTx(context.Background(), db, store.New(db), nil, users.RoleInput{
		Name: "提权角色", Permissions: []string{rbac.PermSettingsWrite}, Actor: hrActor,
	}); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("non-admin CreateRoleTx = %v, want ErrForbidden", err)
	}
}

// 业务管理员不能重置、停用、改资料或改角色于超级管理员账号。
func TestNonAdminCannotTouchAdminAccount(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")
	admin := strconv.FormatInt(ids["admin"], 10)
	before, err := store.New(db).GetUserByID(context.Background(), ids["admin"])
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct{ path, body string }{
		{"/admin/users/" + admin + "/password", url.Values{"password": {"Hijack-password-123"}}.Encode()},
		{"/admin/users/" + admin + "/status", url.Values{"next_status": {"disabled"}}.Encode()},
		{"/admin/users/" + admin + "/edit", url.Values{"display_name": {"Hijacked"}}.Encode()},
		{"/admin/users/" + admin + "/roles", url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, store.New(db), "hr"), 10)}}.Encode()},
	}
	for _, tc := range cases {
		rec := request(h, http.MethodPost, tc.path, strings.NewReader(tc.body), cookie, csrf, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s = %d, want 403: %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	u, err := store.New(db).GetUserByID(context.Background(), ids["admin"])
	if err != nil {
		t.Fatal(err)
	}
	if !security.VerifyPassword(u.PasswordHash, testPassword) {
		t.Fatal("admin password was changed by a non-admin operator")
	}
	if u.Status != "active" || u.DisplayName != before.DisplayName {
		t.Fatalf("admin account was modified: %+v", u)
	}
}

// 超级管理员角色不可改、不可删；最后一个管理员不能被停用或降级；
// 同时验证管理员能用三态表单正常调整其它角色。
func TestAdminRoleAndLastAdminProtected(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	ctx := context.Background()
	q := store.New(db)

	adminRole, err := q.GetRoleByCode(ctx, rbac.SystemAdminCode)
	if err != nil {
		t.Fatal(err)
	}
	rolePath := "/admin/roles/" + strconv.FormatInt(adminRole.ID, 10)
	if rec := request(h, http.MethodPost, rolePath,
		strings.NewReader(url.Values{"name": {"超级管理员"}, "level:users": {"none"}}.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("edit admin role = %d, want 422", rec.Code)
	}
	if rec := request(h, http.MethodPost, rolePath+"/delete",
		strings.NewReader(""), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete admin role = %d, want 422", rec.Code)
	}

	admin := strconv.FormatInt(ids["admin"], 10)
	if rec := request(h, http.MethodPost, "/admin/users/"+admin+"/status",
		strings.NewReader(url.Values{"next_status": {"disabled"}}.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("disable last admin = %d, want 422", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/admin/users/"+admin+"/roles",
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, "hr"), 10)}}.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("demote last admin = %d, want 422", rec.Code)
	}
	u, err := q.GetUserByID(ctx, ids["admin"])
	if err != nil {
		t.Fatal(err)
	}
	if u.Status != "active" {
		t.Fatalf("last admin was disabled: %q", u.Status)
	}
	if got := roleNameOf(t, q, ids["admin"]); got != "超级管理员" {
		t.Fatalf("last admin lost its role: %q", got)
	}

	// 三态表单：把 ops 从「只读」调成「管理用户」应成功并落库。
	opsRole, err := q.GetRoleByID(ctx, roleIDByName(t, q, "ops"))
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"description": {"升级为管理"},
		"level:users": {"write"},
		"level:audit": {"read"},
	}
	if rec := request(h, http.MethodPost, "/admin/roles/"+strconv.FormatInt(opsRole.ID, 10),
		strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("update ops role = %d %s", rec.Code, rec.Body.String())
	}
	perms, err := q.ListRolePermissions(ctx, opsRole.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(perms))
	for _, p := range perms {
		got = append(got, p.Permission)
	}
	if !rbac.Allows(got, rbac.PermUsersWrite) || !rbac.Allows(got, rbac.PermUsersRead) {
		t.Fatalf("users 管理级别未生效：%v", got)
	}
}

// 第二次分配角色是覆盖而不是追加，保证"一个用户一个角色"。
func TestUserRoleIsSingleAndUpserted(t *testing.T) {
	db, _, _, ids := rbacFixture(t)
	ctx := context.Background()
	q := store.New(db)
	for _, name := range []string{"业务管理员", "ops"} {
		if err := users.SetRoleTx(ctx, db, q, nil, ids["ops"], roleIDByName(t, q, name), adminActor()); err != nil {
			t.Fatalf("set role %s: %v", name, err)
		}
	}
	if got := roleNameOf(t, q, ids["ops"]); got != "ops" {
		t.Fatalf("role was appended instead of replaced: %q", got)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_roles WHERE user_id = ?`, ids["ops"]).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("user_roles rows = %d, want 1", n)
	}
}

// 角色变更审计要记录修改前后的角色名称（内部代码对用户不可见）。
func TestRoleChangeAuditKeepsBeforeAndAfter(t *testing.T) {
	db, _, _, ids := rbacFixture(t)
	ctx := context.Background()
	q := store.New(db)

	if err := users.SetRoleTx(ctx, db, q, nil, ids["hr"], roleIDByName(t, q, "ops"), adminActor()); err != nil {
		t.Fatalf("set role: %v", err)
	}
	var action, detail string
	if err := db.QueryRowContext(ctx,
		`SELECT action, detail FROM audit_logs WHERE module = 'users' AND action = 'assign_role' ORDER BY id DESC LIMIT 1`).Scan(&action, &detail); err != nil {
		t.Fatal(err)
	}
	if action != "assign_role" {
		t.Fatalf("audit action = %q, want assign_role", action)
	}
	if labels.Action(action) != "分配角色" {
		t.Fatalf("audit action not translated: %q", labels.Action(action))
	}
	for _, want := range []string{"previous_role", "new_role", "hr", "ops"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("audit detail %q missing %q", detail, want)
		}
	}
}

// 普通用户改资料：users:write 可以改普通账号，但动不了管理员账号。
func TestUpdateProfileRespectsPrivilegeBoundary(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, csrf := makeSession(t, db, cfg, "hr1")

	ok := url.Values{"display_name": {"HR Renamed"}}
	if rec := request(h, http.MethodPost, "/admin/users/"+strconv.FormatInt(ids["hr"], 10)+"/edit",
		strings.NewReader(ok.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("rename plain user = %d: %s", rec.Code, rec.Body.String())
	}

	bad := url.Values{"display_name": {"Hijacked"}}
	if rec := request(h, http.MethodPost, "/admin/users/"+strconv.FormatInt(ids["admin"], 10)+"/edit",
		strings.NewReader(bad.Encode()), cookie, csrf, false); rec.Code != http.StatusForbidden {
		t.Fatalf("rename admin = %d, want 403", rec.Code)
	}
}
