package tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
)

// 超级管理员详情页要显示“代码里注册的全部权限”，而不是库里那几条旧记录，
// 否则新增模块后界面会误导成「无权限」。
func TestSystemRoleDetailShowsAllRegisteredPermissions(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(db)
	adminID := roleIDByName(t, q, "admin")

	rec := request(h, http.MethodGet, "/admin/roles/"+fmt.Sprint(adminID), nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("role detail = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, m := range rbac.Modules() {
		want := "write"
		if !rbac.HasManage(m) {
			want = "read"
		}
		needle := `name="level:` + m.Key + `" value="` + want + `" checked`
		if !strings.Contains(body, needle) {
			t.Fatalf("module %s not shown as %s in admin role detail", m.Key, want)
		}
	}
}
