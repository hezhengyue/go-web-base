package flash

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 同机多实例时 Cookie 不按端口隔离，flash 名必须带监听端口，
// 否则 A 的提示会被 B 读到并清掉。
func TestUseAddrAppendsPort(t *testing.T) {
	t.Cleanup(func() { UseAddr("") })

	UseAddr("0.0.0.0:8081")
	if got := currentCookieName(); got != "gw_flash_8081" {
		t.Fatalf("cookie name = %q, want gw_flash_8081", got)
	}

	UseAddr("127.0.0.1:24443")
	if got := currentCookieName(); got != "gw_flash_24443" {
		t.Fatalf("cookie name = %q, want gw_flash_24443", got)
	}

	// 空 addr 或没有端口时保留不带后缀的名字（测试、一次性工具）。
	UseAddr("")
	if got := currentCookieName(); got != "gw_flash" {
		t.Fatalf("cookie name = %q, want gw_flash", got)
	}
	UseAddr("example.com")
	if got := currentCookieName(); got != "gw_flash" {
		t.Fatalf("cookie name = %q, want gw_flash", got)
	}
}

// 写入、读取、清除必须使用同一个名字，否则提示永远读不到或清不掉。
func TestSetTakeClearShareCookieName(t *testing.T) {
	t.Cleanup(func() { UseAddr("") })
	UseAddr("127.0.0.1:9001")

	rec := httptest.NewRecorder()
	Set(rec, "settings_saved", false)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "gw_flash_9001" {
		t.Fatalf("set cookies = %+v", cookies)
	}

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(cookies[0])
	if got := Take(r); got != "settings_saved" {
		t.Fatalf("Take = %q", got)
	}

	clearRec := httptest.NewRecorder()
	Clear(clearRec, false)
	cleared := clearRec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].Name != "gw_flash_9001" || cleared[0].MaxAge >= 0 {
		t.Fatalf("clear cookies = %+v", cleared)
	}
}

// 另一个实例端口的提示不能被当前实例读到。
func TestTakeIgnoresOtherInstanceCookie(t *testing.T) {
	t.Cleanup(func() { UseAddr("") })
	UseAddr("127.0.0.1:9002")

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "gw_flash_9001", Value: "settings_saved"})
	if got := Take(r); got != "" {
		t.Fatalf("Take read another instance's flash: %q", got)
	}
}

func TestSetIgnoresUnknownCode(t *testing.T) {
	rec := httptest.NewRecorder()
	Set(rec, "not_a_message", false)
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("unknown code must not set a cookie")
	}
}
