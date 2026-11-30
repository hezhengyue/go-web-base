// Package session manages server-side sessions. Only a SHA-256 digest of the
// bearer token is stored; the raw token lives exclusively in the cookie.
package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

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
}

// Authenticated reports whether the request carries a usable session.
func (s SessionInfo) Authenticated() bool { return s.UserID > 0 }

// HasPermission reports whether the session holds a permission.
func (s SessionInfo) HasPermission(p string) bool {
	for _, have := range s.Permissions {
		if have == p {
			return true
		}
	}
	return false
}

// HasRole reports whether the session holds a role code.
func (s SessionInfo) HasRole(code string) bool {
	for _, have := range s.Roles {
		if have == code {
			return true
		}
	}
	return false
}

// Manager creates, resolves, rotates and revokes sessions.
type Manager struct {
	q          store.Querier
	ttl        time.Duration
	secure     bool
	cookieName string
}

// New builds a session manager.
func New(q store.Querier, ttl time.Duration, secure bool) *Manager {
	name := devCookieName
	if secure {
		name = secureCookieName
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
		Ip:        ip,
		UserAgent: ua,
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
		Permissions:        perms,
		CSRF:               row.CsrfToken,
		IP:                 row.Ip,
		UserAgent:          row.UserAgent,
		ExpiresAt:          row.ExpiresAt,
		CreatedAt:          row.CreatedAt,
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

// RevokeAllForUser kicks every session belonging to a user.
func (m *Manager) RevokeAllForUser(ctx context.Context, userID int64) error {
	if err := m.q.DeleteSessionsForUser(ctx, userID); err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	return nil
}

// Rotate issues a fresh session and revokes the supplied one.
func (m *Manager) Rotate(ctx context.Context, oldToken string, userID int64, ip, ua string) (string, string, error) {
	token, csrf, err := m.Create(ctx, userID, ip, ua)
	if err != nil {
		return "", "", err
	}
	if err := m.Revoke(ctx, oldToken); err != nil {
		return "", "", err
	}
	return token, csrf, nil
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
