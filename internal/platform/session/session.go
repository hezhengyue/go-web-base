// Package session manages server-side sessions. Only a SHA-256 digest of the
// bearer token is stored; the raw token lives exclusively in the cookie.
package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"goweb/internal/platform/rbac"
	"goweb/internal/platform/security"
	"goweb/internal/store"
)

// ErrSessionNotFound means there is no usable session (missing, expired, or
// its user is gone). It is deliberately distinct from backend failures.
var ErrSessionNotFound = errors.New("session not found")

const (
	secureCookieName = "__Host-goweb_session"
	devCookieName    = "goweb_session"
)

// SessionInfo is the fully hydrated session used by handlers.
type SessionInfo struct {
	TokenHash          string
	UserID             int64
	Username           string
	DisplayName        string
	Status             string
	MustChangePassword bool
	Roles              []string
	Permissions        []string
	CSRF               string
	IP                 string
	UserAgent          string
	ExpiresAt          int64
	CreatedAt          int64
	// Flash 是本次请求要展示的一次性提示代码（来自 flash cookie），
	// 不落库、只在渲染前存活一次。
	Flash string
	// SecureCookie 表示当前是否使用 https 安全 Cookie，写其他辅助 Cookie 时保持一致。
	SecureCookie bool
}

// Authenticated reports whether the request carries a usable session.
func (s SessionInfo) Authenticated() bool { return s.UserID > 0 }

// HasPermission reports whether the session holds a permission.
// 「管理包含查看」由 rbac.Allows 统一实现：持有 users:write 也通过 users:read。
func (s SessionInfo) HasPermission(p string) bool {
	return rbac.Allows(s.Permissions, p)
}

// RoleCode 返回账号唯一角色的代码；没有角色时返回空串。
func (s SessionInfo) RoleCode() string {
	if len(s.Roles) == 0 {
		return ""
	}
	return s.Roles[0]
}

// IsAdmin reports whether the session holds the built-in super-admin role.
// 按角色集合判断而不是只看第一个：单角色模型下二者等价，但历史数据里若
// 残留一条多角色记录，管理员身份也不会因为顺序而丢失。
func (s SessionInfo) IsAdmin() bool { return s.HasRole(rbac.SystemAdminCode) }

// HasRole reports whether the session holds a role code.
func (s SessionInfo) HasRole(code string) bool {
	for _, have := range s.Roles {
		if have == code {
			return true
		}
	}
	return false
}

// effectivePermissions 计算生效权限：持有 admin 角色直接取代码目录全量，
// 其他情况以数据库授权为准。
func effectivePermissions(roles []string, stored []string) []string {
	for _, code := range roles {
		if code == rbac.SystemAdminCode {
			return rbac.Codes()
		}
	}
	return rbac.SortedByCatalog(stored)
}

// Manager creates, resolves, rotates and revokes sessions.
type Manager struct {
	q          store.Querier
	ttl        time.Duration
	secure     bool
	cookieName string
}

// New builds a session manager. addr is the listener address (for example
// "0.0.0.0:24443"): its port is appended to the cookie name so two instances
// running on the same host do not overwrite each other's session cookie —
// browsers do not separate cookies by port. Pass an empty addr to keep the
// plain name (tests, one-off helpers).
func New(q store.Querier, ttl time.Duration, secure bool, addr string) *Manager {
	name := devCookieName
	if secure {
		name = secureCookieName
	}
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		name = name + "_" + port
	}
	return &Manager{q: q, ttl: ttl, secure: secure, cookieName: name}
}

// CookieName is the name of the session cookie for this environment.
func (m *Manager) CookieName() string { return m.cookieName }

// Create issues a new session and returns (raw token, CSRF token).
func (m *Manager) Create(ctx context.Context, userID int64, ip, ua string) (string, string, error) {
	token, err := security.RandomToken(32)
	if err != nil {
		return "", "", err
	}
	csrf, err := security.NewCSRFToken()
	if err != nil {
		return "", "", err
	}
	now := time.Now()
	params := store.CreateSessionParams{
		TokenHash: security.SHA256Hex(token),
		UserID:    userID,
		CsrfToken: csrf,
		// UA 与 IP 都来自请求头，落库前限长，避免单行被超大请求撑爆。
		Ip:        security.TruncateRunes(ip, 64),
		UserAgent: security.TruncateRunes(ua, 256),
		ExpiresAt: now.Add(m.ttl).Unix(),
		CreatedAt: now.Unix(),
	}
	if err := m.q.CreateSession(ctx, params); err != nil {
		return "", "", fmt.Errorf("create session: %w", err)
	}
	return token, csrf, nil
}

// GetSession resolves a raw token. Backend failures are returned as errors so
// the auth middleware can fail closed with 5xx instead of deleting a valid
// user's session.
func (m *Manager) GetSession(ctx context.Context, token string) (SessionInfo, error) {
	if token == "" {
		return SessionInfo{}, ErrSessionNotFound
	}
	row, err := m.q.GetSessionByTokenHash(ctx, security.SHA256Hex(token))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionInfo{}, ErrSessionNotFound
		}
		return SessionInfo{}, fmt.Errorf("lookup session: %w", err)
	}
	if row.ExpiresAt <= time.Now().Unix() {
		// Expiry is a normal outcome; a best-effort cleanup is enough.
		_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
		return SessionInfo{}, ErrSessionNotFound
	}
	user, err := m.q.GetUserByID(ctx, row.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionInfo{}, ErrSessionNotFound
		}
		return SessionInfo{}, fmt.Errorf("lookup session user: %w", err)
	}
	roles, err := m.q.ListRoleCodesForUser(ctx, user.ID)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("lookup session roles: %w", err)
	}
	perms, err := m.q.ListPermissionsForUser(ctx, user.ID)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("lookup session permissions: %w", err)
	}
	info := SessionInfo{
		TokenHash:          row.TokenHash,
		UserID:             user.ID,
		Username:           user.Username,
		DisplayName:        user.DisplayName,
		Status:             user.Status,
		MustChangePassword: user.MustChangePassword != 0,
		Roles:              roles,
		// 内置 admin 角色按代码目录自动补齐全部权限点，避免新增模块后
		// 「有角色却没权限」；其他角色完全按数据库授权。
		Permissions:  effectivePermissions(roles, perms),
		CSRF:         row.CsrfToken,
		IP:           row.Ip,
		UserAgent:    row.UserAgent,
		ExpiresAt:    row.ExpiresAt,
		CreatedAt:    row.CreatedAt,
		SecureCookie: m.secure,
	}
	return info, nil
}

// Revoke deletes one session by raw token.
func (m *Manager) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if err := m.q.DeleteSessionByTokenHash(ctx, security.SHA256Hex(token)); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// SetCookie writes the session cookie. __Host- cookies are only emitted when
// Secure is true: Path=/, HttpOnly, SameSite=Lax and no Domain are mandatory.
func (m *Manager) SetCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(m.ttl.Seconds()),
	})
}

// ClearCookie expires the session cookie using the same attributes.
func (m *Manager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// CookieToken extracts the raw token from a request, if present.
func (m *Manager) CookieToken(r *http.Request) string {
	c, err := r.Cookie(m.cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}
