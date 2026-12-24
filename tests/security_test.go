package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/security"
)

// 审计明细白名单要覆盖系统维护与口令生命周期字段，否则 BuildDetail 会
// 把它们静默丢弃，前端只能看到 "{}"。
func TestAuditDetailKeepsMaintenanceFields(t *testing.T) {
	detail := security.BuildDetail(map[string]any{
		"deleted": 3, "retention_days": 180,
		"valid_days": 90, "changed_at": int64(1), "expired_at": int64(2),
		"role_code": "operator",
	})
	for _, want := range []string{"deleted", "retention_days", "valid_days", "changed_at", "expired_at", "role_code"} {
		if !strings.Contains(detail, `"`+want+`"`) {
			t.Fatalf("audit detail dropped %q: %s", want, detail)
		}
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := security.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("unexpected bcrypt hash: %s", hash)
	}
	if !security.VerifyPassword(hash, testPassword) {
		t.Fatal("correct password rejected")
	}
	if security.VerifyPassword(hash, "wrong-password-123") {
		t.Fatal("wrong password accepted")
	}
	if !security.VerifyPassword(hash, testPassword) {
		t.Fatal("hash verification is not repeatable")
	}
}

func TestPasswordStrength(t *testing.T) {
	if err := security.ValidatePasswordStrength("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := security.ValidatePasswordStrength(strings.Repeat("a", 73)); err == nil {
		t.Fatal("overlong password accepted")
	}
	if err := security.ValidatePasswordStrength(testPassword); err != nil {
		t.Fatalf("valid password rejected: %v", err)
	}

	// 中文属于 Unicode Letter，但不是小写字母。含大写、数字、中文但没有真正
	// 小写字母的口令必须被拒绝，且错误要指出缺小写。
	policy := security.PasswordPolicy{
		MinLength: 12,
		Classes:   []string{security.ClassUpper, security.ClassLower, security.ClassDigit},
	}
	err := security.ValidatePassword("A中1234567890", policy)
	if err == nil || !strings.Contains(err.Error(), "小写字母") {
		t.Fatalf("password with CJK letter but no lowercase = %v, want missing lowercase", err)
	}
}

func TestRandomTokenAndDigest(t *testing.T) {
	a, err := security.RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	b, err := security.RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) < 40 {
		t.Fatalf("tokens not random/url-safe: %q %q", a, b)
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("token is not raw URL-safe base64: %q", a)
	}
	sum := sha256.Sum256([]byte("token"))
	if got := security.SHA256Hex("token"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest mismatch: %s", got)
	}
	if security.SHA256Hex("token") == security.SHA256Hex("other") {
		t.Fatal("digest collision")
	}
}

func TestGenerateTemporaryPassword(t *testing.T) {
	a, err := security.GenerateTemporaryPassword()
	if err != nil {
		t.Fatal(err)
	}
	b, err := security.GenerateTemporaryPassword()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("temporary passwords are not random")
	}
	if err := security.ValidatePasswordStrength(a); err != nil {
		t.Fatalf("temporary password is not policy-compliant: %v", err)
	}
	if a == "admin" {
		t.Fatal("temporary password must not be the old fixed factory password")
	}
}

func TestSecureEqual(t *testing.T) {
	if !security.SecureEqual("abc", "abc") {
		t.Fatal("equal strings rejected")
	}
	if security.SecureEqual("abc", "abd") || security.SecureEqual("abc", "abcd") {
		t.Fatal("different strings accepted")
	}
}

func TestAuditDetailAllowListAndRedaction(t *testing.T) {
	detail := security.BuildDetail(map[string]any{
		"username":        "alice",
		"password":        "should-never-appear",
		"session_token":   "secret",
		"csrf_token":      "secret",
		"unknown_field":   "drop-me",
		"display_name":    strings.Repeat("x", 300),
		"failed_attempts": 3,
		"locked_until":    int64(1700000000),
	})
	for _, forbidden := range []string{"should-never-appear", "secret", "drop-me"} {
		if strings.Contains(detail, forbidden) {
			t.Fatalf("detail leaked %q: %s", forbidden, detail)
		}
	}
	if !strings.Contains(detail, `"username":"alice"`) {
		t.Fatalf("allowed field missing: %s", detail)
	}
	if !strings.Contains(detail, `"failed_attempts":3`) || !strings.Contains(detail, `"locked_until":1700000000`) {
		t.Fatalf("login lock fields missing: %s", detail)
	}
	if !strings.Contains(detail, "[REDACTED]") {
		t.Fatalf("redaction marker missing: %s", detail)
	}
	if len(detail) > 400 {
		t.Fatalf("detail not length-bounded: %d", len(detail))
	}
	if got := security.BuildDetail(nil); got != "{}" {
		t.Fatalf("empty detail = %s", got)
	}
}
