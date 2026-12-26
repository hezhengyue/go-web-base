package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/jobs"
	"github.com/hezhengyue/go-web-base/platform/rbac"
)

// 角色与权限、系统备份属于最高信任级别：即使普通角色拥有其他模块的写权限，
// 也不能访问这两个模块；只有超级管理员可以查看、创建、下载和删除。
func TestRolesAndBackupAreAdminOnly(t *testing.T) {
	for _, m := range rbac.Modules() {
		if m.Key == "roles" || m.Key == "backup" {
			t.Fatalf("rbac catalog must not expose %q for assignment", m.Key)
		}
	}

	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	roleID := seedRole(t, db, "broad-ordinary-role", []string{
		rbac.PermUsersRead, rbac.PermUsersWrite,
		rbac.PermSettingsRead, rbac.PermSettingsWrite,
		rbac.PermTasksRead, rbac.PermTasksWrite,
	})
	u, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "ordinary1", DisplayName: "普通账号", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	ordinaryCookie, ordinaryCSRF := makeSession(t, db, cfg, "ordinary1")
	adminCookie, adminCSRF := makeSession(t, db, cfg, "admin")

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	adminRole := roleIDByName(t, q, rbac.SystemAdminCode)

	for _, path := range []string{
		"/admin/roles",
		"/admin/roles/new",
		"/admin/roles/" + strconv.FormatInt(adminRole, 10),
		"/admin/backups",
	} {
		if rec := request(h, http.MethodGet, path, nil, ordinaryCookie, "", false); rec.Code != http.StatusForbidden {
			t.Fatalf("ordinary GET %s = %d, want 403", path, rec.Code)
		}
	}
	if rec := request(h, http.MethodPost, "/admin/roles", strings.NewReader(url.Values{
		"_csrf": {ordinaryCSRF}, "name": {"越权角色"}, "level:users": {"write"},
	}.Encode()), ordinaryCookie, ordinaryCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary POST /admin/roles = %d, want 403", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/admin/backups", strings.NewReader(url.Values{
		"_csrf": {ordinaryCSRF}, "token": {"ordinary-token"},
	}.Encode()), ordinaryCookie, ordinaryCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary POST /admin/backups = %d, want 403", rec.Code)
	}

	// 超级管理员可以访问角色与备份；“立即备份”直接放在页面顶部公共工具栏，不再包卡片。
	roles := request(h, http.MethodGet, "/admin/roles", nil, adminCookie, "", false)
	if roles.Code != http.StatusOK || !strings.Contains(roles.Body.String(), "新建角色") {
		t.Fatalf("admin roles page = %d body=%s", roles.Code, roles.Body.String())
	}
	page := request(h, http.MethodGet, "/admin/backups", nil, adminCookie, "", false)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "data-ui-backup-toolbar") ||
		!strings.Contains(page.Body.String(), "ui-toolbar-left") || !strings.Contains(page.Body.String(), "立即备份") {
		t.Fatalf("admin backup page = %d body=%s", page.Code, page.Body.String())
	}
	create := request(h, http.MethodPost, "/admin/backups", strings.NewReader(url.Values{
		"_csrf": {adminCSRF}, "token": {"admin-token"},
	}.Encode()), adminCookie, adminCSRF, false)
	if create.Code != http.StatusSeeOther {
		t.Fatalf("admin create backup = %d body=%s", create.Code, create.Body.String())
	}
	jobID := strings.TrimPrefix(create.Header().Get("Location"), "/admin/backups?job=")
	deadline := time.Now().Add(20 * time.Second)
	for {
		state := request(h, http.MethodGet, "/admin/backups/state?job="+url.QueryEscape(jobID), nil, adminCookie, "", false)
		if state.Code != http.StatusOK {
			t.Fatalf("admin backup state = %d body=%s", state.Code, state.Body.String())
		}
		var snap jobs.Snapshot
		if err := json.Unmarshal(state.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if snap.Status == jobs.StatusSucceeded {
			break
		}
		if snap.Status == jobs.StatusFailed {
			t.Fatalf("admin backup job failed: %+v", snap.Errors)
		}
		if time.Now().After(deadline) {
			t.Fatal("admin backup job did not finish in 20s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	list := request(h, http.MethodGet, "/admin/backups", nil, adminCookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("admin list backups = %d", list.Code)
	}
	name := backupName.FindString(list.Body.String())
	if name == "" || !strings.Contains(list.Body.String(), "/delete") {
		t.Fatalf("admin list missing backup actions: %s", list.Body.String())
	}
	if rec := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, adminCookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("admin backup download = %d", rec.Code)
	}

	// 普通账号即使知道文件名，也不能下载、查询状态或删除备份。
	for _, path := range []string{
		"/admin/backups/state?job=" + url.QueryEscape(jobID),
		"/admin/backups/" + name + "/download",
	} {
		if rec := request(h, http.MethodGet, path, nil, ordinaryCookie, "", false); rec.Code != http.StatusForbidden {
			t.Fatalf("ordinary GET %s = %d, want 403", path, rec.Code)
		}
	}
	if rec := request(h, http.MethodPost, "/admin/backups/"+name+"/delete", strings.NewReader(url.Values{
		"_csrf": {ordinaryCSRF},
	}.Encode()), ordinaryCookie, ordinaryCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary delete backup = %d, want 403", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/admin/backups/batch", strings.NewReader(url.Values{
		"_csrf": {ordinaryCSRF}, "batch_action": {"delete"}, "names": {name},
	}.Encode()), ordinaryCookie, ordinaryCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary batch delete backup = %d, want 403", rec.Code)
	}
}
