package tests

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/jobs"
	"github.com/your-org/go-web-base/internal/platform/security"
)

// 邮件里下发的初始密码必须与库里的哈希对得上，否则用户收到了密码却登不进去。
func TestUserImportMailPasswordMatchesHash(t *testing.T) {
	db, cfg, srv, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	csv := "username,display_name,email\r\nalice,爱丽丝,alice@example.com\r\n"

	rec := postImportCSV(t, h, c, csrf, csv)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import POST = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", snap.Status)
	}

	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("smtp received %d messages, want 1", len(msgs))
	}
	password := initialPasswordFromMail(t, msgs[0])
	if password == "" {
		t.Fatal("could not extract initial password from invite mail")
	}

	var hash string
	if err := db.QueryRow(`SELECT password_hash FROM users WHERE username = 'alice'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !security.VerifyPassword(hash, password) {
		t.Fatal("password in the invite mail does not match the stored password hash")
	}
}

// initialPasswordFromMail 从一封开通邮件里解出初始密码。正文是 base64 编码，
// 密码只出现在正文里，因此先解正文再匹配"初始密码：xxx"。
func initialPasswordFromMail(t *testing.T, raw string) string {
	t.Helper()
	head, body, ok := strings.Cut(raw, "\r\n\r\n")
	if !ok {
		head, body, ok = strings.Cut(raw, "\n\n")
		if !ok {
			t.Fatalf("invite mail has no header/body separator:\n%s", raw)
		}
	}
	if head == "" {
		t.Fatal("invite mail has empty headers")
	}
	body = strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "")
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("invite body is not base64: %v\n%s", err, raw)
	}
	m := regexp.MustCompile(`初始密码：([^\r\n]+)`).FindSubmatch(decoded)
	if len(m) != 2 {
		t.Fatalf("password line not found in decoded body:\n%s", decoded)
	}
	return strings.TrimSpace(string(m[1]))
}
