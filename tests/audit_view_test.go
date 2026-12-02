package tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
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
	// 名称已解析时不应再暴露内部 ID。
	if strings.Contains(flat, "#1") {
		t.Fatal("audit page still exposes the internal target id")
	}
}

// 目标账号被删除后，审计仍显示写入时保存的名字，不退回裸 ID。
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
