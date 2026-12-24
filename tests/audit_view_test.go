package tests

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/audit"
	"github.com/your-org/go-web-base/internal/store"
)

// 审计页要显示来源 IP，并把「用户 #1」解析成用户名。
func TestAuditListShowsIPAndTargetName(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	var adminID int64
	if err := db.QueryRow(`SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO audit_logs
		(event_type, module, action, outcome, actor_id, actor_name, target_type, target_id, ip, user_agent, request_id, detail, created_at)
		VALUES ('data_change', 'users', 'reset_password', 'success', ?, 'admin', 'user', ?, '203.0.113.9', 'go-test', 'req-1', '{}', ?)`,
		adminID, fmt.Sprint(adminID), time.Now().Unix())

	rec := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit page = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "203.0.113.9") {
		t.Fatal("audit page does not render the source IP")
	}
	flat := strings.Join(strings.Fields(body), " ")
	if !strings.Contains(flat, "用户 admin") {
		t.Fatal("audit page does not resolve target id to username")
	}
	// 「默认」是纯链接，回到无查询串的审计页即清空全部筛选。
	if !strings.Contains(body, `title="清除全部筛选"`) {
		t.Fatal("audit page has no reset-to-default button")
	}
	// 名称已解析时不应再暴露内部 ID。
	if strings.Contains(flat, "#1") {
		t.Fatal("audit page still exposes the internal target id")
	}
}

// 真实写入链路必须把 TargetName 落到 detail 里：白名单漏登记会静默丢掉它，
// 而裸 INSERT 的用例看不出来。
func TestRecorderPersistsTargetName(t *testing.T) {
	db, _ := newDB(t)
	rec := audit.New(store.New(db), nil)
	err := rec.Record(context.Background(), audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "delete", Outcome: audit.OutcomeSuccess,
		ActorID: 1, ActorName: "admin",
		TargetType: "user", TargetID: "999", TargetName: "ghost",
		IP: "203.0.113.12",
		Detail: map[string]any{
			"password": "should-not-be-stored",
			"username": "ghost",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var detail string
	if err := db.QueryRow(`SELECT detail FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"target_name":"ghost"`) {
		t.Fatalf("target_name dropped by detail whitelist: %s", detail)
	}
	if strings.Contains(detail, "should-not-be-stored") {
		t.Fatalf("sensitive value leaked into detail: %s", detail)
	}
}

// 时间范围筛选按天取闭区间：起始日 00:00（含）到结束日次日 00:00（不含）。
func TestAuditListFiltersByDateRange(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	loc := time.Local
	inside := time.Date(2026, 3, 10, 12, 0, 0, 0, loc).Unix()
	outside := time.Date(2026, 3, 20, 12, 0, 0, 0, loc).Unix()
	for i, ts := range []int64{inside, outside} {
		mustExec(t, db, `INSERT INTO audit_logs
			(event_type, module, action, outcome, actor_id, actor_name, target_type, target_id, ip, user_agent, request_id, detail, created_at)
			VALUES ('data_change', 'users', 'update', 'success', 1, ?, 'user', '1', '203.0.113.13', 'go-test', ?, '{}', ?)`,
			fmt.Sprintf("actor-%d", i), fmt.Sprintf("req-range-%d", i), ts)
	}

	rec := request(h, http.MethodGet, "/admin/audit?from=2026-03-09&to=2026-03-11", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit page = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "actor-0") {
		t.Fatal("date range filter dropped the in-range record")
	}
	if strings.Contains(body, "actor-1") {
		t.Fatal("date range filter kept the out-of-range record")
	}
}

// 日期格式错误不能被当成"不过滤"静默放过：列表与导出都必须返回 400，
// 否则用户以为查了某一天，实际拿到全量数据。
func TestAuditRejectsInvalidDateFilter(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	paths := []string{
		"/admin/audit?from=2026-13-40",
		"/admin/audit?to=2026-02-30",
		"/admin/audit?from=2026-03-11&to=2026-03-09",
		"/admin/audit/export?from=2026-13-40",
		"/admin/audit/export?to=2026-02-30",
		"/admin/audit/export?from=2026-03-11&to=2026-03-09",
	}
	for _, path := range paths {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", path, rec.Code)
		}
	}

	// 同一天是合法区间（[当天, 次日)）。
	ok := request(h, http.MethodGet, "/admin/audit?from=2026-03-10&to=2026-03-10", nil, cookie, "", false)
	if ok.Code != http.StatusOK {
		t.Fatalf("same-day range = %d, want 200", ok.Code)
	}
}

func TestAuditKeepsTargetNameAfterUserDeleted(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO audit_logs
		(event_type, module, action, outcome, actor_id, actor_name, target_type, target_id, ip, user_agent, request_id, detail, created_at)
		VALUES ('data_change', 'users', 'disable', 'success', 1, 'admin', 'user', '999', '203.0.113.10', 'go-test', 'req-2', '{"target_name":"ghost"}', ?)`,
		time.Now().Unix())

	rec := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	flat := strings.Join(strings.Fields(rec.Body.String()), " ")
	if !strings.Contains(flat, "用户 ghost") {
		t.Fatal("audit page lost the stored target name")
	}
	if strings.Contains(flat, "#999") {
		t.Fatal("audit page falls back to the internal id")
	}
}
