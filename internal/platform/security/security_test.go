package security

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidatePasswordEnforcesProductMaximum(t *testing.T) {
	policy := DefaultPasswordPolicy()
	password := strings.Repeat("Aa1", 11) // 33 位，超过产品上限 32
	if err := ValidatePassword(password, policy); err == nil || !strings.Contains(err.Error(), "最多 32 位") {
		t.Fatalf("ValidatePassword(33 chars) error = %v, want 最多 32 位", err)
	}
}

func TestGenerateTemporaryPasswordAlwaysContainsRequiredClasses(t *testing.T) {
	SetPasswordPolicy(PasswordPolicy{
		MinLength: MaxPasswordLength,
		Classes:   []string{ClassUpper, ClassLower, ClassDigit, ClassSymbol},
	})
	defer SetPasswordPolicy(DefaultPasswordPolicy())

	for i := 0; i < 200; i++ {
		password, err := GenerateTemporaryPassword()
		if err != nil {
			t.Fatalf("GenerateTemporaryPassword() error = %v", err)
		}
		if n := utf8.RuneCountInString(password); n != MaxPasswordLength {
			t.Fatalf("length = %d, want %d", n, MaxPasswordLength)
		}
		if !strings.ContainsAny(password, "-_") {
			t.Fatalf("password %q has no symbol", password)
		}
		if err := ValidatePassword(password, CurrentPasswordPolicy()); err != nil {
			t.Fatalf("generated password %q invalid: %v", password, err)
		}
	}
}
