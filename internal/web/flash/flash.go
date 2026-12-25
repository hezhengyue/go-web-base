// Package flash 提供一次性的操作结果提示：写操作成功后写一个短命 cookie，
// 下一次页面渲染时读到并展示一次，然后立刻清掉。
//
// 为什么不用 Session 表：提示只是 UI 反馈，没必要为它加字段、加迁移。
// cookie 里只放内部代码，不放任何用户输入，所以不需要签名。
package flash

import (
	"net"
	"net/http"

	"github.com/your-org/go-web-base/internal/platform/appstate"
)

const cookieNameBase = "gw_flash"

// UseAddr 让 flash cookie 名带上监听端口，例如 gw_flash_8081。
// 同一台机器跑多个进程实例时，A 写入的提示不会被 B 读到并清掉。
// 传空 addr（测试、一次性工具）时保留不带端口的名字。
//
// cookie 名与站点名、品牌、口令策略一起存在 appstate 的整份快照中，
// 由一次原子发布生效，不再有本包独有的可变全局。
func UseAddr(addr string) {
	name := cookieNameBase
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		name = cookieNameBase + "_" + port
	}
	appstate.Update(func(s *appstate.Snapshot) { s.FlashCookieName = name })
}

// currentCookieName 返回当前实例使用的 cookie 名。
func currentCookieName() string {
	if name := appstate.Current().FlashCookieName; name != "" {
		return name
	}
	return cookieNameBase
}

// Notice 是一次性提示的完整信息：文案、语气和自动消失时间。
type Notice struct {
	Text     string
	Tone     string // success / error
	Duration int    // 毫秒；0 表示不自动消失
}

var messages = map[string]string{
	"user_created":           "用户创建成功。新账号首次登录需要先修改密码。",
	"user_created_no_change": "用户创建成功。该账号可直接使用当前密码登录。",
	"profile_saved":          "用户资料已保存。",
	"status_saved":           "账号状态已更新。",
	"user_deleted":           "用户已删除，该账号的登录会话已全部失效。",
	"users_batch_enabled":    "已启用选中的账号。",
	"users_batch_disabled":   "已停用选中的账号，相关登录会话已全部失效。",
	"users_batch_deleted":    "已删除选中的账号。",
	"user_unlocked":          "账号已解锁，可以立即登录。",
	"password_reset":         "密码已重置，该账号的旧会话已全部失效。",
	"role_assigned":          "角色已保存，对该账号立即生效。",
	"role_created":           "角色创建成功。",
	"role_saved":             "角色权限已保存，对该角色下的账号立即生效。",
	"role_deleted":           "角色已删除。",
	"settings_saved":         "系统设置已保存。",
	"settings_reset":         "系统设置已恢复默认值。",
	"mail_test_sent":         "测试邮件已发送，请检查收件箱（也可能在垃圾邮件里）。",
	"password_changed":       "密码修改成功。",
	"backup_deleted":         "备份已删除。",
	"task_cancel_requested":  "已请求取消任务，等待后台任务退出。",
	"task_deleted":           "任务记录已删除。",
}

// Lookup 返回提示的完整信息。成功提示统一 3 秒自动消失。
func Lookup(code string) Notice {
	text := messages[code]
	if text == "" {
		return Notice{}
	}
	return Notice{Text: text, Tone: "success", Duration: 3000}
}

// Message 把代码翻译成文案；未知代码返回空串，页面就不会渲染空提示。
func Message(code string) string {
	return Lookup(code).Text
}

// Set 写入一次性提示。secure 与 Session Cookie 保持一致（生产为 __Host- 时开启）。
func Set(w http.ResponseWriter, code string, secure bool) {
	if Message(code) == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     currentCookieName(),
		Value:    code,
		Path:     "/",
		MaxAge:   60,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

// Take 读取提示代码；没有则返回空串。
func Take(r *http.Request) string {
	c, err := r.Cookie(currentCookieName())
	if err != nil {
		return ""
	}
	return c.Value
}

// Clear 立即让提示 cookie 失效，保证只展示一次。
func Clear(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     currentCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}
