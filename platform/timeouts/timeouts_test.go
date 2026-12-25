package timeouts

import "testing"

// 连接层窗口 > 路由预算 > handler 自身预算，任何一环倒挂都会让声明的超时
// 变成永远到不了的纸面数字。
func TestBudgetOrdering(t *testing.T) {
	if !(ServerRead >= ServerWrite && ServerWrite > MaxRoute && MaxRoute > MailTest) {
		t.Fatalf("budget ordering broken: read=%s write=%s route=%s mail=%s",
			ServerRead, ServerWrite, MaxRoute, MailTest)
	}
	if MaxRoute-MailTest < 5*1e9 { // 至少留 5 秒渲染与写响应
		t.Fatalf("mail test budget %s too close to parent %s", MailTest, MaxRoute)
	}
}
