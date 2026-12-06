package tests

import (
	"net/http"
	"strings"
	"testing"
)

// 导出必须先写审计再发数据：审计写失败时不能把 CSV 发给客户端，否则会出现
// "数据已经下载、审计表里没有记录"。用触发器让审计写入失败，验证两个导出
// 入口都拒绝响应。
func TestExportRefusesWhenAuditWriteFails(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	mustExec(t, db, `CREATE TRIGGER fail_audit_insert BEFORE INSERT ON audit_logs
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := makeSession(t, db, cfg, "admin")

	users := request(h, http.MethodGet, "/admin/users/export", nil, c, "", false)
	if users.Code < 500 {
		t.Fatalf("users export status=%d, want 5xx; body=%s", users.Code, users.Body.String())
	}
	if strings.Contains(users.Body.String(), "用户名,") || strings.HasPrefix(users.Body.String(), "\uFEFF") {
		t.Fatalf("users export leaked CSV after audit failure: %q", users.Body.String())
	}

	audit := request(h, http.MethodGet, "/admin/audit/export", nil, c, "", false)
	if audit.Code < 500 {
		t.Fatalf("audit export status=%d, want 5xx; body=%s", audit.Code, audit.Body.String())
	}
	if strings.Contains(audit.Body.String(), "事件类型,") || strings.HasPrefix(audit.Body.String(), "\uFEFF") {
		t.Fatalf("audit export leaked CSV after audit failure: %q", audit.Body.String())
	}

	mustExec(t, db, `DROP TRIGGER fail_audit_insert`)
	ok := request(h, http.MethodGet, "/admin/users/export", nil, c, "", false)
	if ok.Code != http.StatusOK || !strings.HasPrefix(ok.Body.String(), "\uFEFF") {
		t.Fatalf("users export after trigger drop = %d", ok.Code)
	}
}
