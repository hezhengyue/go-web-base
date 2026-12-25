// Package mailtest 提供一个只用于测试的最小 SMTP 服务端。它不追求协议完整，
// 只实现 EHLO / STARTTLS / AUTH PLAIN / AUTH LOGIN / MAIL / RCPT / DATA / QUIT，
// 够验证发信链路，重点是能按需开启 STARTTLS 和只声明某一种认证机制。
package mailtest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
)

// Options 描述测试服务器的能力。
type Options struct {
	// StartTLS 为 true 时，EHLO 声明 STARTTLS，并接受 STARTTLS 升级。
	StartTLS bool
	// ImplicitTLS 为 true 时，连接建立后立即进行 TLS 握手（465 的行为），
	// 不声明 STARTTLS：握手完成前没有任何明文命令。
	ImplicitTLS bool
	// AuthMechs 是 EHLO 里声明的认证机制（例如 []string{"PLAIN", "LOGIN"}）。
	// 为空表示不声明任何 AUTH；此时 User/Pass 也应为空。
	AuthMechs []string
	// AuthLine 非空时原样写进 EHLO 的能力行（不含 "250-" 前缀），用于模拟
	// AUTH=PLAIN 这类非标准写法；为空时才使用 AuthMechs。
	AuthLine string
	User     string
	Pass     string
	// DropDataReply 为 true 时，读完 DATA 正文并保存后直接关闭连接，不返回
	// 最终 250；用于模拟"服务器已收下邮件，但确认响应在网络上丢失"。
	DropDataReply bool
}

// Server 是监听在本机回环地址上的假 SMTP 服务端。
type Server struct {
	ln       net.Listener
	opts     Options
	cert     tls.Certificate
	certPEM  []byte
	mu       sync.Mutex
	messages []string
	reject   map[string]bool
	wg       sync.WaitGroup
	closed   bool
}

// Start 在 127.0.0.1 的随机端口启动服务。
func Start(opts Options) (*Server, error) {
	for i := range opts.AuthMechs {
		opts.AuthMechs[i] = strings.ToUpper(strings.TrimSpace(opts.AuthMechs[i]))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, opts: opts, reject: map[string]bool{}}
	if opts.StartTLS || opts.ImplicitTLS {
		cert, certPEM, err := selfSignedCert()
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		s.cert = cert
		s.certPEM = certPEM
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr 返回 host:port。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Port 返回监听端口。
func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// ClientTLSConfig 返回给客户端用于信任本测试服务器证书的配置。
// 仅当 Options.StartTLS 为 true 时有意义。
func (s *Server) ClientTLSConfig() *tls.Config {
	pool := x509.NewCertPool()
	_ = pool.AppendCertsFromPEM(s.certPEM)
	return &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

// RejectRecipient 让指定收件人的 RCPT 返回 550，用于测试回滚。
func (s *Server) RejectRecipient(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reject[strings.ToLower(addr)] = true
}

// Messages 返回收到的完整报文（含头部）。
func (s *Server) Messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.messages))
	copy(out, s.messages)
	return out
}

// Close 停止监听并等待连接结束。
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	_ = s.ln.Close()
	s.wg.Wait()
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			s.handle(conn)
		}()
	}
}

func (s *Server) handle(conn net.Conn) {
	// 隐式 TLS：连接一建立就握手，之后所有对话都在 TLS 里，也不宣告 STARTTLS。
	if s.opts.ImplicitTLS {
		tlsConn := tls.Server(conn, &tls.Config{
			Certificates: []tls.Certificate{s.cert},
			MinVersion:   tls.VersionTLS12,
		})
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
	}
	r := bufio.NewReader(conn)
	write := func(format string, args ...any) {
		_, _ = fmt.Fprintf(conn, format+"\r\n", args...)
	}
	write("220 mailtest ESMTP")
	requireAuth := s.opts.User != ""
	authed := !requireAuth

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			write("250-mailtest")
			if s.opts.StartTLS {
				write("250-STARTTLS")
			}
			if s.opts.AuthLine != "" {
				write("250-" + s.opts.AuthLine)
			} else if len(s.opts.AuthMechs) > 0 {
				write("250-AUTH " + strings.Join(s.opts.AuthMechs, " "))
			}
			write("250 8BITMIME")
		case upper == "STARTTLS" && s.opts.StartTLS:
			write("220 2.0.0 ready to start TLS")
			tlsConn := tls.Server(conn, &tls.Config{
				Certificates: []tls.Certificate{s.cert},
				MinVersion:   tls.VersionTLS12,
			})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			r = bufio.NewReader(tlsConn)
			// SMTP 在 STARTTLS 后重置认证状态。
			authed = !requireAuth
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			token := strings.TrimSpace(line[len("AUTH PLAIN"):])
			raw, _ := base64.StdEncoding.DecodeString(token)
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == s.opts.User && parts[2] == s.opts.Pass {
				authed = true
				write("235 2.7.0 accepted")
			} else {
				write("535 5.7.8 authentication failed")
			}
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			write("334 VXNlcm5hbWU6")
			uLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			ub, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(uLine))
			write("334 UGFzc3dvcmQ6")
			pLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			pb, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(pLine))
			if string(ub) == s.opts.User && string(pb) == s.opts.Pass {
				authed = true
				write("235 2.7.0 accepted")
			} else {
				write("535 5.7.8 authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM"):
			if requireAuth && !authed {
				write("530 5.7.0 authentication required")
				continue
			}
			write("250 ok")
		case strings.HasPrefix(upper, "RCPT TO"):
			addr := strings.Trim(strings.TrimSpace(line[len("RCPT TO:"):]), "<>")
			s.mu.Lock()
			reject := s.reject[strings.ToLower(addr)]
			s.mu.Unlock()
			if reject {
				write("550 5.1.1 no such user")
				continue
			}
			write("250 ok")
		case upper == "DATA":
			write("354 end with .")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" || l == ".\n" {
					break
				}
				// 还原 dot-stuffing。
				l = strings.TrimPrefix(l, ".")
				b.WriteString(l)
			}
			s.mu.Lock()
			s.messages = append(s.messages, b.String())
			s.mu.Unlock()
			if s.opts.DropDataReply {
				return
			}
			write("250 queued")
		case upper == "QUIT":
			write("221 bye")
			return
		case upper == "RSET":
			write("250 ok")
		default:
			write("250 ok")
		}
	}
}

func selfSignedCert() (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "mailtest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return cert, certPEM, nil
}
