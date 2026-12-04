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
	// idle 返回「无操作多少时间就注销」；返回 0 表示不启用空闲超时。
	// 用函数而不是固定值，是为了设置页保存后立即生效，不必重启进程。
	idle func() time.Duration
	// ttlFn 返回会话总时限；返回 0 表示不设绝对时限（只受空闲超时约束）。
	// 同样是函数，设置页改完立即作用于新建会话。
	ttlFn func() time.Duration
	// maxSessions 返回单账号允许的同时在线会话数；返回 0 表示不限制。
	maxSessions func() int
	// 记录上次活动时间的写库间隔：每个请求都写一次会产生大量无意义的写，
	// 一分钟一次足够精确表达「最近活动」。
	touchEvery time.Duration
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
	return &Manager{q: q, ttl: ttl, secure: secure, cookieName: name, touchEvery: time.Minute}
}

// WithQuerier returns a copy of the manager bound to another querier (usually
// a transaction). Cookie name, secure flag and all dynamic providers are kept,
// so a session created inside a transaction still honours the current
// session_total_hours / max_sessions settings.
func (m *Manager) WithQuerier(q store.Querier) *Manager {
	clone := *m
	clone.q = q
	return &clone
}

// SetIdleProvider 注入空闲超时来源。返回 0 表示关闭空闲超时（仍受 ttl 的
// 会话总时限约束）。
func (m *Manager) SetIdleProvider(fn func() time.Duration) { m.idle = fn }

// SetTTLProvider 注入会话总时限来源。返回 0 表示不设绝对时限：会话只会在
// 空闲超时、主动退出或被踢下线时结束。
func (m *Manager) SetTTLProvider(fn func() time.Duration) { m.ttlFn = fn }

// SetMaxSessionsProvider 注入单账号同时在线会话数上限。返回 0 表示不限制；
// 超出时只保留最新的 N 个会话，较早的会话行会被删除（对应浏览器回登录页）。
func (m *Manager) SetMaxSessionsProvider(fn func() int) { m.maxSessions = fn }

// ttlLimit 返回当前生效的会话总时限；0 表示不限制。
func (m *Manager) ttlLimit() time.Duration {
	if m.ttlFn != nil {
		if d := m.ttlFn(); d > 0 {
			return d
		}
		return 0
	}
	return m.ttl
}

func (m *Manager) maxSessionCount() int {
	if m.maxSessions == nil {
		return 0
	}
	if n := m.maxSessions(); n > 0 {
		return n
	}
	return 0
}

func (m *Manager) idleLimit() time.Duration {
	if m.idle == nil {
		return 0
	}
	if d := m.idle(); d > 0 {
		return d
	}
	return 0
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
	expiresAt := int64(0) // 0 表示不设绝对时限
	if ttl := m.ttlLimit(); ttl > 0 {
		expiresAt = now.Add(ttl).Unix()
	}
	params := store.CreateSessionParams{
		TokenHash: security.SHA256Hex(token),
		UserID:    userID,
		CsrfToken: csrf,
		// UA 与 IP 都来自请求头，落库前限长，避免单行被超大请求撑爆。
		Ip:         security.TruncateRunes(ip, 64),
		UserAgent:  security.TruncateRunes(ua, 256),
		ExpiresAt:  expiresAt,
		CreatedAt:  now.Unix(),
		LastSeenAt: now.Unix(),
	}
	// 单账号会话数上限：先裁掉多余的旧会话（保留 N-1 个），再插入本次会话，
	// 保证新登录不会被自己挤掉。裁剪失败不影响本次登录，下次登录还会再裁。
	if max := m.maxSessionCount(); max > 0 {
		keep := max - 1
		if hashes, err := m.q.ListSessionTokenHashesForUser(ctx, userID); err == nil {
			for _, hash := range hashes[min(keep, len(hashes)):] {
				_ = m.q.DeleteSessionByTokenHash(ctx, hash)
			}
		}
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
	if row.ExpiresAt > 0 && row.ExpiresAt <= time.Now().Unix() {
		// Expiry is a normal outcome; a best-effort cleanup is enough.
		_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
		return SessionInfo{}, ErrSessionNotFound
	}
	// 无操作自动退出：最后一次活动距今超过阈值就当作会话失效，顺手删行。
	// 与绝对时限二选一不冲突：两者谁先到都会让会话结束。
	now := time.Now()
	if idle := m.idleLimit(); idle > 0 {
		last := row.LastSeenAt
		if last <= 0 {
			last = row.CreatedAt
		}
		if now.Sub(time.Unix(last, 0)) > idle {
			_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
			return SessionInfo{}, ErrSessionNotFound
		}
		// 活动续期：写库按 touchEvery 节流，避免每个请求一次 UPDATE。
		// 续期失败只是让空闲判定提前触发，不该把这个请求打成 5xx。
		if now.Sub(time.Unix(last, 0)) >= m.touchEvery {
			_ = m.q.TouchSession(ctx, store.TouchSessionParams{
				LastSeenAt: now.Unix(), TokenHash: row.TokenHash,
			})
		}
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
// 会话不设绝对时限（ttl=0）时写成浏览器会话 Cookie（关浏览器即失效）。
func (m *Manager) SetCookie(w http.ResponseWriter, token string) {
	maxAge := 0
	if ttl := m.ttlLimit(); ttl > 0 {
		maxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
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
