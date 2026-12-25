package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/web/middleware"
)

// 路由级执行预算必须落在连接层窗口内。历史上导入路由曾登记 10 分钟，
// 而 http.Server 的 ReadTimeout/WriteTimeout 是绝对硬限，那个预算永远
// 到不了；这个测试锁住登记表与常量的关系。
func TestUploadBudgetsFitConnectionWindow(t *testing.T) {
	if maxRouteTimeout >= serverWriteTimeout || maxRouteTimeout > serverReadTimeout {
		t.Fatalf("maxRouteTimeout=%s 必须落在 ReadTimeout=%s / WriteTimeout=%s 内",
			maxRouteTimeout, serverReadTimeout, serverWriteTimeout)
	}
	p, err := buildUploadPolicy(config.Config{
		UploadBodyBytes: 3 << 20,
		ImportBodyBytes: 32 << 20,
	})
	if err != nil {
		t.Fatalf("buildUploadPolicy: %v", err)
	}
	routes := p.Routes()
	if len(routes) != 3 {
		t.Fatalf("登记路由数 = %d, want 3: %+v", len(routes), routes)
	}
	for _, route := range routes {
		if route.Timeout <= 0 || route.Timeout > maxRouteTimeout {
			t.Fatalf("路由 %q 的预算 %s 越界", route.Pattern, route.Timeout)
		}
	}

	// 「测试发信」是 urlencoded 表单，必须拿到 30 秒预算且不放大请求体。
	req := httptest.NewRequest(http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader("to=ops@example.com"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	route, ok := p.Match(req)
	if !ok || !route.AnyBody || route.MaxBytes != 0 || route.Timeout != maxRouteTimeout {
		t.Fatalf("mail/test 登记 = %+v, ok = %v", route, ok)
	}

	// 同一路径前缀下的普通表单不能因为 AnyBody 登记而被误命中。
	plain := httptest.NewRequest(http.MethodPost, "/admin/settings",
		strings.NewReader("site_name=x"))
	plain.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, ok := p.Match(plain); ok {
		t.Fatal("设置页的 urlencoded 表单被误判为上传路由")
	}
}

// 真实的登记表 + 超时中间件：mail/test 的 request context 必须有约 30 秒，
// 而不是普通表单的 10 秒。mail.SMTP.Send 用 ctx.Deadline() 设连接时限，
// 预算不足会把慢 SMTP 稳定地误判成"发送失败"。
func TestMailTestRouteGetsFullRequestBudget(t *testing.T) {
	p, err := buildUploadPolicy(config.Config{
		UploadBodyBytes: 3 << 20,
		ImportBodyBytes: 32 << 20,
	})
	if err != nil {
		t.Fatalf("buildUploadPolicy: %v", err)
	}
	const normal = 10 * time.Second
	var remaining time.Duration
	h := middleware.RequestTimeoutWithUpload(normal, maxRouteTimeout, p)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if d, ok := r.Context().Deadline(); ok {
				remaining = time.Until(d)
			}
		}))

	mailReq := httptest.NewRequest(http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader("to=ops@example.com"))
	mailReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), mailReq)
	if remaining < maxRouteTimeout-time.Second {
		t.Fatalf("mail/test 剩余预算 = %s, want ~%s", remaining, maxRouteTimeout)
	}

	plainReq := httptest.NewRequest(http.MethodPost, "/admin/settings",
		strings.NewReader("site_name=x"))
	plainReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), plainReq)
	if remaining > normal+time.Second {
		t.Fatalf("普通表单剩余预算 = %s, want ~%s", remaining, normal)
	}
}
