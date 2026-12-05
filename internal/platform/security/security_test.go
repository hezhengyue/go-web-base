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

// 用户名放开中文后要挡住三类东西：全角变体、组合符号、非白名单书写系统。
func TestValidateUsernameAcceptsChineseAndRejectsLookAlikes(t *testing.T) {
	ok := []string{"张三", "李四五", "信息中心.wang_2", "Yamada-タロウ", "홍길동", "O'Neil"}
	for _, name := range ok {
		if name == "O'Neil" { // 撇号不在允许集合里，单独确认会被拒绝
			if err := ValidateUsername(name); err == nil {
				t.Fatalf("ValidateUsername(%q) = nil, want error", name)
			}
			continue
		}
		if err := ValidateUsername(name); err != nil {
			t.Fatalf("ValidateUsername(%q) = %v, want nil", name, err)
		}
	}

	bad := map[string]string{
		"全角字母":   "ａdmin",
		"全角数字":   "１２３",
		"西里尔同形字": "аdmin", // 首字母是 U+0430，视觉上与 a 一致
		"组合重音":   "e\u0301cho",
		"内部空格":   "张 三",
		"单个字符":   "张",
		"超长":     strings.Repeat("张", 65),
	}
	for label, name := range bad {
		if err := ValidateUsername(name); err == nil {
			t.Fatalf("%s: ValidateUsername(%q) = nil, want error", label, name)
		}
	}
}
