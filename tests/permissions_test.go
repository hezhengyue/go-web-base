package tests

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

// 登录后的落地页是个人中心；任何已登录用户都能进，但看不到系统管理入口。
func TestNoRoleUserHasNoAdminArea(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	if _, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "plain1", DisplayName: "普通用户", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "plain1")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/admin/users", "/admin/roles", "/admin/audit", "/admin/settings"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("no-role GET %s = %d, want 403", path, rec.Code)
		}
	}

	account := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if account.Code != http.StatusOK {
		t.Fatalf("no-role GET /account = %d, want 200", account.Code)
	}
	body := account.Body.String()
	for _, forbidden := range []string{"用户管理", "角色与权限", "审计日志"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("no-role account still exposes %q", forbidden)
		}
	}
	for _, want := range []string{"个人中心", "最近登录"} {
		if !strings.Contains(body, want) {
			t.Fatalf("account page lost %q", want)
		}
	}
	if strings.Contains(body, "工作台") {
		t.Fatal("工作台 entry should be gone")
	}
}

// 最近登录取当前用户名下的成功与失败记录，按时间倒序展示。
func TestAccountShowsRecentLogins(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	now := time.Now().Unix()
	mustExec(t, db, `INSERT INTO audit_logs (event_type, module, action, outcome, actor_name, ip, user_agent, created_at)
		VALUES ('authentication', 'auth', 'login', 'failure', 'admin', '10.0.0.10', 'curl/8', ?)`, now-60)
	mustExec(t, db, `INSERT INTO audit_logs (event_type, module, action, outcome, actor_name, ip, user_agent, created_at)
		VALUES ('authentication', 'auth', 'login', 'success', 'admin', '10.0.0.9', 'Mozilla/5.0', ?)`, now)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rec := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	body := rec.Body.String()
	for _, want := range []string{"最近登录", "10.0.0.9", "10.0.0.10", "成功", "失败", "Mozilla/5.0"} {
		if !strings.Contains(body, want) {
			t.Fatalf("account page lost login detail %q", want)
		}
	}
}

// 自定义只读角色：能看三个系统管理页，但任何写操作都必须被 403 拦下。
// 这验证「只读」由权限点组合表达，而不是靠某个写死的角色代码。
func TestReadOnlyRoleCanLookButNotWrite(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	roleID, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "只读审计", Description: "查看系统管理，不能修改",
		Permissions: []string{"users:read", "audit:read", "settings:read"}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	u, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "readonly1", DisplayName: "只读审计", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "readonly1")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/admin/users", "/admin/audit", "/admin/settings"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("readonly GET %s = %d, want 200", path, rec.Code)
		}
	}
	// 角色与权限只归超级管理员，只读账号连页面都进不去。
	if rec := request(h, http.MethodGet, "/admin/roles", nil, cookie, "", false); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly GET /admin/roles = %d, want 403", rec.Code)
	}
	// 直接打写接口，不依赖页面是否渲染按钮。
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/admin/users/1/status", "next_status=disabled"},
		{http.MethodPost, "/admin/settings", "site_name=x"},
	} {
		rec := request(h, tc.method, tc.path, strings.NewReader(tc.body), cookie, csrf, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("readonly %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}

// 只读用户列表：页面正常渲染，但不出现任何批量勾选控件。
// 验证「隐藏复选框」是真实 HTML 行为，而不是只校验权限接口返回 200。
func TestReadOnlyUserListHidesBatchControls(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	roleID, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "只读用户", Description: "只能看用户列表",
		Permissions: []string{"users:read"}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	u, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "readonly2", DisplayName: "只读用户", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "readonly2")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	rec := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("readonly GET /admin/users = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "ui-check-col") {
		t.Errorf("readonly user list must not render checkbox columns")
	}
	if strings.Contains(body, "users-batch") {
		t.Errorf("readonly user list must not render batch select controls")
	}
	if !strings.Contains(body, "readonly2") {
		t.Errorf("readonly user list should still render the user rows")
	}
}

// users:write 能管用户，但不能碰超级管理员账号，也不能授出自己没有的角色。
func TestUserWriteScopeIsBounded(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	// HR 只有用户模块的读写。
	roleID, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "HR", Permissions: []string{"users:read", "users:write"}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 一个权限超出 HR 的角色，用来验证「不能分配超出自己有效权限的角色」。
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "系统运维", Permissions: []string{"users:read", "settings:write"}, Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	hr, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "hr1", DisplayName: "HR", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: hr.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "hr1")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	list := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), "新建用户") {
		t.Fatalf("hr GET /admin/users = %d", list.Code)
	}
	admin := adminID(t, db)
	adminPath := strconv.FormatInt(admin, 10)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/admin/users/" + adminPath + "/status", "next_status=disabled"},
		{http.MethodPost, "/admin/users/" + adminPath + "/password", "password=" + testPassword},
		{http.MethodPost, "/admin/users/" + adminPath + "/roles", "role_id=" + strconv.FormatInt(roleIDByName(t, q, "HR"), 10)},
	} {
		rec := request(h, tc.method, tc.path, strings.NewReader(tc.body), cookie, csrf, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("hr %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
	// 先造一个普通目标账号：普通管理员不能改自己的角色，但可以改别人的。
	target, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "target1", DisplayName: "Target", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	targetPath := "/admin/users/" + strconv.FormatInt(target.ID, 10) + "/roles"
	// 不能把超出自己权限范围的角色分配给别人，也不能分配 admin。
	for _, name := range []string{rbac.SystemAdminCode, "系统运维"} {
		rec := request(h, http.MethodPost, targetPath,
			strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, name), 10)}}.Encode()), cookie, csrf, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("hr assign %s = %d, want 403", name, rec.Code)
		}
	}
	// 普通用户不能修改自己的角色，即使目标角色不高于自己。
	self := strconv.FormatInt(hr.ID, 10)
	if rec := request(h, http.MethodPost, "/admin/users/"+self+"/roles",
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, "HR"), 10)}}.Encode()), cookie, csrf, false); rec.Code != http.StatusForbidden {
		t.Fatalf("hr changed own role = %d, want 403", rec.Code)
	}
	// 正常范围内的分配仍然可用。
	if rec := request(h, http.MethodPost, targetPath,
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, "HR"), 10)}}.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("hr assign in-scope role = %d %s", rec.Code, rec.Body.String())
	}
}

// 角色的完整生命周期：新建 → 授权 → 立即生效 → 改权限 → 立即失效 → 删除。
func TestRoleLifecycleAndLivePermissions(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	create := url.Values{
		"name":        {"资产管理员"},
		"description": {"管理资产台账"},
		"level:users": {"read"},
		"level:audit": {"read"},
	}
	rec := request(h, http.MethodPost, "/admin/roles", strings.NewReader(create.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/roles" {
		t.Fatalf("create role = %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	role, err := q.GetRoleByID(ctx, roleIDByName(t, q, "资产管理员"))
	if err != nil {
		t.Fatalf("role not created: %v", err)
	}
	perms, err := q.ListRolePermissions(ctx, role.ID)
	if err != nil || len(perms) != 2 {
		t.Fatalf("role perms = %v %v", perms, err)
	}

	// 绑定账号后，权限立即生效（会话每次请求都从库里取）。
	now := time.Now().Unix()
	staff, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "asset1", DisplayName: "资产管理员", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: staff.ID, RoleID: role.ID}); err != nil {
		t.Fatal(err)
	}
	staffCookie, _ := makeSession(t, db, cfg, "asset1")
	if got := request(h, http.MethodGet, "/admin/audit", nil, staffCookie, "", false); got.Code != http.StatusOK {
		t.Fatalf("audit with fresh grant = %d", got.Code)
	}

	// 收回 audit:read，同一个会话立刻失去入口。
	update := url.Values{
		"name":           {"资产管理员"},
		"description":    {"只管设置"},
		"level:users":    {"none"},
		"level:audit":    {"none"},
		"level:settings": {"read"},
	}
	path := "/admin/roles/" + strconv.FormatInt(role.ID, 10)
	if got := request(h, http.MethodPost, path, strings.NewReader(update.Encode()), cookie, csrf, false); got.Code != http.StatusSeeOther {
		t.Fatalf("update role = %d %s", got.Code, got.Body.String())
	}
	if got := request(h, http.MethodGet, "/admin/audit", nil, staffCookie, "", false); got.Code != http.StatusForbidden {
		t.Fatalf("audit after revoke = %d, want 403", got.Code)
	}

	// 非法级别值不允许写库（例如把只读模块提到管理，或提交未知级别）。
	bad := url.Values{"name": {"资产管理员"}, "level:users": {"root"}}
	if got := request(h, http.MethodPost, path, strings.NewReader(bad.Encode()), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("illegal level = %d, want 422", got.Code)
	}
	badReadOnly := url.Values{"name": {"资产管理员"}, "level:audit": {"write"}}
	if got := request(h, http.MethodPost, path, strings.NewReader(badReadOnly.Encode()), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("manage on read-only module = %d, want 422", got.Code)
	}

	// 名称创建后不可修改：即使表单里塞了新名字也不会生效。
	rename := url.Values{
		"name":           {"资产总管"},
		"description":    {"只管设置"},
		"level:settings": {"read"},
	}
	if got := request(h, http.MethodPost, path, strings.NewReader(rename.Encode()), cookie, csrf, false); got.Code != http.StatusSeeOther {
		t.Fatalf("rename attempt = %d %s", got.Code, got.Body.String())
	}
	if roleNow, err := q.GetRoleByID(ctx, role.ID); err != nil || roleNow.Name != "资产管理员" {
		t.Fatalf("role name changed: %v %v", roleNow.Name, err)
	}

	// 重名角色不允许创建，库里保持一条。
	dup := url.Values{"name": {"资产管理员"}, "level:audit": {"read"}}
	if got := request(h, http.MethodPost, "/admin/roles", strings.NewReader(dup.Encode()), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("duplicate name = %d, want 422", got.Code)
	}

	// 仍被账号使用时不允许删除。
	if got := request(h, http.MethodPost, path+"/delete", strings.NewReader(""), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("delete role in use = %d, want 422", got.Code)
	}
	if err := q.DeleteUserRoles(ctx, staff.ID); err != nil {
		t.Fatal(err)
	}
	if got := request(h, http.MethodPost, path+"/delete", strings.NewReader(""), cookie, csrf, false); got.Code != http.StatusSeeOther {
		t.Fatalf("delete role = %d %s", got.Code, got.Body.String())
	}
	if remaining, err := q.ListRoles(ctx); err != nil {
		t.Fatal(err)
	} else {
		for _, r := range remaining {
			if r.Name == "资产管理员" {
				t.Fatal("role still exists after delete")
			}
		}
	}

	// 三次操作都要留审计。
	for _, action := range []string{"create", "update", "delete"} {
		var n int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM audit_logs WHERE module = 'roles' AND action = ? AND actor_name = 'admin'`,
			action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("missing audit row for roles/%s", action)
		}
	}
}

// 超级管理员角色受保护：既不能改，也不能删。
func TestSystemRoleProtected(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	adminRole, err := q.GetRoleByCode(ctx, rbac.SystemAdminCode)
	if err != nil {
		t.Fatal(err)
	}
	path := "/admin/roles/" + strconv.FormatInt(adminRole.ID, 10)

	strip := url.Values{"name": {"超级管理员"}, "permissions": {""}}
	if got := request(h, http.MethodPost, path, strings.NewReader(strip.Encode()), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("strip admin perms = %d, want 422", got.Code)
	}
	perms, err := q.ListRolePermissions(ctx, adminRole.ID)
	if err != nil || len(perms) != len(rbac.Codes()) {
		t.Fatalf("admin perms changed: %v %v", perms, err)
	}
	if got := request(h, http.MethodPost, path+"/delete", strings.NewReader(""), cookie, csrf, false); got.Code != http.StatusBadRequest {
		t.Fatalf("delete admin role = %d, want 422", got.Code)
	}
	if _, err := q.GetRoleByCode(ctx, rbac.SystemAdminCode); err != nil {
		t.Fatalf("admin role disappeared: %v", err)
	}
}
