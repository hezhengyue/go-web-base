// Package backupview serves the admin backup page and its create, download and
// delete actions. Restore is intentionally manual: stop the service, unpack the
// archive over data/, start again.
package backupview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/backup"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/safepath"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
	"github.com/hezhengyue/go-web-base/platform/web/flash"
	"github.com/hezhengyue/go-web-base/platform/web/httpx"
	"github.com/hezhengyue/go-web-base/platform/web/routes"
	"github.com/hezhengyue/go-web-base/platform/web/taskview"
	"github.com/hezhengyue/go-web-base/platform/worker"
	"github.com/hezhengyue/go-web-base/webui/components"
)

const moduleName = "backup"

const defaultBackupPageSize = 10

func parseBackupPageSize(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return defaultBackupPageSize
	}
	switch n {
	case 10, 20, 50, 100:
		return n
	default:
		return defaultBackupPageSize
	}
}

// 备份下载可能远大于普通页面，不能沿用 http.Server 的 40 秒绝对写超时。
// 这里按文件大小给一个独立的写截止时间：至少留出基础时间，按最低可接受
// 吞吐量估算，并设置上限，避免慢连接无限占用。实际下载开始时通过
// ResponseController.SetWriteDeadline 覆盖连接上的旧截止时间。
const (
	backupDownloadBaseTimeout    = 2 * time.Minute
	backupDownloadMinBytesPerSec = 256 << 10 // 256 KiB/s
	backupDownloadMaxTimeout     = time.Hour
)

func backupDownloadTimeout(size int64) time.Duration {
	if size <= 0 {
		return backupDownloadBaseTimeout
	}
	seconds := (size + backupDownloadMinBytesPerSec - 1) / backupDownloadMinBytesPerSec
	d := backupDownloadBaseTimeout + time.Duration(seconds)*time.Second
	if d > backupDownloadMaxTimeout {
		return backupDownloadMaxTimeout
	}
	return d
}

// Opener 打开一个已经通过 backup.Store.Path 校验的备份文件。生产实现走
// safepath.OpenFile，测试可以注入 stub 来覆盖「打开失败」这类无法靠 OS
// 共享语义稳定复现的分支。
type Opener func(path string) (*os.File, error)

func openBackup(path string) (*os.File, error) {
	return safepath.OpenFile(path, os.O_RDONLY, 0, "备份文件")
}

// Handler serves /admin/backups.
type Handler struct {
	db      *sql.DB
	store   *backup.Store
	rec     *audit.Recorder
	tasks   *taskcenter.Manager
	workers worker.Runner
	log     *slog.Logger
	opener  Opener
}

// New builds the handler. tasks and workers may be nil in tests; the create
// endpoint then reports that backups are not available instead of panicking.
func New(store *backup.Store, db *sql.DB, rec *audit.Recorder,
	tm *taskcenter.Manager, workers worker.Runner, log *slog.Logger) *Handler {
	return &Handler{db: db, store: store, rec: rec, tasks: tm, workers: workers, log: log, opener: openBackup}
}

// WithOpener overrides the file opener (tests and special deployments). A nil
// opener restores the safe default instead of leaving a half-initialized
// handler behind.
func (h *Handler) WithOpener(opener Opener) *Handler {
	if opener == nil {
		opener = openBackup
	}
	h.opener = opener
	return h
}

// Routes returns the backup sub-router.
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/backups", h.page)
	mux.HandleFunc("GET /admin/backups/state", h.state)
	mux.HandleFunc("POST /admin/backups", h.create)
	mux.HandleFunc("GET /admin/backups/{name}/download", h.download)
	mux.HandleFunc("POST /admin/backups/batch", h.batchDelete)
	mux.HandleFunc("POST /admin/backups/{name}/delete", h.delete)
	return mux
}

// FileView is one row of the backup table.
type FileView struct {
	Name    string
	Size    string
	Created string
}

// PageData is the whole page input.
type PageData struct {
	CSRF       string
	Token      string
	Job        *components.TaskProgressProps
	Files      []FileView
	Message    string
	Page       int
	PageSize   int
	TotalPages int
	Total      int
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	var job *components.TaskProgressProps
	if id := r.URL.Query().Get("job"); id != "" && h.tasks != nil {
		if snap, err := h.tasks.Get(r.Context(), id, s.UserID); err == nil && snap.Module == moduleName {
			// 成功的备份任务已经写进列表，不再渲染没有后续操作的“已完成”进度卡；
			// 运行中、排队中和失败的任务仍展示进度、取消按钮或错误明细。
			if snap.Status != taskcenter.StatusSucceeded {
				job = &components.TaskProgressProps{
					Title:          "创建备份",
					TaskID:         snap.ID,
					StateURL:       "/admin/backups/state?job=" + url.QueryEscape(snap.ID),
					Initial:        taskview.ToSnapshot(snap),
					ReloadOnFinish: true,
					Hint:           "备份文件写入 data/backups；完成后本页会自动刷新，可在下方下载。",
				}
				if s.HasPermission(rbac.PermTasksWrite) {
					job.CancelURL = "/admin/tasks/" + url.PathEscape(snap.ID) + "/cancel?next=" +
						url.QueryEscape("/admin/backups?job="+url.QueryEscape(snap.ID))
					job.CancelCSRF = s.CSRF
				}
			}
		}
	}
	// 先读任务再列文件：任务若已成功，随后读取的列表必然包含成品，
	// 避免「进度已完成但列表还是旧的」这种非常窄的竞态。
	files, err := h.store.List()
	if err != nil {
		h.log.Error("list backups", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "读取备份列表失败")
		return
	}
	total := len(files)
	pageSize := parseBackupPageSize(r.URL.Query().Get("page_size"))
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(r.URL.Query().Get("page"), totalPages)
	if total > 0 {
		start, end := components.PageRange(page, pageSize, total)
		files = files[start-1 : end]
	} else {
		files = nil
	}
	views := make([]FileView, 0, len(files))
	for _, f := range files {
		views = append(views, FileView{
			Name:    f.Name,
			Size:    humanSize(f.Size),
			Created: f.ModTime.Format("2006-01-02 15:04:05"),
		})
	}
	token, err := security.RandomToken(16)
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	data := PageData{
		CSRF:       s.CSRF,
		Token:      token,
		Job:        job,
		Files:      views,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
		Total:      total,
	}
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("备份", r.URL.Path, s, Page(data))); err != nil {
		h.log.Error("render backup page", "error", err)
	}
}

func (h *Handler) state(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	s := ctxutil.Session(r.Context())
	snap, err := h.tasks.Get(r.Context(), r.URL.Query().Get("job"), s.UserID)
	if err != nil || snap.Module != moduleName {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(taskview.ToSnapshot(snap)); err != nil {
		h.log.Error("write backup state", "error", err)
	}
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	if h.tasks == nil || h.workers == nil || h.db == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "备份功能未启用")
		return
	}
	s := ctxutil.Session(r.Context())
	clientIP := ctxutil.ClientIP(r.Context())
	userAgent := r.UserAgent()
	requestID := ctxutil.RequestID(r.Context())
	token := strings.TrimSpace(r.PostFormValue("token"))
	if len(token) == 0 || len(token) > 64 {
		httpx.Error(w, r, http.StatusBadRequest, "请求令牌不合法，请刷新页面后重试")
		return
	}
	snap, _, err := h.tasks.Submit(r.Context(), taskcenter.StartRequest{
		Module:         moduleName,
		Type:           "backup",
		Title:          "创建备份",
		OwnerID:        s.UserID,
		OwnerName:      s.Username,
		ClientIP:       clientIP,
		Total:          0,
		IdempotencyKey: "backup:" + token,
	}, func(ctx context.Context, handle *taskcenter.Handle) error {
		return h.run(ctx, handle, s.UserID, s.Username, clientIP, userAgent, requestID)
	})
	if err != nil {
		switch {
		case errors.Is(err, taskcenter.ErrTooManyRunning):
			httpx.Error(w, r, http.StatusTooManyRequests, "已有备份任务在运行，请等它结束后再试")
		case errors.Is(err, taskcenter.ErrStopped):
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务正在停止，请稍后再试")
		default:
			h.log.Error("start backup job", "error", err)
			httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		}
		return
	}
	http.Redirect(w, r, "/admin/backups?job="+url.QueryEscape(snap.ID), http.StatusSeeOther)
}

// run writes the archive in a background worker. The task center only records
// status and history; the archive itself is the durable result. Returning an
// error (or letting ctx cancel) lets taskcenter decide failed/interrupted/
// cancelled and preserve the audit semantics.
func (h *Handler) run(ctx context.Context, handle *taskcenter.Handle, ownerID int64, actor, clientIP, userAgent, requestID string) (retErr error) {
	defer func() {
		if rec := recover(); rec != nil {
			h.log.Error("backup panic", "job", handle.ID(), "panic", rec)
			retErr = fmt.Errorf("备份任务异常终止：%v", rec)
		}
	}()
	// 备份大小已在列表的“大小”列展示；这里不再放会被截断成 0 MB 的统计项。
	file, err := h.store.Create(ctx, h.db, func(done, total int, written int64) {
		_ = handle.Progress(done)
	})
	if err != nil {
		if ctx.Err() != nil {
			// 交给任务中心区分用户取消（cancelled）与服务停止（interrupted）。
			return ctx.Err()
		}
		if errors.Is(err, backup.ErrBackupRunning) {
			return errors.New("已有备份任务正在运行，请等它结束后再试")
		}
		h.log.Error("create backup", "job", handle.ID(), "error", err)
		return fmt.Errorf("创建备份失败：%w", err)
	}
	// 备份文件已经落盘成功，审计失败不能把任务改成失败；把这条警告挂到
	// 成功任务下，页面能看到“备份成功但审计缺失”，后台日志保留具体错误。
	if h.rec != nil {
		if err := h.rec.Record(ctx, audit.Event{
			EventType:  audit.EventSystem,
			Module:     "backup",
			Action:     "backup",
			Outcome:    audit.OutcomeSuccess,
			ActorID:    ownerID,
			ActorName:  actor,
			TargetType: "backup",
			TargetID:   file.Name,
			TargetName: file.Name,
			IP:         clientIP,
			UserAgent:  userAgent,
			RequestID:  requestID,
			Detail:     map[string]any{"target_name": file.Name, "size_bytes": file.Size},
		}); err != nil {
			h.log.Error("audit backup create", "job", handle.ID(), "error", err)
			_ = handle.AddError(0, "备份已生成，但审计记录写入失败")
		}
	}
	return nil
}

func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	path, err := h.store.Path(name)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "备份不存在")
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusNotFound, "备份不存在")
		return
	}
	// Open before writing the audit record. Another administrator can delete the
	// file between Lstat and Open; if that happens, no file is sent and no
	// success audit may be written. safepath.OpenFile also rejects symlinks,
	// junctions and extra hard links on the handle itself, so a swap between
	// the path check and the open cannot redirect the archive outside data/.
	f, err := h.opener(path)
	if err != nil {
		_ = h.recordDownload(r, name, 0, audit.OutcomeFailure, "open_failed", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		if err == nil {
			err = errors.New("备份文件在下载前被替换")
		}
		_ = h.recordDownload(r, name, 0, audit.OutcomeFailure, "changed", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	// A successful download event means "the server passed the audit check and
	// started sending this already-open file"; HTTP cannot prove the client
	// stored every byte. Audit failure refuses to send a backup containing the
	// whole database, media and certificates.
	if err := h.recordDownload(r, name, current.Size(), audit.OutcomeSuccess, "started", nil); err != nil {
		h.log.Error("audit backup download", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	// 全局 WriteTimeout 是请求开始后的绝对截止时间，不随传输进度延长；
	// 对大备份按文件大小重设本次响应的写截止时间。自定义 ResponseWriter
	// 不支持时保持原行为，不能因此拒绝下载。
	deadline := time.Now().Add(backupDownloadTimeout(current.Size()))
	if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.log.Warn("set backup download write deadline", "name", name, "error", err)
	}
	http.ServeContent(w, r, name, current.ModTime(), f)
}

func (h *Handler) recordDownload(r *http.Request, name string, size int64, outcome, phase string, opErr error) error {
	if h.rec == nil {
		return nil
	}
	s := ctxutil.Session(r.Context())
	detail := map[string]any{"target_name": name, "phase": phase}
	if size > 0 {
		detail["size_bytes"] = size
	}
	if opErr != nil {
		detail["error"] = opErr.Error()
	}
	return h.rec.Record(r.Context(), audit.Event{
		EventType:  audit.EventAuthorization,
		Module:     "backup",
		Action:     "download",
		Outcome:    outcome,
		ActorID:    s.UserID,
		ActorName:  s.Username,
		TargetType: "backup",
		TargetID:   name,
		TargetName: name,
		IP:         ctxutil.ClientIP(r.Context()),
		UserAgent:  r.UserAgent(),
		RequestID:  ctxutil.RequestID(r.Context()),
		Detail:     detail,
	})
}

// recordDelete 为一次备份删除写审计：成功和失败都记录真实结果。
func (h *Handler) recordDelete(r *http.Request, name, outcome string, opErr error) {
	if h.rec == nil {
		return
	}
	s := ctxutil.Session(r.Context())
	detail := map[string]any{"target_name": name}
	if opErr != nil {
		detail["error"] = opErr.Error()
	}
	if err := h.rec.Record(r.Context(), audit.Event{
		EventType:  audit.EventAuthorization,
		Module:     "backup",
		Action:     "delete",
		Outcome:    outcome,
		ActorID:    s.UserID,
		ActorName:  s.Username,
		TargetType: "backup",
		TargetID:   name,
		TargetName: name,
		IP:         ctxutil.ClientIP(r.Context()),
		UserAgent:  r.UserAgent(),
		RequestID:  ctxutil.RequestID(r.Context()),
		Detail:     detail,
	}); err != nil {
		// 删除已经成功时不能因为审计失败回滚；删除失败时也要把真实结果
		// 返回给用户，审计缺失只留在日志里。
		h.log.Error("audit backup delete", "name", name, "outcome", outcome, "error", err)
	}
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := h.store.Path(name); err != nil {
		httpx.Error(w, r, http.StatusNotFound, "备份不存在")
		return
	}
	s := ctxutil.Session(r.Context())
	if err := h.store.Delete(name); err != nil {
		h.recordDelete(r, name, audit.OutcomeFailure, err)
		if errors.Is(err, os.ErrNotExist) {
			httpx.Error(w, r, http.StatusNotFound, "备份不存在")
			return
		}
		h.log.Error("delete backup", "name", name, "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "删除备份失败")
		return
	}
	h.recordDelete(r, name, audit.OutcomeSuccess, nil)
	flash.Set(w, "backup_deleted", s.SecureCookie)
	http.Redirect(w, r, "/admin/backups", http.StatusSeeOther)
}

// batchDelete 删除表格中勾选的一个或多个备份。逐个文件校验并删除，每个文件
// 单独写审计；全部成功才返回列表，部分失败直接返回错误并保留已删除项的结果。
func (h *Handler) batchDelete(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	action := strings.TrimSpace(r.PostFormValue("batch_action"))
	if action == "" {
		action = strings.TrimSpace(r.PostFormValue("action"))
	}
	if action != "delete" {
		httpx.Error(w, r, http.StatusBadRequest, "不支持的批量操作")
		return
	}
	rawNames := r.PostForm["names"]
	if len(rawNames) == 0 {
		httpx.Error(w, r, http.StatusBadRequest, "请先选择要删除的备份")
		return
	}
	seen := make(map[string]struct{}, len(rawNames))
	names := make([]string, 0, len(rawNames))
	for _, item := range rawNames {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		if _, err := h.store.Path(name); err != nil {
			httpx.Error(w, r, http.StatusBadRequest, "备份文件名不合法")
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		httpx.Error(w, r, http.StatusBadRequest, "请先选择要删除的备份")
		return
	}

	deleted := 0
	allMissing := true
	for _, name := range names {
		err := h.store.Delete(name)
		if err != nil {
			h.recordDelete(r, name, audit.OutcomeFailure, err)
			if !errors.Is(err, os.ErrNotExist) {
				allMissing = false
				h.log.Error("delete backup", "name", name, "error", err)
			}
			continue
		}
		deleted++
		allMissing = false
		h.recordDelete(r, name, audit.OutcomeSuccess, nil)
	}
	if deleted == 0 {
		if allMissing {
			httpx.Error(w, r, http.StatusNotFound, "备份不存在或已被删除")
			return
		}
		httpx.Error(w, r, http.StatusInternalServerError, "删除备份失败")
		return
	}
	if deleted < len(names) {
		httpx.Error(w, r, http.StatusInternalServerError, "部分备份删除失败，请刷新页面查看剩余备份")
		return
	}
	target := "/admin/backups"
	v := url.Values{}
	for _, key := range []string{"page", "page_size"} {
		if val := strings.TrimSpace(r.PostFormValue(key)); val != "" {
			v.Set(key, val)
		}
	}
	if len(v) > 0 {
		target += "?" + v.Encode()
	}
	s := ctxutil.Session(r.Context())
	flash.Set(w, "backup_deleted", s.SecureCookie)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
