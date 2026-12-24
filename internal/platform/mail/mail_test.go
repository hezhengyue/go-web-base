package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/mail/mailtest"
)

func TestConfigValidate(t *testing.T) {
	bad := []Config{
		{Port: 587, From: "a@example.com"},                                    // 缺 host
		{Host: "smtp.example.com", Port: 0, From: "a@example.com"},            // 缺端口
		{Host: "smtp.example.com", Port: 70000, From: "a@b.com"},              // 端口越界
		{Host: "smtp.example.com", Port: 587},                                 // 缺发件人
		{Host: "smtp.example.com", Port: 587, From: "bad address"},            // 发件人带空格
		{Host: "smtp.example.com", Port: 587, From: "a@b.com", Username: "u"}, // 有用户名没密码
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Fatalf("Config%+v was accepted", c)
		}
	}
	good := Config{Host: "smtp.example.com", Port: 587, From: "a@example.com", Username: "u", Password: "p"}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

// 主题里的中文按 RFC 2047 编码，正文 base64，正文里的换行统一成 CRLF。
func TestBuildMessageEncodesSubjectAndBody(t *testing.T) {
	cfg := Config{Host: "h", Port: 587, From: "noreply@example.com", FromName: "账号通知"}
	raw, err := buildMessage(cfg, Message{To: "u@example.com", Subject: "【站点】账号已开通", Text: "第一行\n第二行"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "Subject: =?utf-8?") {
		t.Fatalf("subject was not RFC 2047 encoded: %q", s)
	}
	if !strings.Contains(s, "Content-Type: text/plain; charset=UTF-8") {
		t.Fatal("missing content type")
	}
	head, body, ok := strings.Cut(s, "\r\n\r\n")
	if !ok {
		t.Fatal("missing header/body separator")
	}
	if strings.Contains(head, "第一行") {
		t.Fatal("body leaked into headers")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", ""))
	if err != nil {
		t.Fatalf("body is not base64: %v", err)
	}
	if string(decoded) != "第一行\r\n第二行" {
		t.Fatalf("decoded body = %q", decoded)
	}
}

// 主题里的换行属于头注入，必须拒绝。
func TestBuildMessageRejectsHeaderInjection(t *testing.T) {
	cfg := Config{Host: "h", Port: 587, From: "a@example.com"}
	if _, err := buildMessage(cfg, Message{To: "u@example.com", Subject: "hi\r\nBcc: x@y.com"}); err == nil {
		t.Fatal("header injection was accepted")
	}
}

func TestSendPlainToLocalServer(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{Host: "127.0.0.1", Port: srv.Port(), From: "noreply@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Send(ctx, Message{To: "user@example.com", Subject: "测试", Text: "你好"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("server received %d messages, want 1", len(msgs))
	}
	if !strings.Contains(msgs[0], "To: <user@example.com>") {
		t.Fatalf("message lost recipient: %q", msgs[0])
	}
}

// 服务器已经收下邮件，但最终 250 丢了：必须报 ErrDeliveryUnknown，而不是
// 普通"发送失败"——调用方不能因此回滚一个可能已经收到密码的账号。
func TestSendReportsUnknownWhenFinalReplyLost(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{DropDataReply: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{Host: "127.0.0.1", Port: srv.Port(), From: "noreply@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = s.Send(ctx, Message{To: "user@example.com", Subject: "测试", Text: "你好"})
	if !errors.Is(err, ErrDeliveryUnknown) {
		t.Fatalf("Send = %v, want ErrDeliveryUnknown", err)
	}
	if msgs := srv.Messages(); len(msgs) != 1 {
		t.Fatalf("server received %d messages, want 1", len(msgs))
	}
}

func TestSendWithAuthPlain(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		AuthMechs: []string{"PLAIN"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Send(ctx, Message{To: "user@example.com", Subject: "s", Text: "t"}); err != nil {
		t.Fatalf("Send with auth: %v", err)
	}
	if len(srv.Messages()) != 1 {
		t.Fatal("message not delivered after auth")
	}
}

func TestSendFailsOnBadPassword(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		AuthMechs: []string{"PLAIN"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "wrong",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "t"})
	if err == nil || !strings.Contains(err.Error(), "认证失败") {
		t.Fatalf("Send err = %v, want authentication failure", err)
	}
	if len(srv.Messages()) != 0 {
		t.Fatal("message was delivered despite auth failure")
	}
}

// 587 STARTTLS + AUTH PLAIN：验证 STARTTLS 之后正文确实走 TLS 连接，而不是
// 写回最初的明文连接（那会让 tls 层永远等不到 DATA 正文）。
func TestSendSTARTTLSWithAuthPlain(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		StartTLS:  true,
		AuthMechs: []string{"PLAIN"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.tlsConfig = srv.ClientTLSConfig()

	if err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "starttls", Text: "正文走 TLS"}); err != nil {
		t.Fatalf("Send over STARTTLS: %v", err)
	}
	msgs := srv.Messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "To: <user@example.com>") {
		t.Fatalf("STARTTLS message not delivered: %+v", msgs)
	}
	// 正文是 base64，解出来要能对上原文本，证明整封信完整过了一遍 TLS。
	_, body, _ := strings.Cut(msgs[0], "\r\n\r\n")
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", ""))
	if err != nil {
		t.Fatalf("decode STARTTLS body: %v", err)
	}
	if string(decoded) != "正文走 TLS" {
		t.Fatalf("STARTTLS body = %q", decoded)
	}
}

// 只声明 LOGIN 的服务器（不支持 PLAIN）必须能完成认证。
func TestSendSTARTTLSWithAuthLoginOnly(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		StartTLS:  true,
		AuthMechs: []string{"LOGIN"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.tlsConfig = srv.ClientTLSConfig()

	if err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "login", Text: "only login"}); err != nil {
		t.Fatalf("Send with AUTH LOGIN: %v", err)
	}
	if len(srv.Messages()) != 1 {
		t.Fatal("message not delivered via AUTH LOGIN")
	}
}

// 服务器没有声明任何 AUTH 机制时，必须明确报错，不能默认尝试 PLAIN。
func TestAuthRejectsWhenNoMechanismAdvertised(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "t"})
	if err == nil || !strings.Contains(err.Error(), "未声明任何认证机制") {
		t.Fatalf("Send err = %v, want missing-auth-mechanism error", err)
	}
}

// 服务器声明的机制都不支持时，同样要明确报错，而不是 fallback 到 PLAIN。
func TestAuthRejectsUnsupportedMechanism(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		AuthMechs: []string{"XOAUTH2"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "t"})
	if err == nil || !strings.Contains(err.Error(), "不受支持") {
		t.Fatalf("Send err = %v, want unsupported-mechanism error", err)
	}
}

func TestParseAuthMechs(t *testing.T) {
	got := parseAuthMechs("plain LOGIN")
	if len(got) != 2 || got[0] != "PLAIN" || got[1] != "LOGIN" {
		t.Fatalf("parseAuthMechs = %v", got)
	}
}

func TestAddCapabilityAUTHFormats(t *testing.T) {
	cases := []struct{ line, want string }{
		{"AUTH PLAIN LOGIN", "PLAIN LOGIN"},
		{"AUTH=PLAIN", "PLAIN"},
		{"AUTH=LOGIN", "LOGIN"},
		{"AUTH=PLAIN LOGIN", "PLAIN LOGIN"},
		{"auth=plain", "plain"},
	}
	for _, tc := range cases {
		caps := map[string]string{}
		addCapability(caps, tc.line)
		if got := caps["AUTH"]; got != tc.want {
			t.Fatalf("addCapability(%q)[AUTH] = %q, want %q; caps=%v", tc.line, got, tc.want, caps)
		}
		if _, ok := caps["AUTH=PLAIN"]; ok {
			t.Fatalf("addCapability(%q) left an AUTH= key", tc.line)
		}
	}
	// 少数服务器把机制拆成多行，必须合并而不是覆盖。
	caps := map[string]string{}
	addCapability(caps, "AUTH PLAIN")
	addCapability(caps, "AUTH LOGIN")
	if caps["AUTH"] != "PLAIN LOGIN" {
		t.Fatalf("multi-line AUTH = %q", caps["AUTH"])
	}
}

func TestChooseAuthMechPrefersPlain(t *testing.T) {
	cases := []struct{ value, want string }{
		{"PLAIN LOGIN", "PLAIN"},
		{"LOGIN PLAIN", "PLAIN"},
		{"LOGIN", "LOGIN"},
		{"XOAUTH2", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := chooseAuthMech(parseAuthMechs(tc.value)); got != tc.want {
			t.Fatalf("chooseAuthMech(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// 四种 EHLO 写法都必须能完成发信，且不会把 AUTH=PLAIN 整体当成未知能力。
func TestAuthAcceptsAUTHFormats(t *testing.T) {
	for _, line := range []string{"AUTH PLAIN LOGIN", "AUTH=PLAIN", "AUTH=LOGIN", "AUTH=PLAIN LOGIN"} {
		srv, err := mailtest.Start(mailtest.Options{
			AuthLine: line, User: "mailer", Pass: "secret",
		})
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewSMTP(Config{
			Host: "127.0.0.1", Port: srv.Port(),
			Username: "mailer", Password: "secret",
			From: "noreply@example.com",
		})
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		err = s.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "t"})
		srv.Close()
		if err != nil {
			t.Fatalf("EHLO %q: Send err = %v", line, err)
		}
	}
}

// 465 走隐式 TLS，其它端口走 STARTTLS：这个判断按端口做，单独测一遍。
func TestImplicitTLSByPort(t *testing.T) {
	cases := map[int]bool{465: true, 587: false, 25: false, 2525: false}
	for port, want := range cases {
		s, err := NewSMTP(Config{Host: "smtp.example.com", Port: port, From: "a@example.com"})
		if err != nil {
			t.Fatalf("port %d: %v", port, err)
		}
		if got := s.implicitTLS(); got != want {
			t.Fatalf("port %d implicitTLS = %v, want %v", port, got, want)
		}
	}
}

// 465 隐式 TLS：连上就先握手，握手完成后才能看到问候语；认证与正文都在 TLS 里。
// 测试服务器只能监听随机端口，所以用 forceImplicitTLS 打开 465 那条代码路径。
func TestSendImplicitTLS(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{
		ImplicitTLS: true,
		AuthMechs:   []string{"PLAIN"}, User: "mailer", Pass: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{
		Host: "127.0.0.1", Port: srv.Port(),
		Username: "mailer", Password: "secret",
		From: "noreply@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.tlsConfig = srv.ClientTLSConfig()
	s.forceImplicitTLS = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Send(ctx, Message{To: "user@example.com", Subject: "465", Text: "隐式 TLS 正文"}); err != nil {
		t.Fatalf("Send over implicit TLS: %v", err)
	}
	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("server received %d messages, want 1", len(msgs))
	}
	_, body, _ := strings.Cut(msgs[0], "\r\n\r\n")
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", ""))
	if err != nil {
		t.Fatalf("decode implicit-TLS body: %v", err)
	}
	if string(decoded) != "隐式 TLS 正文" {
		t.Fatalf("body = %q", decoded)
	}
}

// 隐式 TLS 的证书校验不能漏：不注入信任链时握手必须失败，邮件不能发出去。
func TestSendImplicitTLSRejectsUntrustedCert(t *testing.T) {
	srv, err := mailtest.Start(mailtest.Options{ImplicitTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	s, err := NewSMTP(Config{Host: "127.0.0.1", Port: srv.Port(), From: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	s.forceImplicitTLS = true
	err = s.Send(context.Background(), Message{To: "user@example.com", Subject: "s", Text: "t"})
	if err == nil {
		t.Fatal("self-signed certificate was accepted")
	}
	if len(srv.Messages()) != 0 {
		t.Fatal("message delivered despite certificate failure")
	}
}

// 服务停止时 ctx 被取消，不能等到连接 deadline：连接要能被立刻打断。
func TestSendUnblocksOnContextCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	defer close(done)
	// 只接受连接、永不回话，模拟"卡住的邮件服务器"。
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				<-done
				_ = c.Close()
			}()
		}
	}()

	s, err := NewSMTP(Config{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err = s.Send(ctx, Message{To: "user@example.com", Subject: "s", Text: "t"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Send succeeded against a silent server")
	}
	// 默认连接超时是 20s；取消必须远早于它返回。
	if elapsed > 5*time.Second {
		t.Fatalf("Send took %s after cancel, want immediate return", elapsed)
	}
}
