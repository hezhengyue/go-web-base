package tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/rbac"
)

// 阶段 4：验证 Base 真实业务页面使用公共 UI 组件，避免后续修改退回手写结构。
func TestRolePagesUseStandardUIComponents(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	const roleName = "界面测试角色"
	mustExec(t, db, `INSERT INTO roles (code, name, name_key, description) VALUES ('ui_role', ?, ?, '用于页面结构断言')`,
		roleName, rbac.RoleNameKey(roleName))
	var roleID int64
	if err := db.QueryRow(`SELECT id FROM roles WHERE code = 'ui_role'`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO role_permissions (role_id, permission) VALUES (?, ?)`, roleID, rbac.PermUsersRead)

	list := request(h, http.MethodGet, "/admin/roles", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("role list = %d", list.Code)
	}
	body := list.Body.String()
	for _, want := range []string{
		`class="ui-toolbar"`, `class="ui-toolbar-left"`, `>新建角色</a>`, `>去用户管理分配角色</a>`,
		`class="ui-card ui-list-card"`, `data-ui-table="roles"`, `id="roles"`, `data-ui-row`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("role list missing %q", want)
		}
	}
	if strings.Contains(body, `<div class="actions">`) {
		t.Error("role list should not wrap toolbar actions in legacy .actions")
	}

	newPage := request(h, http.MethodGet, "/admin/roles/new", nil, cookie, "", false)
	if newPage.Code != http.StatusOK {
		t.Fatalf("role new = %d", newPage.Code)
	}
	body = newPage.Body.String()
	for _, want := range []string{
		`class="page-mid"`, `id="role-form"`, `class="ui-form-layout"`, `name="_csrf"`, `id="form-errors"`,
		`class="ui-form-section"`, `class="ui-form-grid"`, `class="field ui-field"`,
		`for="name"`, `for="description"`, `id="name"`, `id="description"`,
		`id="role-permissions"`, `data-ui-table="role-permissions"`, `data-ui-row`,
		`class="ui-form-footer"`, `form="role-form"`, `>创建角色</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("role new missing %q", want)
		}
	}
	if strings.Contains(body, `class="narrow"`) {
		t.Error("role new should use .page-mid, not legacy .narrow")
	}
	if strings.Count(body, `class="ui-form-section"`) != 2 {
		t.Errorf("role new form sections = %d, want 2", strings.Count(body, `class="ui-form-section"`))
	}
	footerIdx := strings.Index(body, `class="ui-form-footer"`)
	if footerIdx < 0 || footerIdx < strings.Index(body, `</form>`) {
		t.Error("role new FormFooter must sit outside the form card")
	}

	edit := request(h, http.MethodGet, fmt.Sprintf("/admin/roles/%d", roleID), nil, cookie, "", false)
	if edit.Code != http.StatusOK {
		t.Fatalf("role edit = %d", edit.Code)
	}
	body = edit.Body.String()
	for _, want := range []string{
		`class="page-mid"`, `class="ui-form-section"`, `class="ui-form-grid"`, `class="field ui-field"`,
		`id="name" type="text" value="` + roleName + `" disabled`, `for="name"`, `for="description"`,
		`id="role-delete-form"`, `data-confirm-tone="danger"`, `form="role-delete-form"`, `>删除角色</button>`,
		`class="ui-form-footer"`, `form="role-form"`, `>保存</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("role edit missing %q", want)
		}
	}
	deleteFormIdx := strings.Index(body, `id="role-delete-form"`)
	footerIdx = strings.Index(body, `class="ui-form-footer"`)
	if deleteFormIdx < 0 || footerIdx < 0 || deleteFormIdx > footerIdx {
		t.Error("role delete form should be declared before the trailing FormFooter")
	}

	system := request(h, http.MethodGet, "/admin/roles/1", nil, cookie, "", false)
	if system.Code != http.StatusOK {
		t.Fatalf("system role = %d", system.Code)
	}
	body = system.Body.String()
	if strings.Contains(body, `id="role-delete-form"`) || strings.Contains(body, `>删除角色</button>`) {
		t.Error("system role page must not expose role deletion")
	}
	if !strings.Contains(body, `id="name" type="text" value="超级管理员" disabled`) ||
		!strings.Contains(body, `id="description"`) || !strings.Contains(body, `disabled`) {
		t.Error("system role basic fields should be read-only disabled controls")
	}
}

func TestUserPagesUseStandardFormsAndDialogActions(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")
	now := time.Now().Unix()
	mustExec(t, db, `INSERT INTO users
		(username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
		VALUES ('uitarget', '目标用户', 'unused', 'active', 0, ?, ?, ?, 'target@example.com')`, now, now, now)
	var userID int64
	if err := db.QueryRow(`SELECT id FROM users WHERE username = 'uitarget'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}

	list := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("user list = %d", list.Code)
	}
	body := list.Body.String()
	for _, want := range []string{
		`data-ui-list-search="users"`, `data-ui-row`, `data-ui-filter-text="uitarget 目标用户 target@example.com`,
		`class="ui-card ui-list-card"`, `class="ui-list-footer"`, `class="ui-batch-actions"`, `class="ui-pagination"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("user list missing %q", want)
		}
	}

	pages := []struct {
		path string
		want []string
	}{
		{
			path: "/admin/users/new",
			want: []string{
				`class="page-mid"`, `class="ui-form-section"`, `class="ui-form-grid"`,
				`for="username"`, `for="display_name"`, `for="email"`, `for="password"`, `for="role"`,
				`id="username" name="username" type="text" autocomplete="off" required`,
				`id="display_name" name="display_name" type="text" value="" autocomplete="off" required`,
				`id="email" name="email" type="email" value="" autocomplete="off" placeholder="name@example.com"`,
				`id="password" name="password" type="password" autocomplete="new-password" maxlength="32" required`,
				`name="must_change" value="1" checked`, `id="role" name="role_id"`,
				`class="ui-form-footer"`, `form="user-form"`, `>创建</button>`,
			},
		},
		{
			path: fmt.Sprintf("/admin/users/%d/edit", userID),
			want: []string{
				`class="page-mid"`, `class="ui-form-section"`, `class="ui-form-grid"`,
				`id="username" type="text" value="uitarget" disabled`, `用户名创建后不可修改`,
				`for="display_name"`, `id="display_name" name="display_name" type="text" value="目标用户"`,
				`for="email"`, `id="email" name="email" type="email" value="target@example.com"`,
				`class="ui-form-footer"`, `form="user-edit-form"`, `>保存</button>`,
			},
		},
		{
			path: fmt.Sprintf("/admin/users/%d/roles", userID),
			want: []string{
				`class="page-mid"`, `class="ui-form-section"`, `for="role"`,
				`id="role" name="role_id"`, `class="ui-form-footer"`, `form="user-role-form"`,
			},
		},
		{
			path: fmt.Sprintf("/admin/users/%d/password", userID),
			want: []string{
				`class="page-mid"`, `class="ui-form-section"`, `for="password"`,
				`id="password" name="password" type="password" autocomplete="new-password" maxlength="32" required`,
				`name="must_change" value="1"`, `class="ui-form-footer"`, `form="user-password-form"`,
			},
		},
	}
	for _, tc := range pages {
		rec := request(h, http.MethodGet, tc.path, nil, cookie, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", tc.path, rec.Code)
		}
		pageBody := rec.Body.String()
		for _, want := range tc.want {
			if !strings.Contains(pageBody, want) {
				t.Errorf("%s missing %q", tc.path, want)
			}
		}
		if strings.Contains(pageBody, `class="narrow"`) {
			t.Errorf("%s should use .page-mid, not legacy .narrow", tc.path)
		}
	}

	dialogs := []struct {
		path       string
		dialogID   string
		title      string
		formID     string
		fieldLabel string
		controlID  string
	}{
		{
			path: fmt.Sprintf("/admin/users/%d/password/dialog", userID), dialogID: "reset-password-dialog",
			title: "重置密码", formID: "reset-password-dialog-form", fieldLabel: "新密码", controlID: "dialog-password",
		},
		{
			path: fmt.Sprintf("/admin/users/%d/roles/dialog", userID), dialogID: "role-dialog",
			title: "修改角色", formID: "role-dialog-form", fieldLabel: "角色", controlID: "dialog-role",
		},
	}
	for _, tc := range dialogs {
		rec := request(h, http.MethodGet, tc.path, nil, cookie, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", tc.path, rec.Code)
		}
		pageBody := rec.Body.String()
		for _, want := range []string{
			`id="` + tc.dialogID + `"`, `aria-labelledby="` + tc.dialogID + `-title"`,
			`id="` + tc.dialogID + `-title">` + tc.title + `</strong>`,
			`id="` + tc.formID + `"`, `class="ui-form-layout"`, `hx-target="#form-errors"`, `name="_csrf"`,
			`for="` + tc.controlID + `"`, `id="` + tc.controlID + `"`,
			`class="modal-acts"`, `form="` + tc.formID + `"`,
		} {
			if !strings.Contains(pageBody, want) {
				t.Errorf("%s missing %q", tc.path, want)
			}
		}
		bodyIdx := strings.Index(pageBody, `class="ui-dialog-body"`)
		actsIdx := strings.Index(pageBody, `class="modal-acts"`)
		if bodyIdx < 0 || actsIdx < 0 || actsIdx < bodyIdx {
			t.Errorf("%s should render Dialog Actions after Body", tc.path)
		}
		if strings.Contains(pageBody[bodyIdx:actsIdx], `modal-acts`) {
			t.Errorf("%s still renders actions inside .ui-dialog-body", tc.path)
		}
		if strings.Contains(pageBody, `id="dialog-errors"`) {
			t.Errorf("%s should use FormLayout #form-errors instead of legacy #dialog-errors", tc.path)
		}
	}
}

func TestTaskPagesUseStandardUIComponents(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")
	ownerID := adminID(t, db)
	now := time.Now().Unix()
	for _, task := range []struct {
		id, title, status, message string
		total, done                int64
	}{
		{"ui-detail-task", "创建备份", "succeeded", "备份完成", 2, 2},
		{"ui-empty-task", "等待执行的任务", "queued", "", 0, 0},
	} {
		if _, err := db.Exec(`INSERT INTO task_center_tasks
			(id, module, task_type, title, owner_id, owner_name, status, total, done, message, client_ip, created_at, updated_at)
			VALUES (?, 'backup', 'backup', ?, ?, 'admin', ?, ?, ?, ?, '127.0.0.1', ?, ?)`,
			task.id, task.title, ownerID, task.status, task.total, task.done, task.message, now, now); err != nil {
			t.Fatalf("insert task %s: %v", task.id, err)
		}
	}
	for _, event := range []struct{ typ, message string }{
		{"created", "任务已创建"}, {"started", "任务开始执行"}, {"succeeded", "任务完成"},
	} {
		if _, err := db.Exec(`INSERT INTO task_center_events (task_id, event_type, stage, message, created_at)
			VALUES ('ui-detail-task', ?, '', ?, ?)`, event.typ, event.message, now); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}

	list := request(h, http.MethodGet, "/admin/tasks", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("task list = %d", list.Code)
	}
	body := list.Body.String()
	if got := strings.Count(body, `class="ui-toolbar-left"`); got != 1 {
		t.Errorf("task list toolbar-left count = %d, want 1 (no nested wrapper)", got)
	}
	for _, want := range []string{
		`data-ui-list-search="tasks"`, `data-ui-row`, `data-ui-filter-text="创建备份`,
		`data-ui-table="tasks"`, `class="ui-list-footer"`, `class="ui-pagination"`, `id="tasks-owner-filter"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("task list missing %q", want)
		}
	}

	detail := request(h, http.MethodGet, "/admin/tasks/ui-detail-task", nil, cookie, "", false)
	if detail.Code != http.StatusOK {
		t.Fatalf("task detail = %d", detail.Code)
	}
	body = detail.Body.String()
	for _, want := range []string{
		`class="task-detail-head"`, `<h2>基本信息</h2>`, `<h2>阶段事件</h2>`,
		`<tr data-ui-row>`, `任务已创建`, `class="ui-form-footer"`, `返回列表`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("task detail missing %q", want)
		}
	}
	if strings.Contains(body, `task-detail-empty`) {
		t.Error("task detail with events should not render the legacy empty paragraph")
	}

	empty := request(h, http.MethodGet, "/admin/tasks/ui-empty-task", nil, cookie, "", false)
	if empty.Code != http.StatusOK {
		t.Fatalf("empty task detail = %d", empty.Code)
	}
	body = empty.Body.String()
	for _, want := range []string{`class="ui-empty-state ui-empty-state--compact"`, `暂无事件`, `任务执行过程中产生的阶段事件会显示在这里。`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty task detail missing %q", want)
		}
	}
}

func TestAccountAndAuditPagesUseStandardUI(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	account := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if account.Code != http.StatusOK {
		t.Fatalf("account = %d", account.Code)
	}
	body := account.Body.String()
	for _, want := range []string{
		`class="page-mid"`, `class="field ui-field"`, `for="current_password"`,
		`for="new_password"`, `for="new_password_confirm"`, `ui-field-hint`,
		`id="account-password-form"`, `class="ui-form-footer"`, `form="account-password-form"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("account page missing %q", want)
		}
	}

	audit := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if audit.Code != http.StatusOK {
		t.Fatalf("audit = %d", audit.Code)
	}
	body = audit.Body.String()
	for _, want := range []string{
		`data-ui-list-search="audit-logs"`, `data-ui-row`, `data-ui-filter-text="`,
		`class="ui-card ui-list-card"`, `class="ui-list-footer"`, `class="ui-pagination"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("audit page missing %q", want)
		}
	}
}
