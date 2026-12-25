package tests

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/rbac"
)

func TestTaskCenterRoutesListOwnershipFiltersAndPagination(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	adminCookie, adminCSRF := makeSession(t, db, cfg, "admin")
	adminID := adminID(t, db)
	now := time.Now().Unix()
	reader, err := store.New(db).CreateUser(context.Background(), store.CreateUserParams{
		Username: "reader1", DisplayName: "只读用户", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	readerRole := seedRole(t, db, "task-reader", []string{rbac.PermTasksRead, rbac.PermTasksWrite})
	if err := store.New(db).AssignUserRole(context.Background(), store.AssignUserRoleParams{
		UserID: reader.ID, RoleID: readerRole,
	}); err != nil {
		t.Fatal(err)
	}
	readerCookie, _ := makeSession(t, db, cfg, "reader1")

	insertTaskRow(t, db, "task-admin-1", adminID, "admin", "succeeded", "管理员任务一", now-30)
	mustExec(t, db, `UPDATE task_center_tasks SET client_ip = '10.1.2.3' WHERE id = 'task-admin-1'`)
	insertTaskRow(t, db, "task-admin-2", adminID, "admin", "failed", "管理员任务二", now-20)
	mustExec(t, db, `UPDATE task_center_tasks SET module = 'backup', task_type = 'backup' WHERE id = 'task-admin-2'`)
	insertTaskRow(t, db, "task-admin-3", adminID, "admin", "running", "管理员任务三", now-10)
	insertTaskRow(t, db, "task-reader-1", reader.ID, "reader1", "succeeded", "只读用户任务", now-5)
	insertTaskRow(t, db, "task-reader-run", reader.ID, "reader1", "running", "只读用户运行任务", now-4)
	// 再补 8 条，使管理员共有 11 条任务；管理员默认看到全部 13 条任务。
	for i := 1; i <= 8; i++ {
		insertTaskRow(t, db, fmt.Sprintf("task-page-%d", i), adminID, "admin", "succeeded",
			fmt.Sprintf("分页任务%d", i), now-int64(40+i))
	}

	// 超级管理员默认查看全部任务，并可切换“我的任务”、按操作者和任务类型筛选。
	list := request(h, http.MethodGet, "/admin/tasks", nil, adminCookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	body := list.Body.String()
	for _, want := range []string{"管理员任务一", "管理员任务二", "管理员任务三", "只读用户任务",
		"全部任务", "我的任务", "操作者", "来源 IP",
		`data-col="operator"`, `data-col="client_ip"`, "10.1.2.3",
		`data-ui-column-toggle="operator"`, `data-ui-column-toggle="client_ip"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("list missing %q", want)
		}
	}
	for _, gone := range []string{"仅显示当前账号的任务", `title="">重置</a>`} {
		if strings.Contains(body, gone) {
			t.Fatalf("task list still renders %q", gone)
		}
	}
	if strings.Contains(body, `action="/admin/tasks/task-reader-run/cancel"`) {
		t.Fatal("admin list must not render cancel action for another user's task")
	}
	mine := request(h, http.MethodGet, "/admin/tasks?scope=mine", nil, adminCookie, "", false)
	if mine.Code != http.StatusOK || !strings.Contains(mine.Body.String(), "管理员任务一") ||
		strings.Contains(mine.Body.String(), "只读用户任务") {
		t.Fatalf("admin mine scope failed: status=%d body=%s", mine.Code, mine.Body.String())
	}
	byOwner := request(h, http.MethodGet, "/admin/tasks?owner=reader1", nil, adminCookie, "", false)
	if byOwner.Code != http.StatusOK || !strings.Contains(byOwner.Body.String(), "只读用户任务") ||
		strings.Contains(byOwner.Body.String(), "管理员任务一") {
		t.Fatalf("admin owner filter failed: status=%d body=%s", byOwner.Code, byOwner.Body.String())
	}
	byType := request(h, http.MethodGet, "/admin/tasks?type=backup", nil, adminCookie, "", false)
	if byType.Code != http.StatusOK || !strings.Contains(byType.Body.String(), "管理员任务二") ||
		strings.Contains(byType.Body.String(), "管理员任务一") {
		t.Fatalf("admin type filter failed: status=%d body=%s", byType.Code, byType.Body.String())
	}
	// 普通用户即使修改 URL 参数，也只能看到自己的任务。
	readerList := request(h, http.MethodGet, "/admin/tasks?scope=all&owner=admin", nil, readerCookie, "", false)
	if readerList.Code != http.StatusOK || !strings.Contains(readerList.Body.String(), "只读用户任务") ||
		strings.Contains(readerList.Body.String(), "管理员任务一") ||
		strings.Contains(readerList.Body.String(), "全部任务") {
		t.Fatalf("reader list isolation failed: status=%d body=%s", readerList.Code, readerList.Body.String())
	}

	// 状态筛选与搜索参数同时生效。
	filtered := request(h, http.MethodGet, "/admin/tasks?status=failed&q="+url.QueryEscape("任务二"), nil, adminCookie, "", false)
	if filtered.Code != http.StatusOK || !strings.Contains(filtered.Body.String(), "管理员任务二") ||
		strings.Contains(filtered.Body.String(), "管理员任务一") {
		t.Fatalf("filtered list status=%d body=%s", filtered.Code, filtered.Body.String())
	}

	// 分页每页 10 条：第一页有最新任务，第二页只放最旧的两条。
	page1 := request(h, http.MethodGet, "/admin/tasks?page_size=10", nil, adminCookie, "", false)
	if page1.Code != http.StatusOK || !strings.Contains(page1.Body.String(), "管理员任务三") ||
		strings.Contains(page1.Body.String(), "分页任务8") {
		t.Fatalf("page1 status=%d body=%s", page1.Code, page1.Body.String())
	}
	page2 := request(h, http.MethodGet, "/admin/tasks?page=2&page_size=10", nil, adminCookie, "", false)
	if page2.Code != http.StatusOK || !strings.Contains(page2.Body.String(), "分页任务8") ||
		strings.Contains(page2.Body.String(), "管理员任务三") {
		t.Fatalf("page2 status=%d body=%s", page2.Code, page2.Body.String())
	}

	// 超级管理员可只读查看他人任务详情/状态/事件，但不能取消；普通用户仍不可跨用户访问。
	for _, path := range []string{
		"/admin/tasks/task-reader-1",
		"/admin/tasks/task-reader-1/state",
		"/admin/tasks/task-reader-1/events",
	} {
		if rec := request(h, http.MethodGet, path, nil, adminCookie, "", false); rec.Code != http.StatusOK {
			t.Fatalf("admin read %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		if rec := request(h, http.MethodGet, path, nil, readerCookie, "", false); rec.Code != http.StatusOK {
			t.Fatalf("reader read own %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{
		"/admin/tasks/task-admin-1",
		"/admin/tasks/task-admin-1/state",
		"/admin/tasks/task-admin-1/events",
	} {
		if rec := request(h, http.MethodGet, path, nil, readerCookie, "", false); rec.Code != http.StatusNotFound {
			t.Fatalf("reader cross-owner %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	adminOtherDetail := request(h, http.MethodGet, "/admin/tasks/task-reader-run", nil, adminCookie, "", false)
	if adminOtherDetail.Code != http.StatusOK ||
		strings.Contains(adminOtherDetail.Body.String(), `action="/admin/tasks/task-reader-run/cancel"`) {
		t.Fatalf("admin other detail rendered cancel action: status=%d body=%s", adminOtherDetail.Code, adminOtherDetail.Body.String())
	}
	form := strings.NewReader(url.Values{"_csrf": {adminCSRF}}.Encode())
	if rec := request(h, http.MethodPost, "/admin/tasks/task-reader-run/cancel", form, adminCookie, adminCSRF, false); rec.Code != http.StatusNotFound {
		t.Fatalf("admin cancel other's task status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertTaskStatus(t, db, "task-reader-run", "running")
}

// 任务详情、状态与事件可读；任务记录不再提供人工物理删除入口，
// 由任务中心保留期自动清理。
func TestTaskCenterDetailEventsStateAndNoManualDelete(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	adminCookie, adminCSRF := makeSession(t, db, cfg, "admin")
	id := adminID(t, db)
	now := time.Now().Unix()
	insertTaskRow(t, db, "task-detail", id, "admin", "failed", "导入用户任务", now-10)
	insertTaskRow(t, db, "task-running", id, "admin", "running", "运行中任务", now-5)
	insertEventRow(t, db, "task-detail", "created", "", "任务已创建", now-10)
	insertEventRow(t, db, "task-detail", "failed", "导入", "第 2 行失败", now-9)

	detail := request(h, http.MethodGet, "/admin/tasks/task-detail", nil, adminCookie, "", false)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", detail.Code, detail.Body.String())
	}
	body := detail.Body.String()
	for _, want := range []string{"导入用户任务", "任务已创建", "第 2 行失败", "阶段事件", "ui-form-footer", "返回列表"} {
		if !strings.Contains(body, want) {
			t.Fatalf("detail missing %q", want)
		}
	}
	if strings.Contains(body, "返回任务中心") || strings.Contains(body, `class="ui-page-desc"`) {
		t.Fatal("detail should not render the old bottom link or duplicate page description")
	}

	state := request(h, http.MethodGet, "/admin/tasks/task-detail/state", nil, adminCookie, "", false)
	if state.Code != http.StatusOK || !strings.Contains(state.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("state status=%d content-type=%q", state.Code, state.Header().Get("Content-Type"))
	}
	if state.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state cache-control=%q, want no-store", state.Header().Get("Cache-Control"))
	}
	var legacy struct {
		Status string `json:"status"`
		Total  int    `json:"total"`
		Done   int    `json:"done"`
		Stats  []any  `json:"stats"`
		Errors []any  `json:"errors"`
	}
	if err := json.Unmarshal(state.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Status != "failed" || legacy.Stats == nil || legacy.Errors == nil {
		t.Fatalf("state payload = %s", state.Body.String())
	}

	events := request(h, http.MethodGet, "/admin/tasks/task-detail/events", nil, adminCookie, "", false)
	if events.Code != http.StatusOK {
		t.Fatalf("events status=%d body=%s", events.Code, events.Body.String())
	}
	if !strings.Contains(events.Body.String(), "第 2 行失败") {
		t.Fatalf("events body = %s", events.Body.String())
	}

	// 人工删除入口已移除：详情页无删除按钮，POST delete 路由返回 404，任务和事件保留。
	for _, want := range []string{"任务状态", "阶段事件"} {
		if strings.Contains(body, "删除任务") || !strings.Contains(body, want) {
			t.Fatalf("detail should be read-only and contain %q", want)
		}
	}
	deleteForm := url.Values{"_csrf": {adminCSRF}}
	if rec := request(h, http.MethodPost, "/admin/tasks/task-detail/delete", strings.NewReader(deleteForm.Encode()), adminCookie, adminCSRF, false); rec.Code != http.StatusNotFound {
		t.Fatalf("manual delete route status=%d, want 404", rec.Code)
	}
	var tasks, eventsLeft int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_tasks WHERE id = 'task-detail'`).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_events WHERE task_id = 'task-detail'`).Scan(&eventsLeft); err != nil {
		t.Fatal(err)
	}
	if tasks != 1 || eventsLeft < 2 {
		t.Fatalf("task/events should be retained, got tasks=%d events=%d", tasks, eventsLeft)
	}
}

func TestTaskCenterCancelCSRFAndSafeRedirect(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	adminCookie, adminCSRF := makeSession(t, db, cfg, "admin")
	id := adminID(t, db)
	now := time.Now().Unix()
	insertTaskRow(t, db, "task-cancel", id, "admin", "running", "可取消任务", now)

	// 缺少 CSRF 令牌必须拒绝，状态保持不变。
	noCSRF := request(h, http.MethodPost, "/admin/tasks/task-cancel/cancel", nil, adminCookie, "", false)
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("cancel without csrf status=%d body=%s", noCSRF.Code, noCSRF.Body.String())
	}
	assertTaskStatus(t, db, "task-cancel", "running")

	// 外部 next 不能成为开放重定向，应回落到任务详情页。
	form := url.Values{"_csrf": {adminCSRF}, "next": {"//evil.example/phish"}}
	cancel := request(h, http.MethodPost, "/admin/tasks/task-cancel/cancel", strings.NewReader(form.Encode()), adminCookie, adminCSRF, false)
	if cancel.Code != http.StatusSeeOther || cancel.Header().Get("Location") != "/admin/tasks/task-cancel" {
		t.Fatalf("cancel status=%d location=%q body=%s", cancel.Code, cancel.Header().Get("Location"), cancel.Body.String())
	}
	assertTaskStatus(t, db, "task-cancel", "cancel_requested")
	var eventCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_events WHERE task_id = 'task-cancel' AND event_type = 'cancel_requested'`).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("cancel_requested events = %d, want 1", eventCount)
	}

	// 重复提交取消请求是幂等的：不重复写事件，仍回到详情页。
	againForm := url.Values{"_csrf": {adminCSRF}, "next": {"/admin/tasks/task-cancel"}}
	again := request(h, http.MethodPost, "/admin/tasks/task-cancel/cancel", strings.NewReader(againForm.Encode()), adminCookie, adminCSRF, false)
	if again.Code != http.StatusSeeOther || again.Header().Get("Location") != "/admin/tasks/task-cancel" {
		t.Fatalf("cancel again status=%d location=%q body=%s", again.Code, again.Header().Get("Location"), again.Body.String())
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_events WHERE task_id = 'task-cancel' AND event_type = 'cancel_requested'`).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("cancel_requested events after repeat = %d, want 1", eventCount)
	}
}

// 任务中心按 tasks:read / tasks:write 控制：无权限 403，只读不能取消。
func TestTaskCenterPermissions(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()

	createUser := func(name string, roleID int64) *http.Cookie {
		u, err := q.CreateUser(ctx, store.CreateUserParams{
			Username: name, DisplayName: name, PasswordHash: "unused",
			Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if roleID > 0 {
			if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: u.ID, RoleID: roleID}); err != nil {
				t.Fatal(err)
			}
		}
		cookie, _ := makeSession(t, db, cfg, name)
		insertTaskRow(t, db, "task-"+name, u.ID, name, "succeeded", name+" 的任务", now)
		insertTaskRow(t, db, "task-"+name+"-run", u.ID, name, "running", name+" 运行中任务", now+1)
		return cookie
	}

	none := createUser("tasknone", 0)
	readOnlyRole := seedRole(t, db, "task-readonly-role", []string{rbac.PermTasksRead})
	readOnly := createUser("taskreader", readOnlyRole)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	if rec := request(h, http.MethodGet, "/admin/tasks", nil, none, "", false); rec.Code != http.StatusForbidden {
		t.Fatalf("no permission GET /admin/tasks = %d, want 403", rec.Code)
	}

	page := request(h, http.MethodGet, "/admin/tasks", nil, readOnly, "", false)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "taskreader 的任务") {
		t.Fatalf("readonly list status=%d body=%s", page.Code, page.Body.String())
	}
	if strings.Contains(page.Body.String(), `action="/admin/tasks/task-taskreader-run/cancel"`) ||
		strings.Contains(page.Body.String(), "/delete\"") {
		t.Fatal("readonly task list must not render cancel or delete forms")
	}
	detail := request(h, http.MethodGet, "/admin/tasks/task-taskreader-run", nil, readOnly, "", false)
	if detail.Code != http.StatusOK || strings.Contains(detail.Body.String(), `action="/admin/tasks/task-taskreader-run/cancel"`) ||
		strings.Contains(detail.Body.String(), "删除任务") {
		t.Fatalf("readonly detail status=%d body=%s", detail.Code, detail.Body.String())
	}

	_, csrf := makeSession(t, db, cfg, "taskreader")
	form := strings.NewReader(url.Values{"_csrf": {csrf}}.Encode())
	if rec := request(h, http.MethodPost, "/admin/tasks/task-taskreader-run/cancel", form, readOnly, csrf, false); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly cancel = %d, want 403", rec.Code)
	}
}

func insertTaskRow(t *testing.T, db *sql.DB, id string, ownerID int64, ownerName, status, title string, created int64) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO task_center_tasks
		(id, module, task_type, title, owner_id, owner_name, status, created_at, updated_at)
		VALUES (?, 'users-import', 'users-import', ?, ?, ?, ?, ?, ?)`,
		id, title, ownerID, ownerName, status, created, created)
	if err != nil {
		t.Fatalf("insert task %s: %v", id, err)
	}
}

func insertEventRow(t *testing.T, db *sql.DB, taskID, eventType, stage, message string, created int64) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO task_center_events (task_id, event_type, stage, message, created_at)
		VALUES (?, ?, ?, ?, ?)`, taskID, eventType, stage, message, created)
	if err != nil {
		t.Fatalf("insert event for %s: %v", taskID, err)
	}
}

func assertTaskStatus(t *testing.T, db *sql.DB, id, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow(`SELECT status FROM task_center_tasks WHERE id = ?`, id).Scan(&got); err != nil {
		t.Fatalf("read task %s status: %v", id, err)
	}
	if got != want {
		t.Fatalf("task %s status = %q, want %q", id, got, want)
	}
}

func flashCookieFor(rec *httptest.ResponseRecorder, cfg config.Config) *http.Cookie {
	name := "gw_flash"
	if i := strings.LastIndex(cfg.Addr, ":"); i >= 0 && i+1 < len(cfg.Addr) {
		name += "_" + cfg.Addr[i+1:]
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}
