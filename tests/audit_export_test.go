package tests

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/internal/store"
)

// 审计保留只接受 180–3650；低于下限的提交被拒，合法值落库。
func TestAuditRetentionRange(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	bad := url.Values{"audit_retention_days": {"90"}, "site_name": {"GoWeb"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(bad.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("90 days = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	good := url.Values{"audit_retention_days": {"3600"}, "site_name": {"GoWeb"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(good.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("3600 days = %d: %s", rec.Code, rec.Body.String())
	}
	var stored string
	if err := db.QueryRowContext(context.Background(),
		`SELECT value FROM app_settings WHERE key = 'audit_retention_days'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "3600" {
		t.Fatalf("stored = %q, want 3600", stored)
	}
}

// 导出：UTF-8 BOM + CSV 表头；带筛选条件；单元格做公式注入防护。
func TestAuditExportCSV(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	ctx := context.Background()
	if err := store.New(db).CreateAuditLog(ctx, store.CreateAuditLogParams{
		EventType: "system", Module: "audit", Action: "export_probe", Outcome: "success",
		ActorName: "=1+1", Detail: `{"target_name":"=SUM(A1)"}`,
	}); err != nil {
		t.Fatal(err)
	}

	rec := request(h, http.MethodGet, "/admin/audit/export?event_type=system", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, ".csv") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	raw := rec.Body.Bytes()
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Fatalf("missing UTF-8 BOM: % x", raw)
	}

	body := string(raw[3:])
	if !strings.Contains(body, "时间,事件类型,模块,动作,结果") {
		t.Fatalf("missing CSV header: %q", body)
	}
	if !strings.Contains(body, "'=1+1") {
		t.Fatalf("formula prefix not neutralised: %q", body)
	}
	// 只导出了 system 事件，登录审计（authentication）不应混进来。
	reader := csv.NewReader(strings.NewReader(body))
	rows, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	for _, row := range rows[1:] {
		if strings.Contains(strings.Join(row, ","), "登录") {
			t.Fatalf("filter ignored, got authentication row: %v", row)
		}
	}

	// 审计日志自身的导出也要留痕：筛选条件与条数进入 detail。
	var detail, actor string
	if err := db.QueryRowContext(ctx, `SELECT detail, actor_name FROM audit_logs
		WHERE event_type = 'authorization' AND module = 'audit' AND action = 'export'
		ORDER BY id DESC LIMIT 1`).Scan(&detail, &actor); err != nil {
		t.Fatalf("audit export row missing: %v", err)
	}
	if actor != "admin" {
		t.Fatalf("actor = %q, want admin", actor)
	}
	for _, want := range []string{`"event_type":"system"`, `"count":`} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want %s", detail, want)
		}
	}

	var resultDetail, resultOutcome string
	if err := db.QueryRowContext(ctx, `SELECT detail, outcome FROM audit_logs
		WHERE event_type = 'authorization' AND module = 'audit' AND action = 'export_result'
		ORDER BY id DESC LIMIT 1`).Scan(&resultDetail, &resultOutcome); err != nil {
		t.Fatalf("audit export result row missing: %v", err)
	}
	if resultOutcome != "success" || !strings.Contains(resultDetail, `"phase":"written"`) {
		t.Fatalf("result audit = outcome %q detail %q", resultOutcome, resultDetail)
	}
}
