// Package security contains password, token and audit-detail primitives.
// It depends only on the standard library and x/crypto so it can be used by
// config, session and middleware without import cycles.
package security

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	// MinPasswordLength and MaxPasswordBytes mirror the validation rules used
	// at startup and on every password change.
	MinPasswordLength = 12
	MaxPasswordBytes  = 72 // bcrypt hard limit
)

// ValidatePasswordStrength enforces length in runes and the bcrypt byte cap.
func ValidatePasswordStrength(password string) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("请输入密码")
	}
	if n := utf8.RuneCountInString(password); n < MinPasswordLength {
		return fmt.Errorf("密码至少需要 %d 位，当前只有 %d 位", MinPasswordLength, n)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("密码超过 %d 字节上限（bcrypt 限制），当前 %d 字节", MaxPasswordBytes, len(password))
	}
	return nil
}

// Username and display-name rules are centralised here so Service validation
// cannot drift from what the UI documents. Usernames are case-sensitive and
// restricted to a conservative ASCII set to avoid homoglyph/normalisation
// surprises; spaces are not allowed.
var (
	errUsernameEmpty = errors.New("请输入用户名")
	errUsernameChars = errors.New("用户名只能包含字母、数字、点、下划线和连字符")
	errUsernameLen   = errors.New("用户名长度需在 3-64 个字符之间")
	errDisplayName   = errors.New("显示名长度需在 1-128 个字符之间")
)

// NormaliseUsername returns the canonical form used for storage and lookup.
// It does NOT change case: usernames are case-sensitive by design.
func NormaliseUsername(s string) string { return strings.TrimSpace(s) }

// ValidateUsername enforces the shared username rule.
func ValidateUsername(username string) error {
	u := NormaliseUsername(username)
	if u == "" {
		return errUsernameEmpty
	}
	if n := utf8.RuneCountInString(u); n < 3 || n > 64 {
		return errUsernameLen
	}
	for _, r := range u {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return errUsernameChars
		}
	}
	return nil
}

// ValidateDisplayName enforces the shared display-name rule.
func ValidateDisplayName(name string) error {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	if n < 1 || n > 128 {
		return errDisplayName
	}
	return nil
}

// NormaliseRoleCodes trims and de-duplicates role codes, preserving order.
// An empty list is allowed (a user may legitimately have no roles).
func NormaliseRoleCodes(codes []string) []string {
	out := make([]string, 0, len(codes))
	seen := make(map[string]bool, len(codes))
	for _, c := range codes {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// HashPassword produces a bcrypt hash with the default cost.
func HashPassword(password string) (string, error) {
	if err := ValidatePasswordStrength(password); err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(h), nil
}

// VerifyPassword checks a bcrypt hash in constant time inside bcrypt.
func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// RandomToken returns a URL-safe, cryptographically random token. The error
// from rand.Read is always propagated: callers must never silently fall back
// to a predictable token.
func RandomToken(byteLen int) (string, error) {
	if byteLen <= 0 {
		return "", errors.New("token length must be > 0")
	}
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// SHA256Hex is used to store session tokens at rest: only the digest is
// persisted, never the raw bearer token.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// NewCSRFToken creates a per-session unguessable CSRF token.
func NewCSRFToken() (string, error) { return RandomToken(32) }

// SecureEqual performs a constant-time comparison of two strings.
func SecureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// detailKeys is the explicit allow-list for audit detail fields. Anything not
// listed here is dropped before serialisation.
var detailKeys = map[string]bool{
	"username": true, "display_name": true, "status": true,
	"role": true, "roles": true, "reason": true, "target": true,
	"q": true, "page": true, "page_size": true, "field": true,
	"count": true, "must_change_password": true, "error": true,
	"previous_status": true, "new_status": true,
	// RBAC：角色改名、权限变更、账号数都进审计，便于回溯谁放开了什么。
	"permissions": true, "previous_permissions": true,
	"previous_roles": true, "new_roles": true,
	"previous_role": true, "new_role": true,
	"role_name": true, "user_count": true,
	"changed": true,
	// 写入时快照的目标名：目标被删后审计仍能显示当时是谁。
	"target_name": true,
}

// sensitiveKey reports whether a key name suggests a secret. It is checked
// before the allow-list as a second line of defence.
func sensitiveKey(k string) bool {
	k = strings.ToLower(k)
	// Explicitly allow-listed, non-secret flag: its name must not shadow the
	// allow-list decision in BuildDetail.
	if k == "must_change_password" {
		return false
	}
	return strings.Contains(k, "password") || strings.Contains(k, "token") ||
		strings.Contains(k, "secret") || strings.Contains(k, "csrf") ||
		strings.Contains(k, "cookie") || strings.Contains(k, "authorization")
}

const detailMaxRunes = 200

// firstRunes bounds a string by runes, never cutting through a UTF-8 sequence.
func firstRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// TruncateRunes bounds user-controlled text before it reaches the database.
// Audit actor names, TargetID and User-Agent all originate from the request,
// so an attacker could otherwise store megabytes per row.
func TruncateRunes(s string, n int) string { return firstRunes(s, n) }

// BuildDetail serialises an allow-listed, redacted, length-bounded detail map.
// Secret-looking keys are replaced with [REDACTED] and unknown keys removed.
func BuildDetail(fields map[string]any) string {
	out := make(map[string]any)
	for k, v := range fields {
		if sensitiveKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		if !detailKeys[k] {
			continue
		}
		switch x := v.(type) {
		case string:
			if utf8.RuneCountInString(x) > detailMaxRunes {
				x = firstRunes(x, detailMaxRunes) + "…"
			}
			out[k] = x
		case nil:
			out[k] = nil
		case bool, int, int64, float64:
			out[k] = v
		default:
			b, err := json.Marshal(v)
			if err != nil {
				out[k] = "[UNSERIALIZABLE]"
				continue
			}
			// Truncating raw bytes could leave an invalid UTF-8 sequence.
			out[k] = firstRunes(string(b), detailMaxRunes)
		}
	}
	if len(out) == 0 {
		return "{}"
	}
	// encoding/json sorts map keys; rebuilding an "ordered" map adds nothing.
	b, err := json.Marshal(out)
	if err != nil {
		return "{}"
	}
	return string(b)
}
