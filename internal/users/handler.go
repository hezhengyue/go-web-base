package users

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/a-h/templ"
	"goweb/internal/config"
	"goweb/internal/platform/audit"
	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/dberr"
	"goweb/internal/platform/session"
	"goweb/internal/store"
	"goweb/internal/web/components"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

const pageSize = 10

// Handler owns user, role and self-service password routes.
type Handler struct {
	db  *sql.DB
	q   *store.Queries
	sm  *session.Manager
	rec *audit.Recorder
	cfg config.Config
	log *slog.Logger
}

// New builds the users handler.
func New(db *sql.DB, q *store.Queries, sm *session.Manager, rec *audit.Recorder,
	cfg config.Config, log *slog.Logger) *Handler {
	return &Handler{db: db, q: q, sm: sm, rec: rec, cfg: cfg, log: log}
}

// Routes returns the users sub-router.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users", h.list)
	mux.HandleFunc("GET /users/new", h.newForm)
	mux.HandleFunc("POST /users", h.create)
	mux.HandleFunc("POST /users/{id}/status", h.setStatus)
	mux.HandleFunc("GET /users/{id}/roles", h.rolesForm)
	mux.HandleFunc("POST /users/{id}/roles", h.updateRoles)
	mux.HandleFunc("GET /users/{id}/reset-password", h.resetForm)
	mux.HandleFunc("POST /users/{id}/reset-password", h.resetPassword)
	mux.HandleFunc("GET /roles", h.roleList)
	mux.HandleFunc("GET /change-password", h.changeForm)
	mux.HandleFunc("POST /change-password", h.changePassword)
	return mux
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request, title string, view templ.Component) {
	s := ctxutil.Session(r.Context())
	if err := httpx.Render(w, r, http.StatusOK, layouts.Layout(title, s, view)); err != nil {
		h.log.Error("render page", "title", title, "error", err)
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	keyword, status := values.Get("q"), values.Get("status")
	count, err := h.q.CountUsersFiltered(r.Context(), store.CountUsersFilteredParams{Q: keyword, Status: status})
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	totalPages := int((count + pageSize - 1) / pageSize)
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(values.Get("page"), totalPages)
	rows, err := h.q.ListUsersFiltered(r.Context(), store.ListUsersFilteredParams{
		Q: keyword, Status: status, Limit: pageSize, Offset: int64((page - 1) * pageSize),
	})
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "Users", List(rows, ctxutil.Session(r.Context()).CSRF, keyword, status, page, totalPages, count))
}

func (h *Handler) newForm(w http.ResponseWriter, r *http.Request) {
	roles, err := h.q.ListRoles(r.Context())
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "New user", NewUser(ctxutil.Session(r.Context()).CSRF, roles, ""))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s := ctxutil.Session(r.Context())
	_, err := CreateUserTx(r.Context(), h.db, h.q, h.log, CreateUserInput{
		Username: r.PostFormValue("username"), DisplayName: r.PostFormValue("display_name"),
		Password: r.PostFormValue("password"), RoleCodes: r.PostForm["roles"],
		ActorID: s.UserID, ActorName: s.Username, IP: ctxutil.ClientIP(r.Context()),
		UserAgent: r.UserAgent(), RequestID: ctxutil.RequestID(r.Context()),
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	// The create audit row is written inside CreateUserTx so it commits or
	// rolls back atomically with the user and role assignments. Do not record
	// it again here — that would produce a duplicate event.
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (h *Handler) setStatus(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s := ctxutil.Session(r.Context())
	if err := SetStatusTx(r.Context(), h.db, h.q, h.log, id, r.PostFormValue("next_status"),
		s.UserID, s.Username, ctxutil.ClientIP(r.Context()), r.UserAgent(), ctxutil.RequestID(r.Context())); err != nil {
		h.writeError(w, r, err)
		return
	}
	// Preserve the current search condition and page number.
	v := url.Values{}
	v.Set("q", r.PostFormValue("q"))
	v.Set("status", r.PostFormValue("status"))
	v.Set("page", r.PostFormValue("page"))
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/users?"+v.Encode())
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/users?"+v.Encode(), http.StatusSeeOther)
}

func (h *Handler) rolesForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	roles, err := h.q.ListRoles(r.Context())
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	assigned, err := h.q.ListRoleCodesForUser(r.Context(), id)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "User roles", EditRoles(ctxutil.Session(r.Context()).CSRF, id, user.Username, roles, assigned, ""))
}

func (h *Handler) updateRoles(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s := ctxutil.Session(r.Context())
	if err := UpdateRolesTx(r.Context(), h.db, h.q, h.log, id, r.PostForm["roles"],
		s.UserID, s.Username, ctxutil.ClientIP(r.Context()), r.UserAgent(), ctxutil.RequestID(r.Context())); err != nil {
		h.writeError(w, r, err)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (h *Handler) resetForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.page(w, r, "Reset password", ResetPassword(ctxutil.Session(r.Context()).CSRF, id, user.Username, ""))
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s := ctxutil.Session(r.Context())
	if err := ResetPasswordTx(r.Context(), h.db, h.q, h.log, id, r.PostFormValue("password"),
		s.UserID, s.Username, ctxutil.ClientIP(r.Context()), r.UserAgent(), ctxutil.RequestID(r.Context())); err != nil {
		h.writeError(w, r, err)
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (h *Handler) roleList(w http.ResponseWriter, r *http.Request) {
	roles, err := h.q.ListRoles(r.Context())
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	perms := make(map[int64][]string, len(roles))
	for _, role := range roles {
		rows, err := h.q.ListRolePermissions(r.Context(), role.ID)
		if err != nil {
			h.backendError(w, r, err)
			return
		}
		for _, row := range rows {
			perms[role.ID] = append(perms[role.ID], row.Permission)
		}
	}
	h.page(w, r, "Roles", RoleList(roles, perms))
}

func (h *Handler) changeForm(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	h.page(w, r, "Change password", ChangePassword(s.CSRF, s.MustChangePassword, ""))
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s := ctxutil.Session(r.Context())
	token, _, err := ChangePasswordTx(r.Context(), h.db, h.q, h.log, s.UserID,
		r.PostFormValue("current_password"), r.PostFormValue("new_password"),
		ctxutil.ClientIP(r.Context()), r.UserAgent(), h.cfg.SessionTTL, h.cfg.CookieSecure)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.sm.SetCookie(w, token)
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/dashboard")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func (h *Handler) backendError(w http.ResponseWriter, r *http.Request, err error) {
	h.log.Error("database error", "error", err, "path", r.URL.Path)
	httpx.Error(w, r, http.StatusServiceUnavailable, "service temporarily unavailable")
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var message string
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrDuplicateUsername):
		message = "username already exists"
	case errors.Is(err, ErrUnknownRole):
		message = err.Error()
	case errors.Is(err, ErrInvalidPassword):
		message = "current password is incorrect"
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrLastAdmin):
		message = err.Error()
	case errors.Is(err, ErrUserNotFound), dberr.IsNotFound(err):
		http.NotFound(w, r)
		return
	default:
		h.backendError(w, r, err)
		return
	}
	if httpx.IsHTMX(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = components.Errors(message).Render(r.Context(), w)
		return
	}
	httpx.Error(w, r, status, fmt.Sprint(message))
}
