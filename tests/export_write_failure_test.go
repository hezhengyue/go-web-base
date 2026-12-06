package tests

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failingWriter struct {
	header http.Header
}

func (w *failingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
func (w *failingWriter) WriteHeader(int)           {}

// 服务端写 CSV 失败时，发起记录已经存在，结果记录必须是 failure/write_failed；
// 不能因为响应头已经设置就把失败吞掉。
func TestExportWriteFailureIsAudited(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := makeSession(t, db, cfg, "admin")

	for _, tc := range []struct {
		path, module string
	}{
		{"/admin/users/export", "users"},
		{"/admin/audit/export", "audit"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.AddCookie(c)
		h.ServeHTTP(&failingWriter{}, req)
		var outcome, detail string
		if err := db.QueryRow(`SELECT outcome, detail FROM audit_logs
			WHERE module = ? AND action = 'export_result' ORDER BY id DESC LIMIT 1`, tc.module).
			Scan(&outcome, &detail); err != nil {
			t.Fatalf("%s: result audit missing: %v", tc.path, err)
		}
		if outcome != "failure" || !strings.Contains(detail, `"phase":"write_failed"`) {
			t.Fatalf("%s: result audit outcome=%q detail=%q", tc.path, outcome, detail)
		}
	}
}
