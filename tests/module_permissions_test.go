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

// 角色与权限、备份两个新权限模块：按只读/管理边界生效，且非超级管理员
// 配置角色时不能授出自己没有的权限点，也不能修改自己的角色。
func TestRolesModulePermissions(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	createUser := func(name string, roleID int64) (*http.Cookie, string) {
		u, err := q.CreateUser(ctx, store.CreateUserParams{
			Username: name, DisplayName: name, PasswordHash: "unused",
			Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
			t.Fatal(err)
		}
		return makeSession(t, db, cfg, name)
	}

	viewerRole := seedRole(t, db, "roles-viewer-role", []string{rbac.PermRolesRead})
	viewerCookie, viewerCSRF := createUser("rolesviewer", viewerRole)
	editorRole := seedRole(t, db, "roles-editor-role", []string{
		rbac.PermRolesRead, rbac.PermRolesWrite, rbac.PermUsersRead,
	})
	editorCookie, editorCSRF := createUser("roleseditor", editorRole)

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	// 只读：能看列表/详情，但没有新建入口，也不能写。
	list := request(h, http.MethodGet, "/admin/roles", nil, viewerCookie, "", false)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), `href="/admin/roles/new"`) {
		t.Fatalf("roles reader list status=%d body=%s", list.Code, list.Body.String())
	}
	adminRole := roleIDByName(t, q, rbac.SystemAdminCode)
	editorRoleID := roleIDByName(t, q, "roles-editor-role")
	detail := request(h, http.MethodGet, "/admin/roles/"+strconv.FormatInt(editorRoleID, 10), nil, viewerCookie, "", false)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), "不能修改角色") {
		t.Fatalf("roles reader detail status=%d body=%s", detail.Code, detail.Body.String())
	}
	if rec := request(h, http.MethodPost, "/admin/roles", strings.NewReader(url.Values{
		"_csrf": {viewerCSRF}, "name": {"越权角色"}, "level:users": {"read"},
	}.Encode()), viewerCookie, viewerCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("roles reader create = %d, want 403", rec.Code)
	}

	// 管理：可以创建权限子集内的角色，不能授出自己没有的权限点。
	if rec := request(h, http.MethodGet, "/admin/roles/new", nil, editorCookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("roles editor new = %d", rec.Code)
	}
	okForm := url.Values{
		"_csrf":       {editorCSRF},
		"name":        {"小角色"},
		"description": {"editor 创建"},
		"level:users": {"read"},
		"level:roles": {"read"},
	}
	if rec := request(h, http.MethodPost, "/admin/roles", strings.NewReader(okForm.Encode()), editorCookie, editorCSRF, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("roles editor create in scope = %d %s", rec.Code, rec.Body.String())
	}
	overForm := url.Values{
		"_csrf":          {editorCSRF},
		"name":           {"越权提权"},
		"level:settings": {"write"},
		"level:users":    {"read"},
	}
	if rec := request(h, http.MethodPost, "/admin/roles", strings.NewReader(overForm.Encode()), editorCookie, editorCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("roles editor create beyond scope = %d, want 403", rec.Code)
	}
	// 不能修改自己的角色，也不能修改内置超级管理员角色。
	selfForm := url.Values{"_csrf": {editorCSRF}, "description": {"自改"}, "level:roles": {"write"}}
	if rec := request(h, http.MethodPost, "/admin/roles/"+strconv.FormatInt(editorRoleID, 10),
		strings.NewReader(selfForm.Encode()), editorCookie, editorCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("roles editor update own role = %d, want 403", rec.Code)
	}
	adminForm := url.Values{"_csrf": {editorCSRF}, "description": {"改超管"}}
	if rec := request(h, http.MethodPost, "/admin/roles/"+strconv.FormatInt(adminRole, 10),
		strings.NewReader(adminForm.Encode()), editorCookie, editorCSRF, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("roles editor update system role = %d, want 400", rec.Code)
	}
}

func TestBackupModulePermissions(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	createUser := func(name string, roleID int64) (*http.Cookie, string) {
		u, err := q.CreateUser(ctx, store.CreateUserParams{
			Username: name, DisplayName: name, PasswordHash: "unused",
			Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
			t.Fatal(err)
		}
		return makeSession(t, db, cfg, name)
	}

	readerRole := seedRole(t, db, "backup-reader-role", []string{rbac.PermBackupRead})
	readerCookie, readerCSRF := createUser("backupreader", readerRole)
	writerRole := seedRole(t, db, "backup-writer-role", []string{rbac.PermBackupRead, rbac.PermBackupWrite})
	writerCookie, writerCSRF := createUser("backupwriter", writerRole)

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	// 只读：能看列表，无立即备份/删除按钮，不能创建或删除。
	page := request(h, http.MethodGet, "/admin/backups", nil, readerCookie, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("backup reader page = %d", page.Code)
	}
	body := page.Body.String()
	if strings.Contains(body, "立即备份") || strings.Contains(body, "/delete") {
		t.Fatal("backup reader page must not render create/delete actions")
	}
	if rec := request(h, http.MethodPost, "/admin/backups", strings.NewReader(url.Values{
		"_csrf": {readerCSRF}, "token": {"reader-token"},
	}.Encode()), readerCookie, readerCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("backup reader create = %d, want 403", rec.Code)
	}

	// 管理：页面出现立即备份；按钮直接位于页面操作区，不再包一层卡片。
	writerPage := request(h, http.MethodGet, "/admin/backups", nil, writerCookie, "", false)
	if writerPage.Code != http.StatusOK || !strings.Contains(writerPage.Body.String(), "立即备份") {
		t.Fatalf("backup writer page = %d body=%s", writerPage.Code, writerPage.Body.String())
	}
	create := request(h, http.MethodPost, "/admin/backups", strings.NewReader(url.Values{
		"_csrf": {writerCSRF}, "token": {"writer-token"},
	}.Encode()), writerCookie, writerCSRF, false)
	if create.Code != http.StatusSeeOther {
		t.Fatalf("backup writer create = %d body=%s", create.Code, create.Body.String())
	}
	jobID := strings.TrimPrefix(create.Header().Get("Location"), "/admin/backups?job=")
	deadline := time.Now().Add(20 * time.Second)
	for {
		state := request(h, http.MethodGet, "/admin/backups/state?job="+url.QueryEscape(jobID), nil, writerCookie, "", false)
		if state.Code != http.StatusOK {
			t.Fatalf("backup writer state = %d body=%s", state.Code, state.Body.String())
		}
		var snap jobs.Snapshot
		if err := json.Unmarshal(state.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if snap.Status == jobs.StatusSucceeded {
			break
		}
		if snap.Status == jobs.StatusFailed {
			t.Fatalf("backup writer job failed: %+v", snap.Errors)
		}
		if time.Now().After(deadline) {
			t.Fatal("backup writer job did not finish in 20s")
		}
		time.Sleep(50 * time.Millisecond)
	}

	list := request(h, http.MethodGet, "/admin/backups", nil, readerCookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("backup reader list = %d", list.Code)
	}
	name := backupName.FindString(list.Body.String())
	if name == "" || !strings.Contains(list.Body.String(), "/download") {
		t.Fatalf("backup reader list missing download entry: %s", list.Body.String())
	}
	if strings.Contains(list.Body.String(), "/delete") {
		t.Fatal("backup reader list must not render delete button")
	}
	if rec := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, readerCookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("backup reader download = %d", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/admin/backups/"+name+"/delete", strings.NewReader(url.Values{
		"_csrf": {readerCSRF},
	}.Encode()), readerCookie, readerCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("backup reader delete = %d, want 403", rec.Code)
	}
}
