// Package mail 是模板内置的最小 SMTP 发信能力：纯文本正文、单个收件人、
// 明确支持隐式 TLS 与 STARTTLS 两种安全方式。
//
// 设计取舍：
//   - 不引入第三方邮件库，也不实现完整的 MIME 与附件。模板只需要"发一封
//     账号开通通知"，复杂邮件交给业务自己接 SDK。
//   - 安全模式由端口决定：465 走隐式 TLS，其它端口必须 STARTTLS。服务器
//     不支持 STARTTLS 且不是本机地址时直接报错，不降级成明文。
//   - 不在任何日志里输出密码；错误信息只带服务器返回的状态码与阶段。
package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"strings"
	"time"
)

// Config 是 SMTP 连接参数。零值不可用，必须经过 Validate。
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	// From 是信封发件人，也是邮件头 From 里的地址。
	From string
	// FromName 是显示名，可为空。
	FromName string
}

// Validate 在建立连接之前拒绝明显错误的配置。
func (c Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("SMTP 服务器地址未配置")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return errors.New("SMTP 端口不合法")
	}
	if strings.TrimSpace(c.From) == "" {
		return errors.New("发件人地址未配置")
	}
	if strings.ContainsAny(c.From+c.FromName, "\r\n") {
		return errors.New("发件人信息不能包含换行")
	}
	if strings.Contains(c.From, " ") {
		return errors.New("发件人地址不能包含空格")
	}
	if c.Username != "" && c.Password == "" {
		return errors.New("配置了 SMTP 用户名但没有密码")
	}
	return nil
}

// Message 是一封待发送的纯文本邮件。
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender 是发信接口，测试用假实现替换。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// SMTP 是 Sender 的 SMTP 实现。
type SMTP struct {
	cfg     Config
	timeout time.Duration
	// tlsConfig 是测试注入的 TLS 配置；生产为 nil，按主机名严格校验证书。
	// 只在同包的测试里设置，不通过公开 API 暴露。
	tlsConfig *tls.Config
	// forceImplicitTLS 是测试钩子：隐式 TLS 由端口 465 决定，而测试服务器只能
	// 监听随机端口，用它验证 465 那条代码路径，不改生产行为。
	forceImplicitTLS bool
}

// NewSMTP 校验配置并返回客户端。配置错误在启动阶段暴露，而不是等到发第一封信。
func NewSMTP(cfg Config) (*SMTP, error) {
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.From = strings.TrimSpace(cfg.From)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &SMTP{cfg: cfg, timeout: 20 * time.Second}, nil
}

// ErrDeliveryUnknown 表示邮件正文和结束标记已经提交给服务器，但没有拿到
// 对整封邮件的明确最终响应（网络中断、超时、连接被取消等）。此时邮件可能
// 已经投递成功，调用方不能按"发送失败"直接回滚账号。
var ErrDeliveryUnknown = errors.New("邮件投递结果未知")

// Send 建立一次连接发送一封邮件。不连接池化：账号导入的场景是每分钟几十封，
// 每次重连最简单，也不会把半死连接留到下一次。
func (s *SMTP) Send(ctx context.Context, msg Message) error {
	if msg.To == "" || strings.ContainsAny(msg.To, "\r\n \t<>") {
		return errors.New("收件人地址为空或不合法")
	}
	raw, err := buildMessage(s.cfg, msg)
	if err != nil {
		return err
	}
	conn, err := s.dial(ctx)
	if err != nil {
		return fmt.Errorf("连接邮件服务器失败: %w", err)
	}
	defer conn.Close()
	// ctx 取消（服务停止）只 cancel 不会打断已经阻塞在 Read/Write 上的调用，
	// 只能等连接 deadline 到点。主动关连接能把阻塞的读写立刻唤醒，后台导入
	// 才能及时退出，而不是卡满整条超时。
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(s.timeout))
	}

	c := &client{conn: conn, r: bufio.NewReader(conn)}
	if _, _, err := c.read(); err != nil {
		return fmt.Errorf("读取服务器问候失败: %w", err)
	}
	caps, err := c.ehlo()
	if err != nil {
		return err
	}
	host := s.cfg.Host
	if !s.implicitTLS() {
		if _, ok := caps["STARTTLS"]; ok {
			if err := c.startTLS(host, s.tlsConfigFor(host)); err != nil {
				return err
			}
			if caps, err = c.ehlo(); err != nil {
				return err
			}
		} else if !isLoopback(host) {
			return errors.New("邮件服务器不支持 STARTTLS，已拒绝以明文发送凭据")
		}
	}
	if s.cfg.Username != "" {
		if err := c.auth(s.cfg.Username, s.cfg.Password, caps); err != nil {
			return err
		}
	}
	if err := c.cmd("MAIL FROM:<" + s.cfg.From + ">"); err != nil {
		return fmt.Errorf("MAIL FROM 被拒绝: %w", err)
	}
	if err := c.cmd("RCPT TO:<" + msg.To + ">"); err != nil {
		return fmt.Errorf("RCPT TO 被拒绝: %w", err)
	}
	// DATA 的正常响应是 354（中间态），不能用 2xx 判断。
	if _, err := c.write("DATA"); err != nil {
		return fmt.Errorf("发送 DATA 失败: %w", err)
	}
	if code, text, err := c.read(); err != nil {
		return fmt.Errorf("读取 DATA 响应失败: %w", err)
	} else if code != 354 {
		return fmt.Errorf("DATA 被拒绝: %d %s", code, text)
	}
	// 正文必须写 c.conn：STARTTLS 成功后 c.conn 已经换成 TLS 连接，写原始
	// conn 会绕过 TLS 把明文正文送出去。
	if _, err := c.conn.Write(dotStuff(raw)); err != nil {
		return fmt.Errorf("写入邮件正文失败: %w", err)
	}
	if _, err := c.write("."); err != nil {
		// 结束标记可能已经送达，服务器可能把它当成一封完整邮件收下；这里
		// 无法区分"完全没写出去"和"写出去但响应丢了"，统一定义为结果未知。
		return fmt.Errorf("提交邮件结束标记失败: %w: %v", ErrDeliveryUnknown, err)
	}
	code, text, err := c.read()
	if err != nil {
		// DATA 结束标记提交后连接中断/超时：服务器可能已经入队，也可能没有。
		return fmt.Errorf("等待邮件最终确认失败: %w: %v", ErrDeliveryUnknown, err)
	}
	if code != 250 {
		// 服务器给出了明确的非 2xx 响应，可以确认这封邮件没有被接收。
		return fmt.Errorf("服务器未接受邮件: %d %s", code, text)
	}
	_ = c.cmd("QUIT")
	return nil
}

func (s *SMTP) implicitTLS() bool { return s.forceImplicitTLS || s.cfg.Port == 465 }

func (s *SMTP) dial(ctx context.Context) (net.Conn, error) {
	d := &net.Dialer{Timeout: s.timeout}
	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprint(s.cfg.Port))
	if s.implicitTLS() {
		td := &tls.Dialer{
			NetDialer: d,
			Config:    s.tlsConfigFor(s.cfg.Host),
		}
		return td.DialContext(ctx, "tcp", addr)
	}
	return d.DialContext(ctx, "tcp", addr)
}

// tlsConfigFor 返回发信用的 TLS 配置：生产严格按主机名校验证书并强制
// TLS 1.2；测试可通过 s.tlsConfig 注入自定义根证书。
func (s *SMTP) tlsConfigFor(host string) *tls.Config {
	base := s.tlsConfig
	if base == nil {
		base = &tls.Config{}
	} else {
		base = base.Clone()
	}
	if base.ServerName == "" {
		base.ServerName = host
	}
	if base.MinVersion == 0 {
		base.MinVersion = tls.VersionTLS12
	}
	return base
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// client 是一个只覆盖发信所需命令的 SMTP 会话。
type client struct {
	conn net.Conn
	r    *bufio.Reader
}

func (c *client) write(line string) (int, error) {
	return c.conn.Write([]byte(line + "\r\n"))
}

// read 读取一条（可能是多行的）响应，返回状态码与拼接后的文本。
func (c *client) read() (int, string, error) {
	var text strings.Builder
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return 0, "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) < 3 {
			return 0, "", fmt.Errorf("响应格式不正确: %q", line)
		}
		code := 0
		if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
			return 0, "", fmt.Errorf("响应格式不正确: %q", line)
		}
		if len(line) > 4 {
			if text.Len() > 0 {
				text.WriteString(" ")
			}
			text.WriteString(line[4:])
		}
		// "250-" 表示还有后续行，"250 " 表示结束。
		if len(line) > 3 && line[3] == '-' {
			continue
		}
		return code, text.String(), nil
	}
}

func (c *client) cmd(line string) error {
	if _, err := c.write(line); err != nil {
		return err
	}
	code, text, err := c.read()
	if err != nil {
		return err
	}
	if code < 200 || code > 299 {
		return fmt.Errorf("%d %s", code, text)
	}
	return nil
}

// addCapability 解析一行 EHLO 能力。重点是把 AUTH=PLAIN 这类非标准写法
// 规范成 AUTH 能力，否则后续只查 caps["AUTH"] 会取不到机制；多行 AUTH
// 需要合并而不是后一行覆盖前一行。
func addCapability(caps map[string]string, capText string) {
	capText = strings.TrimSpace(capText)
	upper := strings.ToUpper(capText)
	if strings.HasPrefix(upper, "AUTH=") {
		capText = "AUTH " + capText[len("AUTH="):]
	}
	name, value, _ := strings.Cut(capText, " ")
	key := strings.ToUpper(name)
	value = strings.TrimSpace(value)
	if key == "AUTH" && caps[key] != "" && value != "" {
		value = caps[key] + " " + value
	}
	caps[key] = value
}

// ehlo 发送 EHLO 并收集服务器能力，键统一大写。
func (c *client) ehlo() (map[string]string, error) {
	if _, err := c.write("EHLO localhost"); err != nil {
		return nil, err
	}
	caps := map[string]string{}
	var lastCode int
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) < 3 {
			return nil, fmt.Errorf("EHLO 响应格式不正确: %q", line)
		}
		code := 0
		_, _ = fmt.Sscanf(line[:3], "%d", &code)
		if code != 250 {
			return nil, fmt.Errorf("EHLO 被拒绝: %s", line)
		}
		lastCode = code
		if len(line) > 4 {
			addCapability(caps, line[4:])
		}
		if len(line) > 3 && line[3] == '-' {
			continue
		}
		break
	}
	if lastCode != 250 {
		return nil, errors.New("EHLO 未完成")
	}
	return caps, nil
}

func (c *client) startTLS(host string, cfg *tls.Config) error {
	if err := c.cmd("STARTTLS"); err != nil {
		return fmt.Errorf("STARTTLS 被拒绝: %w", err)
	}
	// c.conn 从明文 TCP 换成 TLS 连接后，所有后续读写都必须走 c.conn。
	tlsConn := tls.Client(c.conn, cfg)
	if err := tlsConn.Handshake(); err != nil {
		return fmt.Errorf("TLS 握手失败: %w", err)
	}
	c.conn = tlsConn
	c.r = bufio.NewReader(tlsConn)
	return nil
}

// auth 按服务器声明的 AUTH 能力选择认证方式：优先 PLAIN，其次 LOGIN。
// 没有声明任何机制时明确报错，不默认尝试 PLAIN。
func (c *client) auth(user, pass string, caps map[string]string) error {
	mechs := parseAuthMechs(caps["AUTH"])
	if len(mechs) == 0 {
		return errors.New("邮件服务器未声明任何认证机制")
	}
	switch chooseAuthMech(mechs) {
	case "PLAIN":
		token := base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + pass))
		if _, err := c.write("AUTH PLAIN " + token); err != nil {
			return err
		}
		if code, text, err := c.read(); err != nil {
			return fmt.Errorf("读取 AUTH PLAIN 响应失败: %w", err)
		} else if code != 235 {
			return fmt.Errorf("SMTP 认证失败: %d %s", code, text)
		}
		return nil
	case "LOGIN":
		return c.authLogin(user, pass)
	default:
		return fmt.Errorf("邮件服务器支持的认证机制不受支持: %s", strings.Join(mechs, " "))
	}
}

// chooseAuthMech 固定选择顺序：PLAIN 优先，LOGIN 其次，其余机制不尝试。
func chooseAuthMech(mechs []string) string {
	for _, want := range []string{"PLAIN", "LOGIN"} {
		for _, m := range mechs {
			if m == want {
				return want
			}
		}
	}
	return ""
}

// authLogin 走 AUTH LOGIN 的挑战-应答：AUTH LOGIN → 334 → 用户名 → 334 →
// 密码 → 235。334 是正常的中间态，不能用只接受 2xx 的 cmd 读取。
func (c *client) authLogin(user, pass string) error {
	if _, err := c.write("AUTH LOGIN"); err != nil {
		return err
	}
	if code, text, err := c.read(); err != nil {
		return fmt.Errorf("读取 AUTH LOGIN 挑战失败: %w", err)
	} else if code != 334 {
		return fmt.Errorf("SMTP AUTH LOGIN 未进入挑战: %d %s", code, text)
	}
	if _, err := c.write(base64.StdEncoding.EncodeToString([]byte(user))); err != nil {
		return err
	}
	if code, text, err := c.read(); err != nil {
		return fmt.Errorf("读取 SMTP 用户名响应失败: %w", err)
	} else if code != 334 {
		return fmt.Errorf("SMTP 用户名未被接受: %d %s", code, text)
	}
	if _, err := c.write(base64.StdEncoding.EncodeToString([]byte(pass))); err != nil {
		return err
	}
	if code, text, err := c.read(); err != nil {
		return fmt.Errorf("读取 SMTP 密码响应失败: %w", err)
	} else if code != 235 {
		return fmt.Errorf("SMTP 认证失败: %d %s", code, text)
	}
	return nil
}

// parseAuthMechs 把 "PLAIN LOGIN" 这类能力值拆成独立的大写机制集合。
func parseAuthMechs(value string) []string {
	fields := strings.Fields(strings.ToUpper(value))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f == "=" {
			// "AUTH=" 表示服务器愿意列出机制，客户端应再发 EHLO AUTH 询问；
			// 这里不支持二次询问，直接忽略即可。
			continue
		}
		out = append(out, f)
	}
	return out
}

// buildMessage 组装纯文本邮件：中文主题按 RFC 2047 编码，正文 base64。
func buildMessage(cfg Config, msg Message) ([]byte, error) {
	if strings.ContainsAny(msg.Subject, "\r\n") {
		return nil, errors.New("邮件主题不能包含换行")
	}
	from := "<" + cfg.From + ">"
	if cfg.FromName != "" {
		from = mime.QEncoding.Encode("utf-8", cfg.FromName) + " " + from
	}
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: <" + msg.To + ">\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", msg.Subject) + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	body := base64.StdEncoding.EncodeToString([]byte(normaliseCRLF(msg.Text)))
	for len(body) > 76 {
		b.WriteString(body[:76] + "\r\n")
		body = body[76:]
	}
	b.WriteString(body + "\r\n")
	return []byte(b.String()), nil
}

func normaliseCRLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// dotStuff 按 RFC 5321 给行首的点加一个点，并保证以 CRLF 结尾。
func dotStuff(raw []byte) []byte {
	s := strings.TrimSuffix(normaliseCRLF(string(raw)), "\r\n")
	var b strings.Builder
	for _, line := range strings.Split(s, "\r\n") {
		if strings.HasPrefix(line, ".") {
			b.WriteString(".")
		}
		b.WriteString(line + "\r\n")
	}
	return []byte(b.String())
}
