package tests

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// 发件人地址和站点地址在保存时就校验，不能等到第一次发信才炸。
func TestMailSettingsRejectBadAddresses(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")

	rec := request(h, http.MethodPost, "/admin/settings",
		strings.NewReader(url.Values{"smtp_from": {"not-an-email"}}.Encode()), c, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad smtp_from = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "发件人地址") {
		t.Fatal("error page does not name the offending field")
	}

	rec = request(h, http.MethodPost, "/admin/settings",
		strings.NewReader(url.Values{"site_base_url": {"ftp://gw.example.com"}}.Encode()), c, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad site_base_url = %d, want 400", rec.Code)
	}

	// 合法的值会被去掉结尾斜杠后落库。
	rec = request(h, http.MethodPost, "/admin/settings",
		strings.NewReader(url.Values{"site_base_url": {"https://gw.example.com/"}}.Encode()), c, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("good site_base_url = %d", rec.Code)
	}
	var stored string
	if err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'site_base_url'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "https://gw.example.com" {
		t.Fatalf("site_base_url stored = %q", stored)
	}
}

// 「测试发信」读的是已保存的配置，发出去要真的到达 SMTP。
func TestMailTestEndpoint(t *testing.T) {
	db, cfg, srv, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")

	rec := request(h, http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader(url.Values{"to": {"ops@example.com"}}.Encode()), c, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("mail test = %d %s", rec.Code, rec.Body.String())
	}
	msgs := srv.Messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "ops@example.com") {
		t.Fatalf("test mail not delivered: %+v", msgs)
	}

	// 收件人非法：不发信，页面给出原因。
	rec = request(h, http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader(url.Values{"to": {"bad"}}.Encode()), c, csrf, false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "有效的收件邮箱") {
		t.Fatalf("bad recipient = %d, want 400 with hint", rec.Code)
	}
	if len(srv.Messages()) != 1 {
		t.Fatal("invalid recipient still triggered a send")
	}
}
