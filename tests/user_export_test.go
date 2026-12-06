package tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// 超过上限必须明确拒绝，不能先 COUNT 再 LIMIT 静默截断：导出用"上限 + 1"的
// 单次查询判断，20001 条时直接 400，不写半张表。
func TestUserExportRejectsOverLimit(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	now := time.Now().Unix()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO users
		(username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
		VALUES (?, ?, 'not-a-real-hash', 'active', 0, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	// 默认管理员占 1 行，再补 20000 行正好到上限；多出 1 行就应被拒绝。
	for i := 1; i <= 20000; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("bulk%d", i), "批量", now, now, now,
			fmt.Sprintf("bulk%d@example.com", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := makeSession(t, db, cfg, "admin")

	rec := request(h, http.MethodGet, "/admin/users/export", nil, c, "", false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "超过单次导出上限") {
		t.Fatalf("over-limit export = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

// 上限之内的一次查询要完整导出，并按实际行数写审计（不再依赖单独的 COUNT）。
func TestUserExportAuditCountMatchesRows(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := makeSession(t, db, cfg, "admin")
	rec := request(h, http.MethodGet, "/admin/users/export", nil, c, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d", rec.Code)
	}
	lines := strings.Split(strings.TrimSpace(strings.TrimPrefix(rec.Body.String(), "\uFEFF")), "\n")
	var detail string
	if err := db.QueryRow(`SELECT detail FROM audit_logs
		WHERE module = 'users' AND action = 'export' ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, fmt.Sprintf(`"count":%d`, len(lines)-1)) {
		t.Fatalf("audit detail = %s, want count %d", detail, len(lines)-1)
	}

	// 发起与服务端写出结果必须分成两条，且都带 phase；不能把“开始写响应”
	// 冒充成“导出完成”。
	rows, err := db.Query(`SELECT action, outcome, detail FROM audit_logs
		WHERE module = 'users' AND action IN ('export','export_result') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, outcome, detail string
		if err := rows.Scan(&action, &outcome, &detail); err != nil {
			t.Fatal(err)
		}
		got = append(got, action+"|"+outcome+"|"+detail)
	}
	if len(got) != 2 {
		t.Fatalf("export audit rows = %v, want start + result", got)
	}
	if !strings.Contains(got[0], "export|success|") || !strings.Contains(got[0], `"phase":"started"`) {
		t.Fatalf("start audit = %s", got[0])
	}
	if !strings.Contains(got[1], "export_result|success|") || !strings.Contains(got[1], `"phase":"written"`) {
		t.Fatalf("result audit = %s", got[1])
	}
}
func TestUserExport(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	now := time.Now().Unix()
	mustExec(t, db, `INSERT INTO roles (code, name, description) VALUES ('member', '成员', '')`)
	var roleID int64
	if err := db.QueryRow(`SELECT id FROM roles WHERE code = 'member'`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO users
		(username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
		VALUES ('alice', '爱丽丝', 'not-a-real-hash', 'active', 0, ?, ?, ?, 'alice@example.com')`, now, now, now)
	var aliceID int64
	if err := db.QueryRow(`SELECT id FROM users WHERE username = 'alice'`).Scan(&aliceID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES (?, ?)`, aliceID, roleID)
	mustExec(t, db, `INSERT INTO users
		(username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
		VALUES ('bob', '鲍勃', 'not-a-real-hash', 'disabled', 0, ?, ?, ?, 'bob@example.com')`, now, now, now)

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := makeSession(t, db, cfg, "admin")

	rec := request(h, http.MethodGet, "/admin/users/export", nil, c, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "\uFEFF") {
		t.Fatal("CSV must start with a UTF-8 BOM")
	}
	for _, want := range []string{"ID", "用户名", "显示名", "邮箱", "角色", "状态", "创建时间",
		"alice@example.com", "bob@example.com", "成员", "启用中", "已停用"} {
		if !strings.Contains(body, want) {
			t.Fatalf("export missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "not-a-real-hash") || strings.Contains(body, "password_hash") {
		t.Fatal("export leaked password hash or sensitive column")
	}
	// 报表格式是全量导出：默认管理员（无邮箱、超级管理员）也必须出现。
	if !strings.Contains(body, "admin") {
		t.Fatal("report export dropped the default admin account")
	}

	// 状态筛选要真正生效：只导出启用的用户时不应出现 bob。
	rec = request(h, http.MethodGet, "/admin/users/export?status=active", nil, c, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered export = %d", rec.Code)
	}
	filtered := rec.Body.String()
	if strings.Contains(filtered, "bob@example.com") {
		t.Fatal("status=active filter did not exclude the disabled user")
	}
	if !strings.Contains(filtered, "alice@example.com") {
		t.Fatal("status=active filter lost the active user")
	}

	// 导出要留审计：记录动作、模块与筛选后的条数。
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs
		WHERE module = 'users' AND action = 'export' AND outcome = 'success'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no export audit record was written")
	}

	// 列表页只保留一个「导出」入口，没有额外的迁移导出按钮和说明文字。
	page := request(h, http.MethodGet, "/admin/users", nil, c, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("list page = %d", page.Code)
	}
	html := page.Body.String()
	if !strings.Contains(html, ">导出<") {
		t.Fatal("list page lost the plain export button")
	}
	for _, banned := range []string{"导出可迁移用户", "format=import", "给归档"} {
		if strings.Contains(html, banned) {
			t.Fatalf("list page should not contain %q", banned)
		}
	}
}
