package users

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/mail"
)

// InviteSender 用一份固定的 SMTP 配置投递开通邮件。配置在导入开始时快照，
// 运行期间管理员改 SMTP 设置不会影响这一批；密码只写进邮件正文，不落日志、
// 不进审计。
type InviteSender struct {
	cfg  mail.Config
	site string
	base string
	log  *slog.Logger
}

// NewInviteSender 构造发信器。site 为空时正文里回退为 GoWeb。
func NewInviteSender(cfg mail.Config, site, base string, log *slog.Logger) *InviteSender {
	if log == nil {
		log = slog.Default()
	}
	return &InviteSender{cfg: cfg, site: site, base: base, log: log}
}

// SendInvite 发送一封账号开通通知。
func (s *InviteSender) SendInvite(ctx context.Context, in Invite) error {
	sender, err := mail.NewSMTP(s.cfg)
	if err != nil {
		return err
	}
	site := strings.TrimSpace(s.site)
	if site == "" {
		site = "GoWeb"
	}
	login := s.base
	if login != "" {
		login += "/login"
	} else {
		login = "/login"
	}
	body := fmt.Sprintf(`%s，您好：

管理员已为您开通 %s 账号。

用户名：%s
初始密码：%s

登录地址：%s

首次登录会要求先修改密码。如果这不是您预期的邮件，请联系管理员。

—— %s
`, in.DisplayName, site, in.Username, in.Password, login, site)

	sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// 不记录收件人与正文：正文里有初始密码。
	if err := sender.Send(sendCtx, mail.Message{
		To:      in.To,
		Subject: fmt.Sprintf("【%s】账号已开通", site),
		Text:    body,
	}); err != nil {
		s.log.Error("send invite mail failed", "error", err)
		return fmt.Errorf("邮件发送失败: %w", err)
	}
	return nil
}
