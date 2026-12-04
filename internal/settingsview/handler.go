package settingsview

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/settings"
	"goweb/internal/store"
	"goweb/internal/web/branding"
	"goweb/internal/web/flash"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

// Handler 提供系统设置的读取、保存与品牌图片上传。
type Handler struct {
	db       *sql.DB
	q        *store.Queries
	st       *settings.Store
	log      *slog.Logger
	brandDir string
}

// New 构建设置页处理器。brandDir 是 <应用目录>/data/branding。
func New(db *sql.DB, q *store.Queries, st *settings.Store, log *slog.Logger, brandDir string) *Handler {
	return &Handler{db: db, q: q, st: st, log: log, brandDir: brandDir}
}

// Routes 返回设置子路由。
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/settings", h.form)
	mux.HandleFunc("POST /admin/settings", h.save)
	mux.HandleFunc("POST /admin/settings/reset", h.reset)
	// 图片上传单独一个 multipart 接口：文件字段和普通文本表单不能混在
	// 一张表单里，否则每次保存文字都要重新上传图片。
	mux.HandleFunc("POST /admin/settings/branding", h.branding)
	return mux
}

func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	h.renderForm(w, r, http.StatusOK, h.st.Items(), "")
}

// renderForm 统一渲染整页表单。校验失败时把用户刚提交的值带回输入框，
// 避免改了一大段后因为一个小错误被清空。
func (h *Handler) renderForm(w http.ResponseWriter, r *http.Request, status int, items []settings.Item, message string) {
	s := ctxutil.Session(r.Context())
	view := Form(s.CSRF, items, s.HasPermission("settings:write"), message)
	if err := httpx.RenderOr500(w, r, status, layouts.Layout("系统设置", r.URL.Path, s, view)); err != nil {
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
	if !httpx.ParseForm(w, r) {
		return
	}
	values := make(map[string]string, len(settings.Definitions()))
	for _, d := range settings.Definitions() {
		// 只处理表单里真实提交的键：settings.Update 把“留空”解释为恢复默认值，
		// 如果把未提交项按空串塞进去，将来分页面保存时会误清其他页的配置。
		// 图片项由独立上传接口写入，不在这张表单里，因此自然不会出现。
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
	if _, err := settings.Update(r.Context(), h.db, h.q, h.log, values, h.actor(r)); err != nil {
		if errors.Is(err, settings.ErrInvalidSetting) {
			h.renderForm(w, r, http.StatusBadRequest, submittedItems(h.st.Items(), r.PostForm), err.Error())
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
	// 引用的孤儿文件。
	oldLogo, oldFavicon := h.st.Get("site_logo"), h.st.Get("site_favicon")
	if _, err := settings.ResetDefaults(r.Context(), h.db, h.q, h.log, h.actor(r)); err != nil {
		h.log.Error("reset settings", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	branding.Remove(h.brandDir, oldLogo)
	branding.Remove(h.brandDir, oldFavicon)
	h.applySettings(r.Context())
	flash.Set(w, "settings_reset", s.SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// applySettings 刷新设置缓存。布局等订阅方由 settings.Store 的 notify 统一
// 更新，处理程序不再重复推送站点名称或品牌资源。
func (h *Handler) applySettings(ctx context.Context) {
	if err := h.st.Load(ctx); err != nil {
		h.log.Error("refresh settings cache", "error", err)
	}
}

// branding 处理 Logo / 浏览器图标的上传与清除。
func (h *Handler) branding(w http.ResponseWriter, r *http.Request) {
	// 上传是 multipart，但「清除图片」是普通 urlencoded 表单，不能对两者
	// 都调用 ParseMultipartForm：普通表单会直接返回 ErrNotMultipart，用户
	// 点清除永远 400。
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		// 8 MiB 只是 multipart 的内存阈值；请求体本身由路由层限制在 3 MiB，
		// 单文件再按 2 MiB / 512 KiB 的上限校验。
		if !httpx.ParseMultipartForm(w, r, 8<<20) {
			return
		}
	} else {
		if !httpx.ParseForm(w, r) {
			return
		}
	}
	s := ctxutil.Session(r.Context())
	// 路由层已经要求 settings:write，这里再挡一次，避免将来路由挂载改动后失控。
	if !s.HasPermission("settings:write") {
		httpx.Error(w, r, http.StatusForbidden, "权限不足，无法修改图片")
		return
	}
	kind := r.PostFormValue("kind")
	d, ok := settings.DefinitionOf(kind)
	if !ok || d.Kind != settings.KindImage {
		httpx.Error(w, r, http.StatusBadRequest, "未知的图片配置项")
		return
	}

	old := h.st.Get(kind)
	if r.PostFormValue("action") == "clear" {
		h.clearBranding(w, r, kind, old)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "请选择要上传的图片文件")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, d.MaxBytes+1))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "读取上传文件失败")
		return
	}
	if int64(len(data)) > d.MaxBytes {
		httpx.Error(w, r, http.StatusBadRequest,
			fmt.Sprintf("%s不能超过 %s", d.Label, humanSize(d.MaxBytes)))
		return
	}
	ext := branding.NormalizeExt(header.Filename)
	if ext == "" {
		httpx.Error(w, r, http.StatusBadRequest, "只支持 PNG / JPG / WebP / SVG / ICO 图片")
		return
	}
	if err := validateImageData(ext, data); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
		return
	}

	prefix := "logo"
	if kind == "site_favicon" {
		prefix = "favicon"
	}
	name, err := branding.Save(h.brandDir, prefix, ext, data)
	if err != nil {
		h.log.Error("save branding file", "kind", kind, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "图片保存失败，请检查 data 目录写权限")
		return
	}
	if _, err := settings.Update(r.Context(), h.db, h.q, h.log,
		map[string]string{kind: name}, h.actor(r)); err != nil {
		// 设置没写进去就把刚落的文件删掉，别留下孤儿文件。
		branding.Remove(h.brandDir, name)
		h.log.Error("save branding setting", "kind", kind, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "图片保存失败，请稍后重试")
		return
	}
	// 替换成功后再删旧文件：新文件先落盘，任何一步失败都还能用旧图。
	if old != "" && old != name {
		branding.Remove(h.brandDir, old)
	}
	h.applySettings(r.Context())
	flash.Set(w, "branding_saved", s.SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

func (h *Handler) clearBranding(w http.ResponseWriter, r *http.Request, kind, old string) {
	if _, err := settings.Update(r.Context(), h.db, h.q, h.log,
		map[string]string{kind: ""}, h.actor(r)); err != nil {
		h.log.Error("clear branding setting", "kind", kind, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "清除失败，请稍后重试")
		return
	}
	if old != "" {
		branding.Remove(h.brandDir, old)
	}
	h.applySettings(r.Context())
	flash.Set(w, "branding_cleared", ctxutil.Session(r.Context()).SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// validateImageData 按后缀做最基本的「文件内容对不对版」检查，挡住把改后缀
// 的任意文件塞进 data/branding 的情况。SVG 是文本，单独判断开头。
func validateImageData(ext string, data []byte) error {
	if len(data) == 0 {
		return errors.New("上传的文件是空的")
	}
	switch ext {
	case ".svg":
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
		if !bytes.HasPrefix(trimmed, []byte("<")) {
			return errors.New("SVG 文件内容无法识别")
		}
	case ".ico":
		if len(data) < 4 || !(data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0) {
			return errors.New("ICO 文件内容无法识别")
		}
	default:
		if !strings.HasPrefix(http.DetectContentType(data), "image/") {
			return errors.New("文件内容不是有效的图片")
		}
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
