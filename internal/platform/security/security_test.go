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

// 显示名是 CSV 导入的落库字段：长度之外还必须是合法 UTF-8，
// 否则非法字节可以绕过 CSV 解析直接进数据库。
func TestValidateDisplayNameRejectsInvalidUTF8(t *testing.T) {
	ok := []string{"张三", "李 四", "Zhang San", strings.Repeat("张", 128)}
	for _, n := range ok {
		if err := ValidateDisplayName(n); err != nil {
			t.Fatalf("ValidateDisplayName(%q) = %v, want nil", n, err)
		}
	}
	bad := map[string]string{
		"空":      "   ",
		"超长":     strings.Repeat("张", 129),
		"孤立续字节":  "张\x80",
		"非法高位字节": "\xff\xfe",
		"半个汉字":   string([]byte{0xE5, 0xBC}),
		"NUL":    "张\x00三",
	}
	for label, n := range bad {
		if err := ValidateDisplayName(n); err == nil {
			t.Fatalf("%s: ValidateDisplayName(%q) = nil, want error", label, n)
		}
	}
}

func TestNormaliseEmail(t *testing.T) {
	if got := NormaliseEmail("  Admin@Example.COM \t"); got != "admin@example.com" {
		t.Fatalf("NormaliseEmail = %q", got)
	}
}

func TestValidateEmail(t *testing.T) {
	// 空串表示"未填写"，由调用方决定是否必填。
	if err := ValidateEmail(""); err != nil {
		t.Fatalf("empty email should be allowed: %v", err)
	}
	ok := []string{"a@b.co", "first.last+tag@sub.example.com", "张三@例子.中国"}
	for _, e := range ok {
		if err := ValidateEmail(e); err != nil {
			t.Fatalf("ValidateEmail(%q) = %v", e, err)
		}
	}
	bad := []string{
		"no-at-sign",
		"a@b",                               // 域名没有点
		"a@localhost",                       // 同上
		"Name <a@b.com>",                    // 带显示名，不是纯地址
		"a@b.com, c@d.com",                  // 多个地址
		"a b@c.com",                         // 空格
		"a@b..com",                          // 连续点
		strings.Repeat("a", 250) + "@b.com", // 超长
	}
	for _, e := range bad {
		if err := ValidateEmail(e); err == nil {
			t.Fatalf("ValidateEmail(%q) = nil, want error", e)
		}
	}
}
