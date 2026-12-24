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
	"sync/atomic"
	"time"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/store"
)

// ErrSessionNotFound means there is no usable session (missing, expired, or
// its user is gone). It is deliberately distinct from backend failures.
var ErrSessionNotFound = errors.New("session not found")

const (
	secureCookieName = "__Host-goweb_session"
	devCookieName    = "goweb_session"
	// maxTouchEvery 是活动时间写库的最大间隔。每个请求都写一次会产生大量
	// 无意义的写，一分钟一次足够精确表达「最近活动」。
	maxTouchEvery = time.Minute
	// MaxLifetime 是会话行的硬上限，与两个可配置超时独立：即使
	// session_total_hours 与 session_idle_minutes 都被设为 0（关闭），
	// 活跃会话最多存活 30 天，sessions 表也不会无限堆积。
	MaxLifetime = 30 * 24 * time.Hour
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

// Limits 是一次发布的动态会话配置快照。设置页保存时整体替换，请求侧只读
// 当前指针，避免多个函数字段被并发读写。
type Limits struct {
	// IdleTimeout 为 0 表示不启用空闲超时。
	IdleTimeout time.Duration
	// TotalTTL 为 0 表示不设绝对时限。
	TotalTTL time.Duration
	// MaxSessions 为 0 表示不限制单账号在线会话数。
	MaxSessions int
}

// Manager creates, resolves, rotates and revokes sessions.
type Manager struct {
	q          store.Querier
	db         *sql.DB
	secure     bool
	cookieName string
	// limits 指向不可变快照；用指针共享给 WithQuerier 克隆，避免复制
	// atomic.Pointer 本身，也避免把三个配置字段分别加锁。
	limits *atomic.Pointer[Limits]
}

// New builds a session manager. db is used to wrap the "prune old sessions +
// insert the new one" step in a transaction; callers that are already inside a
// transaction can pass nil and use WithQuerier instead. addr is the listener
// address (for example "0.0.0.0:24443"): its port is appended to the cookie
// name so two instances running on the same host do not overwrite each other's
// session cookie — browsers do not separate cookies by port. Pass an empty addr
// to keep the plain name (tests, one-off helpers).
func New(q store.Querier, db *sql.DB, ttl time.Duration, secure bool, addr string) *Manager {
	name := devCookieName
	if secure {
		name = secureCookieName
	}
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		name = name + "_" + port
	}
	limits := &atomic.Pointer[Limits]{}
	limits.Store(&Limits{TotalTTL: ttl})
	return &Manager{
		q: q, db: db, secure: secure, cookieName: name, limits: limits,
	}
}

// WithQuerier returns a copy of the manager bound to another querier (usually
// a transaction). Cookie name, secure flag and the shared dynamic config are
// kept, so a session created inside a transaction still honours the current
// session_total_hours / max_sessions settings. db is cleared because the caller
// already owns the transaction: starting another one here would deadlock.
// 不复制 Manager 结构体，避免复制 atomic.Pointer；limits 以指针共享。
func (m *Manager) WithQuerier(q store.Querier) *Manager {
	return &Manager{
		q: q, db: nil, secure: m.secure, cookieName: m.cookieName,
		limits: m.limits,
	}
}

// SetLimits 发布一份新的不可变配置快照。设置页一次保存只调用一次，请求侧
// 不会看到“新空闲超时 + 旧会话上限”这种半更新组合。
func (m *Manager) SetLimits(limits Limits) {
	if limits.IdleTimeout < 0 {
		limits.IdleTimeout = 0
	}
	if limits.TotalTTL < 0 {
		limits.TotalTTL = 0
	}
	if limits.MaxSessions < 0 {
		limits.MaxSessions = 0
	}
	m.limits.Store(&limits)
}

func (m *Manager) limitSnapshot() Limits {
	if limits := m.limits.Load(); limits != nil {
		return *limits
	}
	return Limits{}
}

// ttlLimit 返回当前生效的会话总时限；0 表示不限制。
func (m *Manager) ttlLimit() time.Duration {
	return m.limitSnapshot().TotalTTL
}

func (m *Manager) maxSessionCount() int {
	return m.limitSnapshot().MaxSessions
}

func (m *Manager) idleLimit() time.Duration {
	return m.limitSnapshot().IdleTimeout
}

// touchInterval 决定多久把 last_seen_at 写回数据库。空闲超时启用时取它的
// 一半，且不超过固定的 1 分钟上限；超时关闭时继续按 1 分钟续期，保证重新
// 打开超时后不会用到几小时前的旧时间戳。
func touchInterval(idle time.Duration) time.Duration {
	interval := maxTouchEvery
	if idle > 0 {
		interval = idle / 2
		if interval > maxTouchEvery {
			interval = maxTouchEvery
		}
		if interval < time.Second {
			interval = time.Second
		}
	}
	return interval
}

// IdleCutoff 返回后台清理使用的无操作截止时间。空闲超时关闭时返回 0，
// 表示不按空闲时间清理。截止点向后放宽一个 touchInterval，与 GetSession
// 的过期判定一致：数据库里的 last_seen_at 最多滞后一个续期间隔，若按精确
// 的 idle 清理，每小时一次的清理任务会误删仍在活跃的会话。
func IdleCutoff(now time.Time, idle time.Duration) int64 {
	if idle <= 0 {
		return 0
	}
	return now.Add(-(idle + touchInterval(idle))).Unix()
}

// MaxAgeCutoff 返回后台清理使用的创建时间截止点：早于它的会话行一律回收，
// 无论当前配置的绝对时限和空闲超时是否开启。
func MaxAgeCutoff(now time.Time) int64 { return now.Add(-MaxLifetime).Unix() }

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
	limits := m.limitSnapshot()
	expiresAt := int64(0) // 0 表示不设绝对时限
	if limits.TotalTTL > 0 {
		expiresAt = now.Add(limits.TotalTTL).Unix()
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
	// 保证新登录不会被自己挤掉。裁剪与插入必须在同一事务里，任何一步失败都
	// 整体回滚，不能带着“超限”或“半截清理”的结果继续登录。
	if max := limits.MaxSessions; max > 0 {
		if m.db != nil {
			if err := m.createInTransaction(ctx, params, userID, max); err != nil {
				return "", "", err
			}
			return token, csrf, nil
		}
		// 调用方已经开了事务（WithQuerier），沿用它的 querier，由外层统一提交。
		if err := pruneSessions(ctx, m.q, userID, max); err != nil {
			return "", "", err
		}
	}
	if err := m.q.CreateSession(ctx, params); err != nil {
		return "", "", fmt.Errorf("create session: %w", err)
	}
	return token, csrf, nil
}

// createInTransaction 在自有事务里完成“裁剪旧会话 + 建新会话”。生产环境
// 通过 New 传入 db；已经在事务里的调用方走 WithQuerier，db 为空，直接复用
// 外层 querier 并让外层决定提交或回滚。
func (m *Manager) createInTransaction(ctx context.Context, params store.CreateSessionParams, userID int64, max int) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin session prune: %w", err)
	}
	defer tx.Rollback()
	qt := store.New(tx)
	if err := pruneSessions(ctx, qt, userID, max); err != nil {
		return err
	}
	if err := qt.CreateSession(ctx, params); err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit session: %w", err)
	}
	return nil
}

// pruneSessions 只保留最新 max-1 个旧会话；查询或删除失败都返回错误，由调用
// 方回滚事务。空列表和未超限时是空操作。
func pruneSessions(ctx context.Context, q store.Querier, userID int64, max int) error {
	hashes, err := q.ListSessionTokenHashesForUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("list sessions for prune: %w", err)
	}
	keep := max - 1
	if keep >= len(hashes) {
		return nil
	}
	for _, hash := range hashes[keep:] {
		if err := q.DeleteSessionByTokenHash(ctx, hash); err != nil {
			return fmt.Errorf("delete old session: %w", err)
		}
	}
	return nil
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
	now := time.Now()
	if row.ExpiresAt > 0 && row.ExpiresAt <= now.Unix() {
		// Expiry is a normal outcome; a best-effort cleanup is enough.
		_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
		return SessionInfo{}, ErrSessionNotFound
	}
	// 两个可配置超时都关闭时的硬上限：以创建时间为准，活跃续期不能绕过它。
	// 与后台清理共用 MaxLifetime，请求路径和清理任务不会给出不同结论。
	if row.CreatedAt > 0 && row.CreatedAt <= MaxAgeCutoff(now) {
		_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
		return SessionInfo{}, ErrSessionNotFound
	}
	// 无操作自动退出：最后一次活动距今超过阈值就当作会话失效，顺手删行。
	// 与绝对时限二选一不冲突：两者谁先到都会让会话结束。
	// 注意：即使当前关闭了空闲超时，也要按 touchInterval 续期 last_seen_at。
	// 否则关闭几小时后重新打开，会把一直活跃的会话按旧时间戳立刻注销。
	last := row.LastSeenAt
	if last <= 0 {
		last = row.CreatedAt
	}
	// 活动续期：写库按动态间隔节流，避免每个请求一次 UPDATE。
	// 空闲超时很短时（最小 1 分钟），固定 1 分钟续期会出现：用户每 50 秒
	// 访问一次，但库里的 last_seen_at 整整 100 秒没更新，下一次就被判超时。
	// 因此最多取空闲超时的一半；空闲超时关闭时仍按固定的 1 分钟续期。
	idle := m.idleLimit()
	touchEvery := touchInterval(idle)
	age := now.Sub(time.Unix(last, 0))
	// 数据库时间可能比真实最后一次请求旧最多一个 touchEvery：上次请求没到
	// 续期间隔就没有写库。过期判定必须留出这段误差，否则用户 00:29 来访
	// （未续期）、01:01 再来（间隔 32 秒）会被库里 61 秒前的时间戳误注销。
	if idle > 0 && age > idle+touchEvery {
		_ = m.q.DeleteSessionByTokenHash(ctx, row.TokenHash)
		return SessionInfo{}, ErrSessionNotFound
	}
	if age >= touchEvery {
		if err := m.q.TouchSession(ctx, store.TouchSessionParams{
			LastSeenAt: now.Unix(), TokenHash: row.TokenHash,
		}); err != nil {
			// 续期失败不能假装成功：last_seen_at 还参与空闲过期判断。
			// 返回后端错误让中间件走 503，保留 Cookie 与会话行，不转成
			// ErrSessionNotFound，否则会被当成正常失效而清除登录状态。
			return SessionInfo{}, fmt.Errorf("refresh session activity: %w", err)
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
