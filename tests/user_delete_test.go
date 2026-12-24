package tests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

// 删除普通账号：账号行消失，sessions 一并级联删除，审计留有快照。
func TestDeleteUserCascadesSessionsAndAudits(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	victim, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "temp01", DisplayName: "临时账号", Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatalf("create victim: %v", err)
	}
	// 直接插一条会话，验证删除时会被外键级联清掉。
	if err := q.CreateSession(ctx, store.CreateSessionParams{
		TokenHash: "hash-temp01", UserID: victim, CsrfToken: "csrf-temp01",
		ExpiresAt: 1, CreatedAt: 1, LastSeenAt: 1,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	if err := users.DeleteUserTx(ctx, db, q, nil, victim, actorWith(rbac.PermUsersRead, rbac.PermUsersWrite)); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	var remaining int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, victim).Scan(&remaining); err != nil {
		t.Fatalf("count victim: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("victim rows = %d, want 0", remaining)
	}
	var sessions int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, victim).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 0 {
		t.Fatalf("sessions left = %d, want 0", sessions)
	}
	var auditRows int64
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'users' AND action = 'delete' AND target_id = ?`, fmt.Sprint(victim)).
		Scan(&auditRows); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditRows != 1 {
		t.Fatalf("audit delete rows = %d, want 1", auditRows)
	}
	var detail string
	if err := db.QueryRowContext(ctx,
		`SELECT detail FROM audit_logs WHERE module = 'users' AND action = 'delete' AND target_id = ?`, fmt.Sprint(victim)).
		Scan(&detail); err != nil {
		t.Fatalf("read audit detail: %v", err)
	}
	if !strings.Contains(detail, `"role_name"`) || strings.Contains(detail, `"role_code"`) {
		t.Fatalf("delete audit detail = %s, want role_name and no internal role_code", detail)
	}
}

// 删除按钮必须真的走到路由：users.Handler 注册了 delete，app.go 的路由表
// 也要挂上，否则列表页点击就是 404。这条测试专门守 HTTP 层。
func TestDeleteUserHTTPRoute(t *testing.T) {
	db, cfg := newDB(t)
	q := store.New(db)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)

	victim, err := users.CreateUserTx(context.Background(), db, q, nil, users.CreateUserInput{
		Username: "http-delete", DisplayName: "HTTP 删除", Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatalf("create victim: %v", err)
	}

	path := "/admin/users/" + strconv.FormatInt(victim, 10) + "/delete"
	rec := request(h, http.MethodPost, path, nil, cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s = %d, want 303: %s", path, rec.Code, rec.Body.String())
	}
	if _, err := q.GetUserByID(context.Background(), victim); err == nil {
		t.Fatal("victim still exists after HTTP delete")
	}
}

// 内置超级管理员账号不可删除，即使操作者本身是超级管理员。
func TestDeleteUserRefusesAdminAccount(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	err := users.DeleteUserTx(ctx, db, q, nil, adminID(t, db), adminActor())
	if !errors.Is(err, users.ErrDeleteAdmin) {
		t.Fatalf("delete admin = %v, want ErrDeleteAdmin", err)
	}
	if _, err := q.GetUserByUsername(ctx, "admin"); err != nil {
		t.Fatalf("admin should survive: %v", err)
	}
}

// 不能删除当前登录的账号。
func TestDeleteUserRefusesSelf(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	self := adminID(t, db)
	actor := users.Actor{ID: self, Name: "admin", Role: rbac.SystemAdminCode, Permissions: rbac.Codes()}
	err := users.DeleteUserTx(ctx, db, q, nil, self, actor)
	if !errors.Is(err, users.ErrInvalidInput) {
		t.Fatalf("delete self = %v, want ErrInvalidInput", err)
	}
}

// 只有 users:read 的操作者不能删号；普通管理员也不能删超管账号。
func TestDeleteUserGuard(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	victim, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "temp02", DisplayName: "临时账号2", Password: testPassword, Actor: adminActor(),
	})
	if err != nil {
		t.Fatalf("create victim: %v", err)
	}
	if err := users.DeleteUserTx(ctx, db, q, nil, victim, actorWith(rbac.PermUsersRead)); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("read-only delete = %v, want ErrForbidden", err)
	}
	if err := users.DeleteUserTx(ctx, db, q, nil, adminID(t, db), actorWith(rbac.PermUsersRead, rbac.PermUsersWrite)); !errors.Is(err, users.ErrForbidden) {
		t.Fatalf("non-admin deleting admin = %v, want ErrForbidden", err)
	}
	if _, err := q.GetUserByID(ctx, victim); err != nil {
		t.Fatalf("victim should still exist: %v", err)
	}
}
