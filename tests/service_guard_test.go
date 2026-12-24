package tests

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

// 服务层自身也必须校验 users:write：路由层挂了中间件不代表服务层安全，
// 以后新增的后台任务或 Handler 直接调服务层时不会自动继承这层保护。
func TestUserServiceRequiresUsersWrite(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	readOnly := actorWith(rbac.PermUsersRead) // 只有只读，没有 users:write
	target, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "bystander", DisplayName: "Bystander", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0,
		CreatedAt: 1, UpdatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	roleID := roleIDByName(t, q, testOperatorCode)

	cases := []struct {
		name string
		call func() error
	}{
		{"CreateUserTx", func() error {
			_, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
				Username: "sneaky", DisplayName: "Sneaky", Password: testPassword, Actor: readOnly,
			})
			return err
		}},
		{"UpdateProfileTx", func() error {
			return users.UpdateProfileTx(ctx, db, q, nil, target.ID, "Renamed", "", readOnly)
		}},
		{"SetStatusTx", func() error {
			return users.SetStatusTx(ctx, db, q, nil, target.ID, "disabled", readOnly)
		}},
		{"ResetPasswordTx", func() error {
			return users.ResetPasswordTx(ctx, db, q, nil, target.ID, "another-strong-password-456", true, readOnly)
		}},
		{"SetRoleTx", func() error {
			return users.SetRoleTx(ctx, db, q, nil, target.ID, roleID, readOnly)
		}},
	}
	for _, tc := range cases {
		if err := tc.call(); !errors.Is(err, users.ErrForbidden) {
			t.Fatalf("%s with read-only actor = %v, want ErrForbidden", tc.name, err)
		}
	}

	// 有 users:write 的普通管理员可以做同一批操作（目标不是超管、角色不越权）。
	writer := actorWith(rbac.PermUsersRead, rbac.PermUsersWrite)
	writerRole, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "只管用户", Permissions: []string{rbac.PermUsersRead, rbac.PermUsersWrite}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetStatusTx(ctx, db, q, nil, target.ID, "disabled", writer); err != nil {
		t.Fatalf("users:write 应允许停用普通账号：%v", err)
	}
	if err := users.SetRoleTx(ctx, db, q, nil, target.ID, writerRole, writer); err != nil {
		t.Fatalf("users:write 应允许分配普通角色：%v", err)
	}
}

// 管理员创建的新账号拿到的是临时密码：首次登录必须改密。
func TestCreatedUserMustChangePassword(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "fresh", DisplayName: "Fresh", Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := q.GetUserByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if u.MustChangePassword != 1 {
		t.Fatalf("must_change_password = %d, want 1", u.MustChangePassword)
	}
}

// 读页面同样受“不能操作超管账号”约束：普通管理员打不开超管的编辑/重置/角色页。
func TestProtectedTargetGetPagesReturn403(t *testing.T) {
	db, cfg, h, ids := rbacFixture(t)
	cookie, _ := makeSession(t, db, cfg, "hr1")

	adminPath := "/admin/users/" + strconv.FormatInt(ids["admin"], 10)
	for _, path := range []string{adminPath + "/edit", adminPath + "/roles", adminPath + "/password"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s = %d, want 403", path, rec.Code)
		}
	}

	// 普通账号自己的页面仍然可以打开。
	opsPath := "/admin/users/" + strconv.FormatInt(ids["ops"], 10)
	for _, path := range []string{opsPath + "/edit", opsPath + "/roles", opsPath + "/password"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (body=%s)", path, rec.Code, truncate(rec.Body.String(), 120))
		}
	}
}

// 角色名称唯一性在数据库层也必须是“忽略大小写”，否则并发创建能绕过应用层预检。
func TestRoleNameUniqueIgnoresCase(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "Ops", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); err != nil {
		t.Fatalf("create Ops: %v", err)
	}
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "ops", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); !errors.Is(err, users.ErrDuplicateRoleName) {
		t.Fatalf("create lowercase ops = %v, want ErrDuplicateRoleName", err)
	}

	// 绕过服务层直接插库也必须被唯一索引拦住。
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "Å", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); err != nil {
		t.Fatalf("create Å: %v", err)
	}
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "å", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); !errors.Is(err, users.ErrDuplicateRoleName) {
		t.Fatalf("create lowercase å = %v, want ErrDuplicateRoleName", err)
	}

	// strings.EqualFold 认为 Σ / σ / ς 相等；name_key 必须使用同一套 Unicode
	// 简单折叠，而不能只做 ToLower（它不会把 ς 变成 σ）。
	if rbac.RoleNameKey("Σ") != rbac.RoleNameKey("ς") {
		t.Fatalf("RoleNameKey(Σ)=%q RoleNameKey(ς)=%q, want equal", rbac.RoleNameKey("Σ"), rbac.RoleNameKey("ς"))
	}
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "Σ", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); err != nil {
		t.Fatalf("create Σ: %v", err)
	}
	if _, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "ς", Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
	}); !errors.Is(err, users.ErrDuplicateRoleName) {
		t.Fatalf("create final sigma ς = %v, want ErrDuplicateRoleName", err)
	}

	// 绕过服务层直接插库也必须被 name_key 唯一索引拦住；SQLite 的 NOCASE
	// 既不覆盖 Å，也不能只靠它保证并发唯一。
	_, err := db.ExecContext(ctx,
		`INSERT INTO roles (code, name, name_key, description) VALUES ('raw_unicode', 'Å', ?, '')`,
		rbac.RoleNameKey("Å"))
	if err == nil {
		t.Fatal("database accepted a Unicode case-variant duplicate role name")
	}

	_, err = db.ExecContext(ctx,
		`INSERT INTO roles (code, name, name_key, description) VALUES ('raw_case', 'OPS', ?, '')`,
		rbac.RoleNameKey("OPS"))
	if err == nil {
		t.Fatal("database accepted a case-variant duplicate role name")
	}
}

// 并发创建 Unicode 大小写变体时，只能有一个成功；另一个必须被 name_key
// 唯一索引挡住，而不是靠事务外的预检碰运气。
func TestRoleNameUniqueConcurrent(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	names := []string{"Å", "å"}
	start := make(chan struct{})
	errs := make(chan error, len(names))
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			<-start
			_, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
				Name: name, Permissions: []string{rbac.PermUsersRead}, Actor: adminActor(),
			})
			errs <- err
		}(name)
	}
	close(start)
	wg.Wait()
	close(errs)

	success := 0
	for err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, users.ErrDuplicateRoleName):
		default:
			t.Fatalf("concurrent create = %v, want nil or ErrDuplicateRoleName", err)
		}
	}
	if success != 1 {
		t.Fatalf("concurrent Unicode role creates succeeded %d times, want exactly 1", success)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
