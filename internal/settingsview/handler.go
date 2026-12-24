package settingsview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/your-org/go-web-base/internal/platform/ctxutil"
	"github.com/your-org/go-web-base/internal/platform/mail"
	"github.com/your-org/go-web-base/internal/platform/media"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/settings"
	"github.com/your-org/go-web-base/internal/platform/timeouts"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/applayout"
	"github.com/your-org/go-web-base/internal/web/branding"
	"github.com/your-org/go-web-base/internal/web/flash"
	"github.com/your-org/go-web-base/internal/web/httpx"
	"github.com/your-org/go-web-base/internal/web/routes"
)

// mailTestTimeout 取自 timeouts.MailTest：路由层把 request context 放宽到
// timeouts.MaxRoute（30s），这里再设一道更短的 handler 自身上限（20s），
// 留出表单解析、模板渲染与写响应的时间。子预算真能先于父 ctx 到期，
// 而不是一条纸面约束；数值关系由 timeouts 包的测试守住。
const mailTestTimeout = timeouts.MailTest

// errBrandingSave 区分“文件落盘失败”和“设置写库失败”，两者给用户的提示不同。
var errBrandingSave = errors.New("save branding file")

// Handler 提供系统设置的读取、保存与品牌图片上传。
type Handler struct {
	db       *sql.DB
	q        *store.Queries
	st       *settings.Store
	log      *slog.Logger
	brandDir string
	media    *media.Coordinator
}

// New 构建设置页处理器。brandDir 是 <应用目录>/data/media/branding。
// coord 必须与备份、媒体上传共用同一个实例；缺失时直接报错，不能在这里
// 偷偷新建一个孤立协调器（会破坏备份快照与品牌变更之间的一致性）。
func New(db *sql.DB, q *store.Queries, st *settings.Store, log *slog.Logger, brandDir string, coord *media.Coordinator) (*Handler, error) {
	if coord == nil {
		return nil, errors.New("settingsview: 缺少 media.Coordinator，必须由 app 注入共享实例")
	}
	return &Handler{db: db, q: q, st: st, log: log, brandDir: brandDir, media: coord}, nil
}

// Routes 返回设置子路由。
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/settings", h.form)
	mux.HandleFunc("POST /admin/settings", h.save)
	mux.HandleFunc("POST /admin/settings/reset", h.reset)
	mux.HandleFunc("POST /admin/settings/mail/test", h.mailTest)
	return mux
}

// mailTest 用当前保存的 SMTP 配置发一封测试信。它读的是已保存的配置，
// 不读表单：管理员必须先点「保存设置」，避免出现"测试成功但保存的是旧值"。
func (h *Handler) mailTest(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	to := strings.TrimSpace(r.PostFormValue("to"))
	if err := security.ValidateEmail(to); err != nil || to == "" {
		h.renderForm(w, r, http.StatusBadRequest, h.st.Items(), to, "请填写有效的收件邮箱")
		return
	}
	cfg, ok := h.st.SMTPConfig()
	if !ok {
		h.renderForm(w, r, http.StatusBadRequest, h.st.Items(), to, "邮件服务未配置或未启用，请先保存 SMTP 配置")
		return
	}
	sender, err := mail.NewSMTP(cfg)
	if err != nil {
		h.renderForm(w, r, http.StatusBadRequest, h.st.Items(), to, "SMTP 配置不完整："+err.Error())
		return
	}
	// 父 ctx 由 UploadPolicy 的 AnyBody 登记放宽到 30 秒。之前这条路由走
	// 普通表单的 10 秒预算，而 SMTP.Send 用 ctx.Deadline() 设连接时限、ctx
	// 取消时主动关连接，慢服务器一定在 10 秒被误判成"发送失败"。
	ctx, cancel := context.WithTimeout(r.Context(), mailTestTimeout)
	defer cancel()
	if err := sender.Send(ctx, mail.Message{
		To:      to,
		Subject: "SMTP 测试邮件",
		Text:    "这是一封来自 GoWeb 的测试邮件。收到它说明 SMTP 配置可用。\n",
	}); err != nil {
		h.log.Error("send test mail", "error", err)
		h.renderForm(w, r, http.StatusBadGateway, h.st.Items(), to, "测试邮件发送失败："+err.Error())
		return
	}
	flash.Set(w, "mail_test_sent", ctxutil.Session(r.Context()).SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	h.renderForm(w, r, http.StatusOK, h.st.Items(), "", "")
}

// renderForm 统一渲染整页表单。校验失败时把用户刚提交的值带回输入框，
// 避免改了一大段后因为一个小错误被清空。
func (h *Handler) renderForm(w http.ResponseWriter, r *http.Request, status int, items []settings.Item, mailTestTo, message string) {
	s := ctxutil.Session(r.Context())
	view := Form(s.CSRF, items, s.HasPermission("settings:write"), message, mailTestTo)
	if err := httpx.RenderOr500(w, r, status, applayout.Page("系统设置", r.URL.Path, s, view)); err != nil {
		h.log.Error("render settings", "error", err)
	}
}

// submittedItems 覆盖表单里真实提交的值，未提交项保持当前值。
func submittedItems(items []settings.Item, form url.Values) []settings.Item {
	for i := range items {
		if !form.Has(items[i].Key) {
			continue
		}
		switch items[i].Kind {
		case settings.KindBool:
			// 隐藏字段 0 + 勾选的 1：取最后一个才是用户的真实选择。
			if vs := form[items[i].Key]; len(vs) > 0 {
				items[i].Value = vs[len(vs)-1]
			}
		case settings.KindClassList:
			// 空隐藏字段 + 多个勾选值：拼成逗号串，重渲染时四个复选框才不会全丢。
			items[i].Value = strings.Join(form[items[i].Key], ",")
		default:
			items[i].Value = form.Get(items[i].Key)
		}
	}
	return items
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	// 设置页是一张 multipart 表单：选中的 Logo / 图标和文字配置一起提交。
	// 兼容旧的 urlencoded 调用方（测试和只改文字的表单），不能让它们 400。
	isMultipart := httpx.IsMultipartForm(r)
	if isMultipart {
		if !httpx.ParseMultipartForm(w, r, 8<<20) {
			return
		}
	} else {
		if !httpx.ParseForm(w, r) {
			return
		}
	}
	values := make(map[string]string, len(settings.Definitions()))
	for _, d := range settings.Definitions() {
		if d.Kind == settings.KindImage {
			// 图片项不是普通文本：文件名由下面的保存流程生成，不能直接信任表单。
			continue
		}
		// 只处理表单里真实提交的键：settings.Update 把“留空”解释为恢复默认值，
		// 如果把未提交项按空串塞进去，将来分页面保存时会误清其他页的配置。
		// 开关项：模板里隐藏字段先提交 0、勾选的复选框随后提交 1，取最后一个值。
		if d.Kind == settings.KindBool {
			if vs := r.PostForm[d.Key]; len(vs) > 0 {
				values[d.Key] = vs[len(vs)-1]
			}
		} else if d.Kind == settings.KindClassList {
			// 页面用空隐藏字段标记「这一项被提交了」：全部取消勾选时，
			// 拼接结果为空串，交给 Update 报「至少勾选一类」；表单没带
			// 这一项（例如只更新单个配置）时保持原值不动。
			if r.PostForm.Has(d.Key) {
				values[d.Key] = strings.Join(r.PostForm[d.Key], ",")
			}
		} else if r.PostForm.Has(d.Key) {
			values[d.Key] = r.PostFormValue(d.Key)
		}
	}

	type brandingChange struct {
		key     string
		old     string
		clear   bool
		data    []byte
		ext     string
		newName string
	}
	fail := func(message string) {
		h.renderForm(w, r, http.StatusBadRequest, submittedItems(h.st.Items(), r.PostForm), "", message)
	}

	// 先把所有图片校验完，再统一落盘和写库：两个图片同时提交时，任意一个
	// 校验失败都不应该让另一个先写进去。
	changes := make([]brandingChange, 0, 2)
	for _, d := range settings.Definitions() {
		if d.Kind != settings.KindImage {
			continue
		}
		change := brandingChange{key: d.Key, old: h.st.Get(d.Key)}
		if r.PostFormValue(d.Key+"_clear") == "1" {
			// 清除标记优先于同批次的文件选择；界面脚本会把两者做成互斥。
			change.clear = true
			values[d.Key] = ""
			changes = append(changes, change)
			continue
		}
		if !isMultipart {
			continue
		}

		file, header, err := r.FormFile(d.Key + "_file")
		if err != nil {
			if errors.Is(err, http.ErrMissingFile) {
				continue
			}
			fail("读取上传文件失败")
			return
		}
		data, err := io.ReadAll(io.LimitReader(file, d.MaxBytes+1))
		file.Close()
		if err != nil {
			fail("读取上传文件失败")
			return
		}
		if int64(len(data)) > d.MaxBytes {
			fail(fmt.Sprintf("%s不能超过 %s", d.Label, humanSize(d.MaxBytes)))
			return
		}
		// SVG 只靠文件开头或后缀都无法证明内容安全，直接拒绝新上传；
		// 单独给出提示，不要和“不认识的格式”混成一句。
		if strings.EqualFold(filepath.Ext(header.Filename), ".svg") {
			fail("不再支持 SVG 上传，请使用 PNG、JPEG、WebP 或 ICO 图片")
			return
		}
		ext := branding.NormalizeExt(header.Filename)
		if ext == "" {
			fail("只支持 PNG / JPG / WebP / ICO 图片")
			return
		}
		if err := validateImageData(ext, data); err != nil {
			fail(err.Error())
			return
		}
		change.data = data
		change.ext = ext
		changes = append(changes, change)
	}

	// 文件落盘、数据库引用更新、旧文件删除必须在同一个媒体独占锁内完成：
	// 备份持共享锁期间看不到“数据库已指向新图但旧图已删”的中间状态。
	err := h.media.Mutate(func() error {
		saved := make([]string, 0, len(changes))
		cleanup := func() {
			for _, savedName := range saved {
				branding.Remove(h.brandDir, savedName)
			}
		}
		// 旧文件名以锁内的数据库值为准，不能用请求开始时读到的缓存：
		// 两个管理员并发保存时，否则可能删掉别人刚换上的文件。
		current, err := h.currentImageNames(r.Context())
		if err != nil {
			return err
		}
		for i := range changes {
			changes[i].old = current[changes[i].key]
		}
		for i := range changes {
			if changes[i].clear {
				continue
			}
			prefix := "logo"
			if changes[i].key == "site_favicon" {
				prefix = "favicon"
			}
			name, err := branding.Save(h.brandDir, prefix, changes[i].ext, changes[i].data)
			if err != nil {
				cleanup()
				return fmt.Errorf("%w: %v", errBrandingSave, err)
			}
			changes[i].newName = name
			values[changes[i].key] = name
			saved = append(saved, name)
		}

		if _, err := settings.Update(r.Context(), h.db, h.q, h.log, values, h.actor(r)); err != nil {
			// 设置没写进去就把刚落的文件删掉，别留下孤儿文件。
			cleanup()
			return err
		}
		// 只有设置写成功后才删旧文件；新图先落盘，任何一步失败都还能用旧图。
		for _, change := range changes {
			if change.old != "" && change.old != change.newName {
				branding.Remove(h.brandDir, change.old)
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errBrandingSave) {
			h.log.Error("save branding file", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "图片保存失败，请检查 data 目录写权限")
			return
		}
		if errors.Is(err, settings.ErrInvalidSetting) {
			h.renderForm(w, r, http.StatusBadRequest, submittedItems(h.st.Items(), r.PostForm), "", err.Error())
			return
		}
		h.log.Error("save settings", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	h.applySettings(r.Context())
	flash.Set(w, "settings_saved", ctxutil.Session(r.Context()).SecureCookie)
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/admin/settings")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// reset 删除已登记的配置项，让所有设置回到代码默认值。
func (h *Handler) reset(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	s := ctxutil.Session(r.Context())
	// 恢复默认会清掉图标配置，磁盘上的文件也要一起删，避免留下永远找不到
	// 引用的孤儿文件。和上传一样放在媒体独占锁里，备份不会看到半套状态。
	err := h.media.Mutate(func() error {
		current, err := h.currentImageNames(r.Context())
		if err != nil {
			return err
		}
		oldLogo, oldFavicon := current["site_logo"], current["site_favicon"]
		if _, err := settings.ResetDefaults(r.Context(), h.db, h.q, h.log, h.actor(r)); err != nil {
			return err
		}
		branding.Remove(h.brandDir, oldLogo)
		branding.Remove(h.brandDir, oldFavicon)
		return nil
	})
	if err != nil {
		h.log.Error("reset settings", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	h.applySettings(r.Context())
	flash.Set(w, "settings_reset", s.SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// currentImageNames 读取数据库中的当前图片文件名。调用方必须已经持有媒体
// 独占锁，否则并发保存仍会交错。
func (h *Handler) currentImageNames(ctx context.Context) (map[string]string, error) {
	rows, err := h.q.ListSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, 2)
	for _, row := range rows {
		if row.Key == "site_logo" || row.Key == "site_favicon" {
			out[row.Key] = row.Value
		}
	}
	return out, nil
}

// applySettings 刷新设置缓存。布局等订阅方由 settings.Store 的 notify 统一
// 更新，处理程序不再重复推送站点名称或品牌资源。
func (h *Handler) applySettings(ctx context.Context) {
	if err := h.st.Load(ctx); err != nil {
		h.log.Error("refresh settings cache", "error", err)
	}
}

// validateImageData 按后缀做基本的「文件内容对不对版」检查，挡住把改后缀
// 的任意文件塞进 data/media/branding 的情况。SVG 是主动放弃的格式：只检查
// 文本开头无法证明安全，Base 不再接收新上传；已有 SVG 仍按原 MIME 提供。
func validateImageData(ext string, data []byte) error {
	if len(data) == 0 {
		return errors.New("上传的文件是空的")
	}
	detected := http.DetectContentType(data)
	switch ext {
	case ".svg":
		return errors.New("不再支持 SVG 上传，请使用 PNG、JPEG、WebP 或 ICO")
	case ".png":
		if detected != "image/png" {
			return errors.New("PNG 文件内容无法识别")
		}
	case ".jpg", ".jpeg":
		if detected != "image/jpeg" {
			return errors.New("JPEG 文件内容无法识别")
		}
	case ".webp":
		if detected != "image/webp" {
			return errors.New("WebP 文件内容无法识别")
		}
	case ".ico":
		if len(data) < 4 || !(data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0) {
			return errors.New("ICO 文件内容无法识别")
		}
	default:
		return errors.New("文件内容不是有效的图片")
	}
	return nil
}

func humanSize(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%dMB", n>>20)
	}
	return fmt.Sprintf("%dKB", n>>10)
}

func (h *Handler) actor(r *http.Request) settings.Actor {
	s := ctxutil.Session(r.Context())
	return settings.Actor{
		ID: s.UserID, Name: s.Username, IP: ctxutil.ClientIP(r.Context()),
		UserAgent: r.UserAgent(), RequestID: ctxutil.RequestID(r.Context()),
	}
}
