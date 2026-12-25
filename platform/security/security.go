// Package security contains password, token and audit-detail primitives.
// It depends only on the standard library, x/crypto and the tiny appstate
// package (itself standard-library-only) so it can be used by config, session
// and middleware without import cycles.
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
	"math/big"
	"net/mail"
	"net/netip"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/hezhengyue/go-web-base/platform/appstate"
	"golang.org/x/crypto/bcrypt"
)

const (
	// MinPasswordLength, MaxPasswordLength and MaxPasswordBytes mirror the
	// validation rules used at startup and on every password change.
	MinPasswordLength = 12
	MaxPasswordLength = 32 // 产品上限，按字符数（rune）计
	MaxPasswordBytes  = 72 // bcrypt 硬上限，按字节计

	// DefaultAdminUsername is the factory account name. The initial password
	// is generated randomly when the first database is seeded and is shown
	// once on the terminal; it is never stored in code or .env.
	DefaultAdminUsername = "admin"
)

// 口令字符类别。设置页用复选框勾选「必须出现」的类别，存库时按固定顺序
// 拼成逗号串（upper,lower,digit,symbol），保证同样的选择只有一种表示。
const (
	ClassUpper  = "upper"
	ClassLower  = "lower"
	ClassDigit  = "digit"
	ClassSymbol = "symbol"
)

// PasswordClassOrder 是类别在界面与存储里的固定顺序：大写、小写、数字、符号。
var PasswordClassOrder = []string{ClassUpper, ClassLower, ClassDigit, ClassSymbol}

// PasswordClassLabel 返回类别在界面上的中文名。
func PasswordClassLabel(key string) string {
	switch key {
	case ClassUpper:
		return "大写字母"
	case ClassLower:
		return "小写字母"
	case ClassDigit:
		return "数字"
	case ClassSymbol:
		return "符号"
	}
	return key
}

// ParsePasswordClasses 解析逗号分隔的类别串，去重并按固定顺序重排。
// 空串或包含未知类别都报错：设置页至少要求勾选一类。
func ParsePasswordClasses(raw string) ([]string, error) {
	set := make(map[string]bool, 4)
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(strings.ToLower(part))
		if key == "" {
			continue
		}
		switch key {
		case ClassUpper, ClassLower, ClassDigit, ClassSymbol:
			set[key] = true
		default:
			return nil, fmt.Errorf("未知的字符类别 %q", part)
		}
	}
	out := make([]string, 0, len(set))
	for _, key := range PasswordClassOrder {
		if set[key] {
			out = append(out, key)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要勾选一类字符")
	}
	return out, nil
}

// PasswordPolicy 是「口令复杂度」的可配置部分：长度下限与必须包含的字符类别。
// 默认值与模板历史规则对齐：12 位，大写 + 小写 + 数字。
type PasswordPolicy struct {
	MinLength int
	// Classes 是必须出现的类别，取值见 ClassUpper 等常量；至少一类。
	Classes []string
}

// DefaultPasswordPolicy 返回代码内置的默认规则：12 位，大写、小写、数字。
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{MinLength: MinPasswordLength, Classes: []string{ClassUpper, ClassLower, ClassDigit}}
}

// 口令策略保存在 appstate 的整份快照里，与其他由设置页下发的值一起原子
// 发布：请求无锁读到最新值，保存设置后立即生效，不需要重启，也不会出现
// 「新站点名 + 旧口令策略」这种半更新组合。
//
// SetPasswordPolicy 应用新的口令策略。越界的值一律收敛到安全区间，
// 避免设置页写入 0 或 1000 之后把校验逻辑弄坏。
func SetPasswordPolicy(p PasswordPolicy) {
	p = NormalizePasswordPolicy(p)
	appstate.Update(func(s *appstate.Snapshot) {
		s.PasswordMinLength = p.MinLength
		s.PasswordClasses = p.Classes
	})
}

// NormalizePasswordPolicy 把设置页的原始值收敛到安全区间，供一次性发布整份
// 运行时快照的调用方复用，避免各处各自 clamp 出不同结果。
func NormalizePasswordPolicy(p PasswordPolicy) PasswordPolicy {
	if p.MinLength < 6 {
		p.MinLength = 6
	}
	if p.MinLength > MaxPasswordLength {
		p.MinLength = MaxPasswordLength
	}
	classes, err := ParsePasswordClasses(strings.Join(p.Classes, ","))
	if err != nil {
		classes = DefaultPasswordPolicy().Classes
	}
	p.Classes = classes
	return p
}

// CurrentPasswordPolicy 返回当前生效的策略；未设置过时是内置默认。
func CurrentPasswordPolicy() PasswordPolicy {
	s := appstate.Current()
	if s.PasswordMinLength == 0 || len(s.PasswordClasses) == 0 {
		return DefaultPasswordPolicy()
	}
	return PasswordPolicy{
		MinLength: s.PasswordMinLength,
		Classes:   append([]string(nil), s.PasswordClasses...),
	}
}

// PasswordPolicyHint 是表单下方的提示文案，随策略变化，避免页面写着 12 位
// 而实际要求 16 位。
func PasswordPolicyHint() string {
	p := CurrentPasswordPolicy()
	labels := make([]string, 0, len(p.Classes))
	for _, key := range p.Classes {
		labels = append(labels, PasswordClassLabel(key))
	}
	return fmt.Sprintf("至少 %d 位、最多 %d 位，且必须包含%s，不能包含空格。",
		p.MinLength, MaxPasswordLength, strings.Join(labels, "、"))
}

// ValidatePasswordStrength 用内置默认策略校验，供启动初始化和不依赖设置页
// 的场景使用。
func ValidatePasswordStrength(password string) error {
	return ValidatePassword(password, DefaultPasswordPolicy())
}

// ValidatePassword 按给定策略校验：长度（按字符数）、bcrypt 字节上限、
// 字符类别数，并拒绝空格。
func ValidatePassword(password string, policy PasswordPolicy) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("请输入密码")
	}
	n := utf8.RuneCountInString(password)
	if n < policy.MinLength {
		return fmt.Errorf("密码至少需要 %d 位，当前只有 %d 位", policy.MinLength, n)
	}
	if n > MaxPasswordLength {
		return fmt.Errorf("密码最多 %d 位，当前 %d 位", MaxPasswordLength, n)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("密码超过 %d 字节上限（bcrypt 限制），当前 %d 字节", MaxPasswordBytes, len(password))
	}
	var upper, lower, digit, symbol bool
	for _, r := range password {
		switch {
		case unicode.IsSpace(r):
			return errors.New("密码不能包含空格")
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsLetter(r):
			// 中文等无大小写的 Unicode 字母既不算大写，也不能算小写；
			// 单独吞掉，避免被后一个分支误记成符号。
		default:
			symbol = true
		}
	}
	present := map[string]bool{
		ClassUpper: upper, ClassLower: lower, ClassDigit: digit, ClassSymbol: symbol,
	}
	missing := make([]string, 0, len(policy.Classes))
	for _, class := range policy.Classes {
		if !present[class] {
			missing = append(missing, PasswordClassLabel(class))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("密码必须包含%s", strings.Join(missing, "、"))
	}
	return nil
}

// ValidatePasswordForUser additionally rejects a password equal to the
// username, which is the most common weak choice and trivially guessable.
// 复杂度按设置页当前的策略校验。
func ValidatePasswordForUser(password, username string) error {
	if err := ValidatePassword(password, CurrentPasswordPolicy()); err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(password), NormaliseUsername(username)) {
		return errors.New("密码不能与用户名相同")
	}
	return nil
}

// ParseIPWhitelist parses a newline/comma separated list of IPs and CIDRs.
// Empty input yields no rules (meaning "no restriction" at the call site).
func ParseIPWhitelist(raw string) ([]netip.Prefix, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';'
	})
	rules := make([]netip.Prefix, 0, len(fields))
	for i, field := range fields {
		item := strings.TrimSpace(field)
		if item == "" {
			continue
		}
		var prefix netip.Prefix
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项不是合法的 IP 段：%s", i+1, item)
			}
			prefix = p.Masked()
		} else {
			addr, err := netip.ParseAddr(item)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项不是合法的 IP：%s", i+1, item)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		rules = append(rules, prefix)
	}
	return rules, nil
}

// NormalizeIPWhitelist validates the list and returns one canonical rule per
// line, so the settings table and the UI show the same clean form.
func NormalizeIPWhitelist(raw string) (string, error) {
	rules, err := ParseIPWhitelist(raw)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		lines = append(lines, rule.String())
	}
	return strings.Join(lines, "\n"), nil
}

// IPAllowed reports whether ip matches any rule in the whitelist. IPv4-mapped
// IPv6 addresses are normalised so a listener on [::] still matches 10.0.0.0/8.
func IPAllowed(ip, whitelist string) (bool, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false, fmt.Errorf("无法识别客户端 IP：%s", ip)
	}
	addr = addr.Unmap()
	rules, err := ParseIPWhitelist(whitelist)
	if err != nil {
		return false, err
	}
	if len(rules) == 0 {
		return true, nil
	}
	for _, rule := range rules {
		base := rule.Addr().Unmap()
		bits := rule.Bits()
		if rule.Addr().Is4In6() {
			bits -= 96
		}
		if base.Is4() != addr.Is4() {
			continue
		}
		if netip.PrefixFrom(base, bits).Contains(addr) {
			return true, nil
		}
	}
	return false, nil
}

// Username and display-name rules are centralised here so Service validation
// cannot drift from what the UI documents. Usernames are case-sensitive and
// accept Chinese characters alongside ASCII letters, digits, '.', '_' and '-'.
// Full-width forms, combining marks and non-whitelisted scripts are rejected:
// 用一个西里尔字母冒充拉丁字母（「аdmin」里的 а）在列表里肉眼分不出来。
var (
	errUsernameEmpty = errors.New("请输入用户名")
	errUsernameChars = errors.New("用户名只能包含汉字、字母、数字、点、下划线和连字符")
	errUsernameLen   = errors.New("用户名长度需在 2-64 个字符之间")
	errDisplayName   = errors.New("显示名长度需在 1-128 个字符之间")
)

// usernameScripts 是允许的书写系统。用白名单而不是只看 unicode.IsLetter，
// 是为了把西里尔、希腊这类与拉丁字母同形的字符挡在外面；人名场景够用的
// 拉丁、汉字、假名、谚文都已包含。
var usernameScripts = []*unicode.RangeTable{
	unicode.Latin, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul,
}

// usernameRuneAllowed 判断单个字符能否出现在用户名里。
func usernameRuneAllowed(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == '.', r == '_', r == '-':
		return true
	}
	// 全角与半角变体（U+FF00–U+FFEF）和 ASCII 视觉等价，混用会让日志分不清。
	if r >= 0xFF00 && r <= 0xFFEF {
		return false
	}
	// 组合符号会让同一个名字有多种写法（é 与 e 加组合重音），入库后无法对齐。
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r) {
		return false
	}
	// 非 ASCII 数字不要：中日韩都写阿拉伯数字，其他形式只会制造歧义。
	if unicode.IsDigit(r) {
		return false
	}
	return unicode.IsLetter(r) && unicode.In(r, usernameScripts...)
}

// NormaliseUsername returns the canonical form used for storage and lookup.
// It does NOT change case: usernames are case-sensitive by design.
func NormaliseUsername(s string) string { return strings.TrimSpace(s) }

// ValidateUsername enforces the shared username rule.
func ValidateUsername(username string) error {
	u := NormaliseUsername(username)
	if u == "" {
		return errUsernameEmpty
	}
	if n := utf8.RuneCountInString(u); n < 2 || n > 64 {
		return errUsernameLen
	}
	for _, r := range u {
		if !usernameRuneAllowed(r) {
			return errUsernameChars
		}
	}
	return nil
}

// ValidateDisplayName enforces the shared display-name rule.
//
// 除了长度，还要求是合法 UTF-8：CSV 导入时编码识别负责挡住整份坏文件，
// 这里是数据入口的第二道闸门——任何路径传进来的字符串只要含非法字节或
// NUL 就拒绝，不让它进数据库。
func ValidateDisplayName(name string) error {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || strings.IndexByte(name, 0) >= 0 {
		return errDisplayName
	}
	n := utf8.RuneCountInString(name)
	if n < 1 || n > 128 {
		return errDisplayName
	}
	return nil
}

// NormaliseEmail 统一邮箱大小写：域名和本地部分都转小写，用于唯一性判断
// 和发信。邮箱不参与登录，登录标识始终是 username。
func NormaliseEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidateEmail 校验单个邮箱地址。只接受纯地址（"a@b.com"），不接受
// "张三 <a@b.com>" 这种带显示名的写法；长度上限 254，域名必须带点。
// 空串表示"未填写"，是否允许由调用方决定。
func ValidateEmail(s string) error {
	e := NormaliseEmail(s)
	if e == "" {
		return nil
	}
	if len(e) > 254 {
		return errors.New("邮箱地址不能超过 254 个字符")
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e {
		return errors.New("邮箱地址格式不正确")
	}
	at := strings.LastIndex(e, "@")
	if at <= 0 || at == len(e)-1 || !strings.Contains(e[at+1:], ".") {
		return errors.New("邮箱地址格式不正确")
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

// HashPassword produces a bcrypt hash with the default cost after enforcing
// the currently configured password policy (not the hard-coded default: an
// administrator may have loosened length or class requirements).
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password, CurrentPasswordPolicy()); err != nil {
		return "", err
	}
	return HashPasswordRaw(password)
}

// HashPasswordRaw hashes any non-empty password without applying the
// composition policy. It exists for the factory administrator password and the
// offline reset-admin escape hatch. Callers must only pass fixed or
// cryptographically generated values, never arbitrary user input.
func HashPasswordRaw(password string) (string, error) {
	if strings.TrimSpace(password) == "" {
		return "", errors.New("密码不能为空")
	}
	if len(password) > MaxPasswordBytes {
		return "", fmt.Errorf("密码超过 %d 字节上限（bcrypt 限制），当前 %d 字节", MaxPasswordBytes, len(password))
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

// GenerateTemporaryPassword returns a cryptographically random, policy-valid
// temporary password for reset-admin. The fixed factory administrator password
// is intentionally not used here.
func GenerateTemporaryPassword() (string, error) {
	// 临时密码自身也要满足当前策略；设置了更长的口令时不能生成一个
	// 连自己都通不过的密码。
	policy := CurrentPasswordPolicy()
	length := 18
	if policy.MinLength > length {
		length = policy.MinLength
	}
	if length > MaxPasswordLength {
		length = MaxPasswordLength
	}

	// 每个必需类别先各取一个字符，再用密码全表补齐。这样无需盲目重试，
	// 也不会出现「要求符号但随机 18 位刚好没抽到符号」的低概率失败。
	out := make([]byte, 0, length)
	for _, class := range policy.Classes {
		alphabet := passwordClassAlphabet[class]
		if alphabet == "" {
			continue
		}
		ch, err := randomCharFrom(alphabet)
		if err != nil {
			return "", err
		}
		out = append(out, ch)
	}
	for len(out) < length {
		ch, err := randomCharFrom(passwordAlphabet)
		if err != nil {
			return "", err
		}
		out = append(out, ch)
	}
	if err := shuffleBytes(out); err != nil {
		return "", err
	}
	password := string(out)
	if err := ValidatePassword(password, policy); err != nil {
		return "", fmt.Errorf("生成临时密码失败: %w", err)
	}
	return password, nil
}

// passwordAlphabet 排除 0/O、1/l/I 等易混字符，方便用户照着手抄。
const passwordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789-_"

var passwordClassAlphabet = map[string]string{
	ClassUpper:  "ABCDEFGHJKLMNPQRSTUVWXYZ",
	ClassLower:  "abcdefghijkmnpqrstuvwxyz",
	ClassDigit:  "23456789",
	ClassSymbol: "-_",
}

func randomCharFrom(alphabet string) (byte, error) {
	idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
	if err != nil {
		return 0, fmt.Errorf("random password: %w", err)
	}
	return alphabet[idx.Int64()], nil
}

// shuffleBytes 使用加密随机数做 Fisher-Yates 洗牌，避免必需类别的字符
// 总是固定出现在前几位。
func shuffleBytes(buf []byte) error {
	for i := len(buf) - 1; i > 0; i-- {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return fmt.Errorf("shuffle password: %w", err)
		}
		j := int(idx.Int64())
		buf[i], buf[j] = buf[j], buf[i]
	}
	return nil
}

// RandomPassword 生成 18 位随机密码，用于首次初始化和重置管理员。
func RandomPassword() (string, error) { return RandomPasswordN(18) }

// RandomPasswordN 生成指定长度的随机密码。
// 字母表排除了 0/O、1/l/I 等易混字符，方便用户照着手抄。
// 与 RandomToken 一样，随机源失败必须上抛，绝不退化成可预测的密码。
func RandomPasswordN(length int) (string, error) {
	if length <= 0 {
		length = 18
	}
	// 字母表 59 个字符，不能整除 256，直接取模会有偏差；丢弃高位区间后
	// 每个字符的出现概率才完全均等。
	const limit = 256 / len(passwordAlphabet) * len(passwordAlphabet)

	out := make([]byte, 0, length)
	buf := make([]byte, 32)
	for len(out) < length {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("random password: %w", err)
		}
		for _, v := range buf {
			if int(v) >= limit {
				continue
			}
			out = append(out, passwordAlphabet[int(v)%len(passwordAlphabet)])
			if len(out) == length {
				break
			}
		}
	}
	return string(out), nil
}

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
	"email": true,
	// 导出两段式：phase=started/written/write_failed。
	"phase": true,
	// 备份：记录文件名与体积，下载/创建/删除都能回溯。
	"size_bytes": true,
	// 审计导出：记录导出时的筛选条件，便于回溯"按什么范围导出的"。
	"event_type": true, "outcome": true, "from": true, "to": true,
	"failed_attempts": true, "locked_until": true,
	"previous_status": true, "new_status": true,
	// RBAC：角色改名、权限变更、账号数都进审计，便于回溯谁放开了什么。
	"permissions": true, "previous_permissions": true,
	"previous_roles": true, "new_roles": true,
	"previous_role": true, "new_role": true,
	"role_name": true, "user_count": true,
	"changed": true,
	// 系统维护与口令生命周期：清理审计、口令过期、删号快照都需要这些字段。
	"deleted": true, "retention_days": true,
	"valid_days": true, "changed_at": true, "expired_at": true,
	"role_code": true,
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

var (
	detailKeysMu   sync.RWMutex
	extraDetailKey = map[string]bool{}
)

// ConfigureDetailKeys 设置业务模块允许写入审计 detail 的扩展字段名。
// 每次调用整体替换扩展集合；敏感字段（password/token/secret 等）永远拒绝，
// 即使业务显式注册也只会被脱敏。该方法应在应用启动期调用。
func ConfigureDetailKeys(keys ...string) error {
	next := make(map[string]bool, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			return errors.New("审计 detail 扩展字段名不能为空")
		}
		if sensitiveKey(k) {
			return fmt.Errorf("审计 detail 字段 %q 属于敏感字段名，不能加入白名单", k)
		}
		next[k] = true
	}
	detailKeysMu.Lock()
	extraDetailKey = next
	detailKeysMu.Unlock()
	return nil
}

// ResetDetailKeys 清空业务扩展审计字段，恢复 Base 内置白名单。
func ResetDetailKeys() {
	detailKeysMu.Lock()
	extraDetailKey = map[string]bool{}
	detailKeysMu.Unlock()
}

func detailKeyAllowed(k string) bool {
	if detailKeys[k] {
		return true
	}
	detailKeysMu.RLock()
	ok := extraDetailKey[k]
	detailKeysMu.RUnlock()
	return ok
}

// BuildDetail serialises an allow-listed, redacted, length-bounded detail map.
// Secret-looking keys are replaced with [REDACTED] and unknown keys removed.
func BuildDetail(fields map[string]any) string {
	out := make(map[string]any)
	for k, v := range fields {
		if sensitiveKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		if !detailKeyAllowed(k) {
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
