package tests

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/session"
	"github.com/hezhengyue/go-web-base/platform/settings"
)

// 会话总时限设成 0 时不写绝对截止时间，Cookie 也退化成浏览器会话 Cookie；
// 设成具体小时数则写入 expires_at。
func TestSessionTotalLimitConfigurable(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(db, cfg.SessionTTL, cfg.CookieSecure, "")

	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	// 0 = 不设绝对时限。
	sm.SetLimits(session.Limits{TotalTTL: 0})
	token, _, err := sm.Create(ctx, user.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var expiresAt int64
	hash := security.SHA256Hex(token)
	if err := db.QueryRowContext(ctx, `SELECT expires_at FROM sessions WHERE token_hash = ?`,
		hash).Scan(&expiresAt); err != nil {
		t.Fatal(err)
	}
	if expiresAt != 0 {
		t.Fatalf("expires_at = %d, want 0", expiresAt)
	}
	if _, err := sm.GetSession(ctx, token); err != nil {
		t.Fatalf("session without absolute deadline should resolve: %v", err)
	}
	rec := httptest.NewRecorder()
	sm.SetCookie(rec, token)
	cookie := rec.Result().Cookies()[0]
	if cookie.MaxAge != 0 {
		t.Fatalf("cookie MaxAge = %d, want 0 (browser session cookie)", cookie.MaxAge)
	}

	// 2 小时 = 绝对截止时间约等于现在 + 2h。
	sm.SetLimits(session.Limits{TotalTTL: 2 * time.Hour})
	if _, _, err := sm.Create(ctx, user.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	var recent int64
	if err := db.QueryRowContext(ctx, `SELECT expires_at FROM sessions ORDER BY rowid DESC LIMIT 1`).Scan(&recent); err != nil {
		t.Fatal(err)
	}
	want := time.Now().Add(2 * time.Hour).Unix()
	if recent < want-5 || recent > want+5 {
		t.Fatalf("expires_at = %d, want around %d", recent, want)
	}
}

// 单账号会话数上限：建第 3 个会话时，最早的那个会话被删掉，只剩最新 2 个。
func TestMaxSessionsPerUserPrunesOldest(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(db, cfg.SessionTTL, cfg.CookieSecure, "")
	sm.SetLimits(session.Limits{TotalTTL: cfg.SessionTTL, MaxSessions: 2})

	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	first, _, err := sm.Create(ctx, user.ID, "", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := sm.Create(ctx, user.ID, "", "second")
	if err != nil {
		t.Fatal(err)
	}
	third, _, err := sm.Create(ctx, user.ID, "", "third")
	if err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("sessions = %d, want 2", count)
	}
	if _, err := sm.GetSession(ctx, third); err != nil {
		t.Fatalf("newest session must survive: %v", err)
	}
	// 三个会话通常落在同一秒；排序必须用插入顺序兜底，保留第二、第三个，
	// 删除最早的第一个，而不是按随机 token_hash 决定谁活下来。
	if _, err := sm.GetSession(ctx, first); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("oldest session must be pruned: %v", err)
	}
	if _, err := sm.GetSession(ctx, second); err != nil {
		t.Fatalf("second session must survive: %v", err)
	}
	if _, err := sm.GetSession(ctx, third); err != nil {
		t.Fatalf("newest session must survive: %v", err)
	}
}

// 并发登录也不能超过单账号会话上限：裁剪和插入在同一事务里串行执行。
func TestMaxSessionsPerUserConcurrent(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(db, cfg.SessionTTL, cfg.CookieSecure, "")
	sm.SetLimits(session.Limits{TotalTTL: cfg.SessionTTL, MaxSessions: 2})

	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	const attempts = 8
	start := make(chan struct{})
	errs := make(chan error, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, err := sm.Create(ctx, user.ID, "", "concurrent")
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent create: %v", err)
		}
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("sessions after concurrent creates = %d, want 2", count)
	}
}

// 清理旧会话失败时必须整体回滚并让登录失败，不能悄悄插入第 N+1 个会话。
func TestMaxSessionsPruneFailureAbortsCreate(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(db, cfg.SessionTTL, cfg.CookieSecure, "")
	sm.SetLimits(session.Limits{TotalTTL: cfg.SessionTTL, MaxSessions: 2})

	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := sm.Create(ctx, user.ID, "", "existing"); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, db, `CREATE TRIGGER block_session_delete BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(FAIL, 'delete blocked'); END`)

	if _, _, err := sm.Create(ctx, user.ID, "", "third"); err == nil {
		t.Fatal("create succeeded even though prune failed")
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("sessions after failed prune = %d, want 2 (insert must roll back)", count)
	}
}

// 「首次登录必须修改密码」是新建用户表单里的复选框：默认勾选，取消后
// 新账号直接使用长期密码。
func TestCreateUserMustChangeToggle(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	create := func(username string, mustChange bool) int64 {
		t.Helper()
		form := url.Values{"username": {username}, "display_name": {"Temp"}, "password": {testPassword}}
		if mustChange {
			form.Set("must_change", "1")
		}
		if rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
			t.Fatalf("create %s = %d %s", username, rec.Code, rec.Body.String())
		}
		var stored int64
		if err := db.QueryRowContext(context.Background(),
			`SELECT must_change_password FROM users WHERE username = ?`, username).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}

	if got := create("forced", true); got != 1 {
		t.Fatalf("checked: must_change_password = %d, want 1", got)
	}
	if got := create("free", false); got != 0 {
		t.Fatalf("unchecked: must_change_password = %d, want 0", got)
	}
}

// 审计保留：只删早于截止时间的记录，新记录保留。
func TestAuditRetentionDeletesOldRows(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now()

	insert := func(action string, at time.Time) {
		t.Helper()
		if err := q.CreateAuditLog(ctx, store.CreateAuditLogParams{
			EventType: "system", Module: "audit", Action: action, Outcome: "success",
			ActorName: "admin", Detail: "{}", CreatedAt: at.Unix(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert("old", now.AddDate(0, 0, -40))
	insert("fresh", now.AddDate(0, 0, -1))

	cutoff := now.AddDate(0, 0, -30).Unix()
	deleted, err := q.DeleteAuditLogsBefore(ctx, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	// 种子里可能已有审计行，按 action 精确断言。
	var oldLeft, freshLeft int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action = 'old'`).Scan(&oldLeft); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE action = 'fresh'`).Scan(&freshLeft); err != nil {
		t.Fatal(err)
	}
	if oldLeft != 0 || freshLeft != 1 {
		t.Fatalf("old=%d fresh=%d, want 0/1", oldLeft, freshLeft)
	}
}

// 任务历史保留：只接受 1–3650 天，合法值落库并能被设置缓存读取。
func TestTaskRetentionRange(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	for _, badVal := range []string{"0", "-1", "3651", "abc"} {
		bad := url.Values{"task_retention_days": {badVal}}
		if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(bad.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s days = %d, want 400: %s", badVal, rec.Code, rec.Body.String())
		}
	}

	good := url.Values{"task_retention_days": {"7"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(good.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("7 days = %d: %s", rec.Code, rec.Body.String())
	}
	var stored string
	if err := db.QueryRowContext(context.Background(),
		`SELECT value FROM app_settings WHERE key = 'task_retention_days'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "7" {
		t.Fatalf("stored = %q, want 7", stored)
	}
	st := settings.New(db)
	if err := st.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := st.TaskRetentionDays(); got != 7 {
		t.Fatalf("TaskRetentionDays = %d, want 7", got)
	}

	page := request(h, http.MethodGet, "/admin/settings", nil, cookie, "", false)
	body := page.Body.String()
	for _, want := range []string{
		"<h2>" + settings.GroupTasks + "</h2>",
		`id="setting-task_retention_days"`,
		`name="task_retention_days"`,
		"任务历史保留天数",
		`value="7"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page missing %q", want)
		}
	}
}
