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
	adminCookie, _ := makeSession(t, db, cfg, "admin")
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
	insertTaskRow(t, db, "task-admin-3", adminID, "admin", "running", "管理员任务三", now-10)
	insertTaskRow(t, db, "task-reader-1", reader.ID, "reader1", "succeeded", "只读用户任务", now-5)
	// 再补 8 条，使管理员共有 11 条任务，能验证每页 10 条时的第二页。
	for i := 1; i <= 8; i++ {
		insertTaskRow(t, db, fmt.Sprintf("task-page-%d", i), adminID, "admin", "succeeded",
			fmt.Sprintf("分页任务%d", i), now-int64(40+i))
	}

	// 列表只能看到自己的任务；他人任务即使知道 ID 也不能看详情、事件和状态。
	list := request(h, http.MethodGet, "/admin/tasks", nil, adminCookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	body := list.Body.String()
	for _, want := range []string{"管理员任务一", "管理员任务二", "管理员任务三",
		`data-col="operator"`, `data-col="client_ip"`, "操作者", "来源 IP", "10.1.2.3",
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
	if strings.Contains(body, "只读用户任务") {
		t.Fatal("admin list leaked another user's task")
	}
	readerList := request(h, http.MethodGet, "/admin/tasks", nil, readerCookie, "", false)
	if readerList.Code != http.StatusOK || !strings.Contains(readerList.Body.String(), "只读用户任务") ||
		strings.Contains(readerList.Body.String(), "管理员任务一") {
		t.Fatalf("reader list isolation failed: status=%d body=%s", readerList.Code, readerList.Body.String())
	}

	// 状态筛选与搜索参数同时生效。
	filtered := request(h, http.MethodGet, "/admin/tasks?status=failed&q="+url.QueryEscape("任务二"), nil, adminCookie, "", false)
	if filtered.Code != http.StatusOK || !strings.Contains(filtered.Body.String(), "管理员任务二") ||
		strings.Contains(filtered.Body.String(), "管理员任务一") {
		t.Fatalf("filtered list status=%d body=%s", filtered.Code, filtered.Body.String())
	}

	// 分页每页 10 条：第一页有最新任务，第二页只放最旧的一条。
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

	for _, path := range []string{
		"/admin/tasks/task-reader-1",
		"/admin/tasks/task-reader-1/state",
		"/admin/tasks/task-reader-1/events",
	} {
		if rec := request(h, http.MethodGet, path, nil, adminCookie, "", false); rec.Code != http.StatusNotFound {
			t.Fatalf("%s cross-owner status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestTaskCenterDetailEventsStateAndCascadeDelete(t *testing.T) {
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
	for _, want := range []string{"导入用户任务", "任务已创建", "第 2 行失败", "阶段事件"} {
		if !strings.Contains(body, want) {
			t.Fatalf("detail missing %q", want)
		}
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

	// 活动任务不允许删除。
	activeDelete := request(h, http.MethodPost, "/admin/tasks/task-running/delete", strings.NewReader(url.Values{"_csrf": {adminCSRF}}.Encode()), adminCookie, adminCSRF, false)
	if activeDelete.Code != http.StatusConflict {
		t.Fatalf("delete active status=%d body=%s", activeDelete.Code, activeDelete.Body.String())
	}

	// 终态任务删除成功并级联清理事件。
	form := url.Values{"_csrf": {adminCSRF}}
	del := request(h, http.MethodPost, "/admin/tasks/task-detail/delete", strings.NewReader(form.Encode()), adminCookie, adminCSRF, false)
	if del.Code != http.StatusSeeOther || del.Header().Get("Location") != "/admin/tasks" {
		t.Fatalf("delete status=%d location=%q body=%s", del.Code, del.Header().Get("Location"), del.Body.String())
	}
	if flash := flashCookieFor(del, cfg); flash == nil || flash.Value == "" {
		t.Fatal("delete did not set a flash cookie")
	}
	var tasks, eventsLeft int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_tasks WHERE id = 'task-detail'`).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_center_events WHERE task_id = 'task-detail'`).Scan(&eventsLeft); err != nil {
		t.Fatal(err)
	}
	if tasks != 0 || eventsLeft != 0 {
		t.Fatalf("after delete tasks=%d events=%d, want 0/0", tasks, eventsLeft)
	}
	if gone := request(h, http.MethodGet, "/admin/tasks/task-detail", nil, adminCookie, "", false); gone.Code != http.StatusNotFound {
		t.Fatalf("deleted task detail status=%d", gone.Code)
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

// 任务中心按 tasks:read / tasks:write 控制：无权限 403，只读不能取消/删除。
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
	if strings.Contains(page.Body.String(), "/delete\"") || strings.Contains(page.Body.String(), "/cancel\"") {
		t.Fatal("readonly task list must not render cancel/delete forms")
	}
	detail := request(h, http.MethodGet, "/admin/tasks/task-taskreader", nil, readOnly, "", false)
	if detail.Code != http.StatusOK || strings.Contains(detail.Body.String(), "删除任务") {
		t.Fatalf("readonly detail status=%d body=%s", detail.Code, detail.Body.String())
	}

	_, csrf := makeSession(t, db, cfg, "taskreader")
	form := strings.NewReader(url.Values{"_csrf": {csrf}}.Encode())
	if rec := request(h, http.MethodPost, "/admin/tasks/task-taskreader-run/delete", form, readOnly, csrf, false); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly delete = %d, want 403", rec.Code)
	}
	form = strings.NewReader(url.Values{"_csrf": {csrf}}.Encode())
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
