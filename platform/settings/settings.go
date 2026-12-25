// Package settings 管理「可由管理员在界面上修改」的系统配置。
//
// 与权限目录同一个思路：**键与规则由代码登记，值存在数据库**。
// 这样界面能改文案类配置，但不会出现代码不认识的键，也不会把端口、Cookie
// 这类改了要重启（甚至会让服务起不来）的参数放进网页里。
//
// 读取走进程内缓存（SQLite 模板本来就只能单机单实例运行），保存后刷新缓存，
// 因此不需要为每次渲染都查一次库。
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/mail"
	"github.com/hezhengyue/go-web-base/platform/security"
)

// ErrInvalidSetting 表示提交的值不符合登记规则（空值、超长等）。
var ErrInvalidSetting = errors.New("设置内容不合规")

// 配置项类型决定输入控件与服务端校验方式。
const (
	KindText   = "text"
	KindInt    = "int"
	KindIPList = "ip_list"
	// KindSecret 是密钥类配置：界面不回填真实值，留空表示「保持现值」，
	// 只有输入了新内容才覆盖。避免有人在设置页把密钥看走，也避免误清空。
	KindSecret = "secret"
	// KindImage 是上传类配置：值只存 data/media/branding 下的文件名，由设置页
	// 的独立上传接口写入；普通表单保存不会提交这类键。
	KindImage = "image"
	// KindBool 是开关类配置：值为 "1"（开）或 "0"（关），界面用复选框。
	// 复选框不勾选时浏览器不会提交该字段，所以保存逻辑要把「未提交」按
	// 关闭处理，不能沿用文本框「留空=恢复默认」的规则。
	KindBool = "bool"
	// KindClassList 是字符类别多选：值存逗号分隔的 upper,lower,digit,symbol，
	// 界面用四个复选框，表示「这些类别必须出现」。
	KindClassList = "classes"
)

// Definition 登记一个配置项：键、中文名、帮助文案、类型、长度上限、默认值。
type Definition struct {
	Key       string
	Label     string
	Help      string
	Kind      string
	Multiline bool
	MaxRunes  int
	Min       int64
	Max       int64
	// MaxBytes 只对 KindImage 有意义：上传文件的字节上限。
	MaxBytes int64
	Default  string
	// Group 是设置页的分组标题。同组配置在界面上放在一张卡片里；
	// 分组顺序取登记顺序中第一次出现的顺序。
	Group string
}

// 设置页的分组名。放在登记表里而不是只写死在模板里：新增一项配置时
// 只需在这一行补上 Group，就能自动落到对应卡片。
const (
	GroupBrand    = "站点与品牌"
	GroupLogin    = "登录防护"
	GroupPassword = "口令策略"
	GroupSession  = "会话安全"
	GroupAudit    = "审计日志"
	GroupTasks    = "任务中心"
	GroupMail     = "邮件服务"
)

var definitions = []Definition{
	{
		Key: "site_name", Label: "站点名称",
		Help:     "显示在导航左上角与浏览器标签页标题，留空会回退为 GoWeb。",
		Kind:     KindText,
		MaxRunes: 32,
		Default:  "GoWeb",
		Group:    GroupBrand,
	},
	{
		Key: "site_logo", Label: "站点 Logo",
		Help:     "显示在导航左上角，替换默认的文字站点名。支持 PNG / JPG / WebP，建议高度 28–40px 的透明底图片，不超过 2MB。留空或不设置时显示站点名称文字。",
		Kind:     KindImage,
		MaxRunes: 100,
		MaxBytes: 2 << 20,
		Default:  "",
		Group:    GroupBrand,
	},
	{
		Key: "site_favicon", Label: "浏览器图标",
		Help:     "浏览器标签页、书签栏里的小图标（favicon）。支持 ICO / PNG，建议正方形 32×32 或 64×64，不超过 512KB。留空时浏览器使用默认图标。",
		Kind:     KindImage,
		MaxRunes: 100,
		MaxBytes: 512 << 10,
		Default:  "",
		Group:    GroupBrand,
	},
	{
		Key: "login_ip_whitelist", Label: "登录 IP 白名单",
		Help:      "每行一个 IP 或 CIDR，例如 10.0.0.5、192.168.10.0/24；留空表示不限制。保存时不允许把当前操作者 IP 排除在外。",
		Kind:      KindIPList,
		Multiline: true,
		MaxRunes:  4000,
		Group:     GroupLogin,
	},
	{
		Key: "login_lock_threshold", Label: "登录失败锁定次数",
		Help:    "同一账号连续密码错误达到该次数后锁定；0 表示关闭锁定。",
		Kind:    KindInt,
		Min:     0,
		Max:     100,
		Default: "5",
		Group:   GroupLogin,
	},
	{
		Key: "login_lock_minutes", Label: "锁定时长（分钟）",
		Help:    "锁定后自动解锁的分钟数；0 表示永久锁定，直到管理员手动解锁或重置密码。",
		Kind:    KindInt,
		Min:     0,
		Max:     10080,
		Default: "15",
		Group:   GroupLogin,
	},
	{
		Key: "password_min_length", Label: "口令最短长度",
		Help:    "新建账号、重置密码、自助改密都按此校验；最短 6 位、最长 32 位。",
		Kind:    KindInt,
		Min:     6,
		Max:     32,
		Default: "12",
		Group:   GroupPassword,
	},
	{
		Key: "password_classes", Label: "口令必须包含的字符类别",
		Help:    "勾选所有必须出现的类别，至少勾选一类；未勾选的类别不强制出现。",
		Kind:    KindClassList,
		Default: "upper,lower,digit",
		Group:   GroupPassword,
	},
	{
		Key: "password_valid_days", Label: "口令有效期（天）",
		Help:    "超过该天数后登录会被强制要求修改密码；0 表示不限制。",
		Kind:    KindInt,
		Min:     0,
		Max:     3650,
		Default: "90",
		Group:   GroupPassword,
	},
	{
		Key: "session_idle_minutes", Label: "无操作自动退出（分钟）",
		Help:    "连续无业务请求达到设定时长后自动退出。为减少数据库写入，活动时间写库间隔不超过 1 分钟，实际退出可能额外延后最多 1 分钟（设置为 1 分钟时约 90 秒）；0 表示关闭空闲超时，但仍受会话总时限约束。",
		Kind:    KindInt,
		Min:     0,
		Max:     1440,
		Default: "30",
		Group:   GroupSession,
	},
	{
		Key: "session_total_hours", Label: "会话总时限（小时）",
		Help:    "登录后最长可保持的时长，到时必须重新登录；0 表示不设上限（仅靠空闲超时退出）。修改只影响之后新建的会话。",
		Kind:    KindInt,
		Min:     0,
		Max:     24,
		Default: "12",
		Group:   GroupSession,
	},
	{
		Key: "max_sessions_per_user", Label: "单账号同时在线会话数",
		Help:    "同一账号最多保留多少个登录会话，超出时较早的会话会被踢下线；0 表示不限制。",
		Kind:    KindInt,
		Min:     0,
		Max:     20,
		Default: "0",
		Group:   GroupSession,
	},
	{
		Key: "audit_retention_days", Label: "审计日志保留天数",
		Help:    "最短 180 天（半年），最长 3650 天；每天自动清理超过保留期的记录，清理动作本身会记一条审计。",
		Kind:    KindInt,
		Min:     180,
		Max:     3650,
		Default: "180",
		Group:   GroupAudit,
	},
	{
		Key: "task_retention_days", Label: "任务历史保留天数",
		Help:    "最短 1 天，最长 3650 天；每天自动清理超过保留期的已结束任务及事件，清理动作本身会记一条审计，运行中的任务不会被清理。",
		Kind:    KindInt,
		Min:     1,
		Max:     3650,
		Default: "30",
		Group:   GroupTasks,
	},
	{
		Key: "mail_enabled", Label: "启用邮件发送",
		Help:    "关闭时不会发送任何邮件；关闭状态下无法开始批量导入，配置并测试通过后再启用。",
		Kind:    KindBool,
		Default: "0",
		Group:   GroupMail,
	},
	{
		Key: "smtp_host", Label: "SMTP 服务器",
		Help:     "企业邮箱的 SMTP 地址，例如 smtp.exmail.qq.com。",
		Kind:     KindText,
		MaxRunes: 255,
		Group:    GroupMail,
	},
	{
		Key: "smtp_port", Label: "SMTP 端口",
		Help:    "465 使用隐式 TLS，其它端口（常用 587）强制 STARTTLS；服务器不支持时拒绝发送，不会降级成明文。",
		Kind:    KindInt,
		Min:     1,
		Max:     65535,
		Default: "587",
		Group:   GroupMail,
	},
	{
		Key: "smtp_username", Label: "SMTP 用户名",
		Help:     "留空表示不认证（仅限内网中继）。",
		Kind:     KindText,
		MaxRunes: 255,
		Group:    GroupMail,
	},
	{
		Key: "smtp_password", Label: "SMTP 密码 / 授权码",
		Help:     "只保存不回显；留空表示保持现有密码。数据库文件本身是凭据边界，请保证 data/ 目录权限。",
		Kind:     KindSecret,
		MaxRunes: 255,
		Group:    GroupMail,
	},
	{
		Key: "smtp_from", Label: "发件人地址",
		Help:     "必须与 SMTP 账号匹配，否则企业邮箱会拒信，例如 noreply@example.com。",
		Kind:     KindText,
		MaxRunes: 255,
		Group:    GroupMail,
	},
	{
		Key: "smtp_from_name", Label: "发件人名称",
		Help:     "收件人看到的发件人显示名，留空只用地址。",
		Kind:     KindText,
		MaxRunes: 64,
		Default:  "账号通知",
		Group:    GroupMail,
	},
	{
		Key: "site_base_url", Label: "站点访问地址",
		Help:     "用于邮件里的登录链接，例如 https://gw.example.com。留空时邮件只写相对路径 /login。",
		Kind:     KindText,
		MaxRunes: 255,
		Group:    GroupMail,
	},
}

var (
	definitionsMu sync.RWMutex
	extraDefs     []Definition
	siteNameDef   = "GoWeb"
)

// Configure 用「Base 内置设置 + 业务模块设置」重建进程设置目录。
// 业务键建议使用模块前缀（例如 inventory.device_timeout），重复 key 会直接报错。
func Configure(extra ...Definition) error {
	seen := make(map[string]bool, len(definitions)+len(extra))
	for _, d := range definitions {
		seen[d.Key] = true
	}
	cp := make([]Definition, 0, len(extra))
	for _, d := range extra {
		d.Key = strings.TrimSpace(d.Key)
		if d.Key == "" || strings.TrimSpace(d.Label) == "" {
			return fmt.Errorf("设置项缺少 key 或名称")
		}
		if seen[d.Key] {
			return fmt.Errorf("设置项 %q 重复注册", d.Key)
		}
		if d.Kind == "" {
			d.Kind = KindText
		}
		switch d.Kind {
		case KindText, KindInt, KindIPList, KindSecret, KindBool, KindClassList:
		default:
			return fmt.Errorf("设置项 %q 使用了不支持的类型 %q（业务扩展仅支持 text/int/ip_list/secret/bool/classes）", d.Key, d.Kind)
		}
		if d.Kind != KindInt && d.Kind != KindIPList && d.Kind != KindBool && d.Kind != KindClassList && d.MaxRunes <= 0 {
			d.MaxRunes = 255
		}
		if d.Group == "" {
			d.Group = "业务设置"
		}
		seen[d.Key] = true
		cp = append(cp, d)
	}
	definitionsMu.Lock()
	extraDefs = cp
	definitionsMu.Unlock()
	return nil
}

// SetSiteNameDefault 修改首次初始化时 site_name 的默认值。Base 独立运行保持
// GoWeb；业务项目在 baseapp.Open 中按 DisplayName 设置，不影响已有用户配置。
func SetSiteNameDefault(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "GoWeb"
	}
	definitionsMu.Lock()
	siteNameDef = name
	definitionsMu.Unlock()
}

// ResetCatalog 恢复 Base 内置设置目录和默认站点名，供运行时关闭和测试清理。
func ResetCatalog() {
	definitionsMu.Lock()
	extraDefs = nil
	siteNameDef = "GoWeb"
	definitionsMu.Unlock()
}

func snapshotDefinitions() []Definition {
	definitionsMu.RLock()
	defer definitionsMu.RUnlock()
	out := make([]Definition, 0, len(definitions)+len(extraDefs))
	for _, d := range definitions {
		if d.Key == "site_name" {
			d.Default = siteNameDef
		}
		out = append(out, d)
	}
	out = append(out, extraDefs...)
	return out
}

// Definitions 返回配置项登记表的副本：调用方拿到的是自己的切片，
// 改它不会污染全局登记表。
func Definitions() []Definition { return snapshotDefinitions() }

// Defaults 返回每个配置项的默认值。
func Defaults() map[string]string {
	defs := snapshotDefinitions()
	out := make(map[string]string, len(defs))
	for _, d := range defs {
		out[d.Key] = d.Default
	}
	return out
}

// DefinitionOf 按 key 查登记信息。
func DefinitionOf(key string) (Definition, bool) {
	for _, d := range snapshotDefinitions() {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Item 是渲染用的一行：登记信息 + 当前值 + 更新时间（已格式化）。
type Item struct {
	Definition
	Value   string
	Updated string
	// Configured 只对 KindSecret 有意义：库里是否已经有值。
	// 有值时界面不回填原文，只提示「已配置」。
	Configured bool
}

// Placeholder 返回密钥输入框的占位提示：只说明是否已配置，绝不回显原文。
func (it Item) Placeholder() string {
	if it.Kind != KindSecret {
		return ""
	}
	if it.Configured {
		return "已配置，留空表示不修改"
	}
	return "未配置"
}

// Store 是配置的进程内缓存。
type Store struct {
	q *store.Queries

	mu      sync.RWMutex
	values  map[string]string
	updated map[string]int64

	// subscribers 在每次 Load 之后调用，用来把新值推给其他组件
	// （口令策略、会话空闲超时）。设置页保存/恢复默认后都会 Load，
	// 所以只要挂在这里就能立即生效，不需要重启。
	subsMu      sync.Mutex
	subscribers []func(*Store)
}

// New 创建一个空缓存（调用 Load 之后才有值）。接受 *sql.DB，不向调用方暴露内部查询类型。
func New(db *sql.DB) *Store {
	return &Store{
		q:       store.New(db),
		values:  Defaults(),
		updated: map[string]int64{},
	}
}

// EnsureDefaults 在启动时补齐数据库里还没有的配置项：只为缺失的键写入
// 默认值，绝不覆盖管理员改过的值。这样首次启动 app_settings 就是登记表的
// 全部行，备份数据库时配置跟着文件一起走；以后新增配置项，老库也能自动补
// 上，不需要手工插数据。
//
// 补进去的行 updated_at 记为 0：值是默认值，没有人改过，设置页也就不显示
// 修改时间。返回实际补了几行。
func EnsureDefaults(ctx context.Context, db *sql.DB, log *slog.Logger) (int, error) {
	q := store.New(db)
	rows, err := q.ListSettings(ctx)
	if err != nil {
		return 0, fmt.Errorf("list settings: %w", err)
	}
	have := make(map[string]bool, len(rows))
	added := 0
	defs := snapshotDefinitions()
	for _, row := range rows {
		have[row.Key] = true
		// 审计保留从「0 = 永久」改成最短 180 天：历史 0 或小于下限的值在启动时
		// 抬到 180，否则设置页会显示一个既保存不了、清理任务也不会采用的值。
		if row.Key == "audit_retention_days" {
			if n, err := strconv.Atoi(strings.TrimSpace(row.Value)); err == nil && n < 180 {
				if err := q.UpsertSetting(ctx, store.UpsertSettingParams{
					Key: row.Key, Value: "180", UpdatedAt: row.UpdatedAt,
				}); err != nil {
					return added, fmt.Errorf("normalise %s: %w", row.Key, err)
				}
				if log != nil {
					log.Info("audit retention normalised", "from", row.Value, "to", 180)
				}
			}
		}
		if row.Key == "task_retention_days" {
			n, err := strconv.Atoi(strings.TrimSpace(row.Value))
			if err != nil || n < TaskRetentionMinDays || n > TaskRetentionMaxDays {
				if err := q.UpsertSetting(ctx, store.UpsertSettingParams{
					Key: row.Key, Value: strconv.Itoa(DefaultTaskRetentionDays), UpdatedAt: row.UpdatedAt,
				}); err != nil {
					return added, fmt.Errorf("normalise %s: %w", row.Key, err)
				}
				if log != nil {
					log.Info("task retention normalised", "from", row.Value, "to", DefaultTaskRetentionDays)
				}
			}
		}
	}
	for _, d := range defs {
		if have[d.Key] {
			continue
		}
		if err := q.UpsertSetting(ctx, store.UpsertSettingParams{
			Key: d.Key, Value: d.Default, UpdatedAt: 0,
		}); err != nil {
			return added, fmt.Errorf("seed setting %s: %w", d.Key, err)
		}
		added++
	}
	if added > 0 && log != nil {
		log.Info("settings defaults seeded", "count", added)
	}
	return added, nil
}

// Load 从数据库读取全部配置，未写入的键回退到默认值。
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.q.ListSettings(ctx)
	if err != nil {
		return fmt.Errorf("load settings: %w", err)
	}
	values := Defaults()
	updated := make(map[string]int64, len(rows))
	for _, row := range rows {
		// 库里可能残留已下线的键，直接忽略，不让它进入界面。
		if _, ok := DefinitionOf(row.Key); !ok {
			continue
		}
		values[row.Key] = row.Value
		updated[row.Key] = row.UpdatedAt
	}
	s.mu.Lock()
	s.values, s.updated = values, updated
	s.mu.Unlock()
	s.notify()
	return nil
}

// Subscribe 注册一个「配置已刷新」的回调。回调在 Load 写完缓存之后执行，
// 拿到的 *Store 可以直接读新值。
func (s *Store) Subscribe(fn func(*Store)) {
	if fn == nil {
		return
	}
	s.subsMu.Lock()
	s.subscribers = append(s.subscribers, fn)
	s.subsMu.Unlock()
}

func (s *Store) notify() {
	s.subsMu.Lock()
	subs := append([]func(*Store){}, s.subscribers...)
	s.subsMu.Unlock()
	for _, fn := range subs {
		fn(s)
	}
}

// imageFileName 与 web/branding 的文件命名规则保持一致：品牌资源只接受
// 程序生成的小写文件名，不允许目录分隔符和 ..。
var imageFileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,80}$`)

var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".svg": true, ".ico": true,
}

func validImageFileName(name string) bool {
	if !imageFileName.MatchString(name) || strings.Contains(name, "..") {
		return false
	}
	return imageExts[strings.ToLower(path.Ext(name))]
}

// Get 返回当前生效值（缺省时返回登记表里的默认值）。
func (s *Store) Get(key string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v, ok := s.values[key]; ok {
		return v
	}
	if d, ok := DefinitionOf(key); ok {
		return d.Default
	}
	return ""
}

// LoginIPWhitelist 返回原始白名单文本；空串表示不限制。
func (s *Store) LoginIPWhitelist() string { return s.Get("login_ip_whitelist") }

// LoginLockThreshold 返回触发锁定的连续失败次数；0 表示关闭锁定。
func (s *Store) LoginLockThreshold() int {
	return s.getInt("login_lock_threshold", 5)
}

// LoginLockMinutes 返回锁定时长（分钟）；0 表示永久锁定。
func (s *Store) LoginLockMinutes() int {
	return s.getInt("login_lock_minutes", 15)
}

// PasswordMinLength 返回口令长度下限；非法值回落到 12。
func (s *Store) PasswordMinLength() int {
	return s.getIntRange("password_min_length", 12, 6, security.MaxPasswordLength)
}

// PasswordClasses 返回必须包含的字符类别；解析失败回落到内置默认。
func (s *Store) PasswordClasses() []string {
	classes, err := security.ParsePasswordClasses(s.Get("password_classes"))
	if err != nil {
		return security.DefaultPasswordPolicy().Classes
	}
	return classes
}

// PasswordValidDays 返回口令有效期天数；0 表示不限制。
func (s *Store) PasswordValidDays() int { return s.getIntRange("password_valid_days", 90, 0, 3650) }

// SessionIdleMinutes 返回无操作自动退出的分钟数；0 表示不限制。
func (s *Store) SessionIdleMinutes() int {
	return s.getIntRange("session_idle_minutes", 30, 0, 1440)
}

// SessionTotalHours 返回会话总时限小时数；0 表示不设绝对时限。
func (s *Store) SessionTotalHours() int {
	return s.getIntRange("session_total_hours", 12, 0, 24)
}

// MaxSessionsPerUser 返回单账号同时在线会话数上限；0 表示不限制。
func (s *Store) MaxSessionsPerUser() int {
	return s.getIntRange("max_sessions_per_user", 0, 0, 20)
}

// 任务中心历史保留天数的取值范围与默认值。
const (
	TaskRetentionMinDays     = 1
	TaskRetentionMaxDays     = 3650
	DefaultTaskRetentionDays = 30
)

// AuditRetentionDays 返回审计日志保留天数；范围 180–3650，历史 0 值按下限 180 处理。
func (s *Store) AuditRetentionDays() int {
	return s.getIntRange("audit_retention_days", 180, 180, 3650)
}

// TaskRetentionDays 返回任务中心已结束任务的保留天数；范围 1–3650。
func (s *Store) TaskRetentionDays() int {
	return s.getIntRange("task_retention_days", DefaultTaskRetentionDays, TaskRetentionMinDays, TaskRetentionMaxDays)
}

// MailEnabled 表示邮件总开关是否打开。
func (s *Store) MailEnabled() bool { return s.Get("mail_enabled") == "1" }

// SiteBaseURL 返回去掉结尾斜杠的站点地址；未配置时为空，邮件里只写相对路径。
func (s *Store) SiteBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(s.Get("site_base_url")), "/")
}

// SMTPConfig 把邮件配置组装成 mail.Config。未启用或关键项缺失时 ok=false，
// 调用方应把"邮件未配置"当成业务错误提示，而不是尝试连接一个空地址。
func (s *Store) SMTPConfig() (mail.Config, bool) {
	host := strings.TrimSpace(s.Get("smtp_host"))
	from := strings.TrimSpace(s.Get("smtp_from"))
	if !s.MailEnabled() || host == "" || from == "" {
		return mail.Config{}, false
	}
	port, err := strconv.Atoi(s.Get("smtp_port"))
	if err != nil || port <= 0 {
		port = 587
	}
	return mail.Config{
		Host: host, Port: port,
		Username: s.Get("smtp_username"), Password: s.Get("smtp_password"),
		From: from, FromName: s.Get("smtp_from_name"),
	}, true
}

func (s *Store) getInt(key string, fallback int) int {
	n, err := strconv.Atoi(s.Get(key))
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

// getIntRange 与 getInt 相同，但额外把越界值收敛到 [min,max]：设置页写入
// 的范围已经校验过，这里防的是有人直接改数据库或旧数据。
func (s *Store) getIntRange(key string, fallback, min, max int) int {
	n, err := strconv.Atoi(s.Get(key))
	if err != nil {
		return fallback
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

// Items 返回按登记顺序排好的配置项，供界面渲染。
func (s *Store) Items() []Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	defs := snapshotDefinitions()
	out := make([]Item, 0, len(defs))
	for _, d := range defs {
		item := Item{Definition: d, Value: s.values[d.Key]}
		if d.Kind == KindSecret {
			// 密钥永远不回填到 HTML：只显示「有没有配」，需要改就整段重填。
			item.Configured = strings.TrimSpace(item.Value) != ""
			item.Value = ""
		}
		if ts := s.updated[d.Key]; ts > 0 {
			item.Updated = time.Unix(ts, 0).Format("2006-01-02 15:04")
		}
		out = append(out, item)
	}
	return out
}

// Actor 标识操作者，写入审计。
type Actor struct {
	ID        int64
	Name      string
	IP        string
	UserAgent string
	RequestID string
}

// Update 校验并保存整组配置，返回实际变化的键。
//
// 只写发生变化的行；提交了未登记的键直接报错，避免把数据库当草稿本。
// 写入与审计在同一个事务里提交，失败整体回滚（缓存也不会刷新）。
func Update(ctx context.Context, db *sql.DB, log *slog.Logger,
	values map[string]string, actor Actor) ([]string, error) {
	// 先做纯校验，不碰数据库。
	defs := snapshotDefinitions()
	normalised := make(map[string]string, len(values))
	for key, raw := range values {
		d, ok := DefinitionOf(key)
		if !ok {
			return nil, fmt.Errorf("%w：未知配置项 %s", ErrInvalidSetting, key)
		}
		v := strings.TrimSpace(raw)
		// 密钥：留空表示保持现值，非空才覆盖。不能走下面的「留空恢复默认」，
		// 否则每次保存设置页都会把密钥清空。
		if d.Kind == KindSecret {
			if v == "" {
				continue
			}
			if utf8.RuneCountInString(v) > d.MaxRunes {
				return nil, fmt.Errorf("%w：%s不能超过 %d 个字符", ErrInvalidSetting, d.Label, d.MaxRunes)
			}
			normalised[key] = v
			continue
		}
		// 开关：复选框不勾选时字段不会提交，因此「空值」必须解释成关闭，
		// 不能沿用文本框那套「留空恢复默认」。
		if d.Kind == KindBool {
			switch v {
			case "1", "true", "on":
				normalised[key] = "1"
			case "", "0", "false":
				normalised[key] = "0"
			default:
				return nil, fmt.Errorf("%w：%s只能是开或关", ErrInvalidSetting, d.Label)
			}
			continue
		}
		// 字符类别：校验未知值并按固定顺序规范化；空选是非法输入。
		if d.Kind == KindClassList {
			classes, err := security.ParsePasswordClasses(v)
			if err != nil {
				return nil, fmt.Errorf("%w：%s：%v", ErrInvalidSetting, d.Label, err)
			}
			normalised[key] = strings.Join(classes, ",")
			continue
		}
		// 留空表示"恢复默认值"：与帮助文案「留空会回退为 GoWeb」保持一致，
		// 让管理员改过站点名称后仍能方便地改回来。
		if v == "" {
			v = d.Default
		}
		if d.Kind != KindInt && utf8.RuneCountInString(v) > d.MaxRunes {
			return nil, fmt.Errorf("%w：%s不能超过 %d 个字符", ErrInvalidSetting, d.Label, d.MaxRunes)
		}
		switch d.Kind {
		case KindImage:
			// 图片项的值只能是上传接口生成的文件名，或空串（表示清除）。
			// 不接受任意路径，避免把设置页当成写文件入口。
			if v != "" && !validImageFileName(v) {
				return nil, fmt.Errorf("%w：%s只能通过上传按钮设置", ErrInvalidSetting, d.Label)
			}
		case KindInt:
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w：%s必须是整数", ErrInvalidSetting, d.Label)
			}
			if n < d.Min || n > d.Max {
				return nil, fmt.Errorf("%w：%s需在 %d-%d 之间", ErrInvalidSetting, d.Label, d.Min, d.Max)
			}
			v = strconv.FormatInt(n, 10)
		case KindIPList:
			norm, err := security.NormalizeIPWhitelist(v)
			if err != nil {
				return nil, fmt.Errorf("%w：%s中%v", ErrInvalidSetting, d.Label, err)
			}
			v = norm
			if v != "" && strings.TrimSpace(actor.IP) != "" {
				allowed, err := security.IPAllowed(actor.IP, v)
				if err != nil {
					return nil, fmt.Errorf("%w：无法校验当前登录 IP：%v", ErrInvalidSetting, err)
				}
				if !allowed {
					return nil, fmt.Errorf("%w：新白名单不包含你当前登录的 IP（%s），保存后会把自己锁在外面",
						ErrInvalidSetting, actor.IP)
				}
			}
		}
		// 邮件相关的两项在保存时就校验，避免等到第一次发信才发现写错。
		switch key {
		case "smtp_from":
			if err := security.ValidateEmail(v); err != nil {
				return nil, fmt.Errorf("%w：%s：%v", ErrInvalidSetting, d.Label, err)
			}
		case "site_base_url":
			if v != "" {
				u, err := url.Parse(v)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return nil, fmt.Errorf("%w：%s需形如 https://gw.example.com", ErrInvalidSetting, d.Label)
				}
				v = strings.TrimRight(v, "/")
			}
		}
		normalised[key] = v
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin settings update: %w", err)
	}
	defer tx.Rollback()
	qt := store.New(db).WithTx(tx)
	rows, err := qt.ListSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	current := Defaults()
	for _, row := range rows {
		if _, ok := DefinitionOf(row.Key); ok {
			current[row.Key] = row.Value
		}
	}
	changed := make([]string, 0, len(normalised))
	now := time.Now().Unix()
	for _, d := range defs {
		v, ok := normalised[d.Key]
		if !ok || v == current[d.Key] {
			continue
		}
		if err := qt.UpsertSetting(ctx, store.UpsertSettingParams{
			Key: d.Key, Value: v, UpdatedAt: now,
		}); err != nil {
			return nil, fmt.Errorf("save setting %s: %w", d.Key, err)
		}
		changed = append(changed, d.Key)
	}
	if len(changed) == 0 {
		// 没有变化就不写审计，避免“保存成功”噪声淹没真正的改动。
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit settings: %w", err)
		}
		return changed, nil
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "settings", Action: "update", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		RequestID: actor.RequestID, TargetType: "setting", TargetID: strings.Join(changed, ","),
		Detail: map[string]any{"changed": changed},
	}); err != nil {
		return nil, fmt.Errorf("audit settings update: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit settings: %w", err)
	}
	return changed, nil
}

// ResetDefaults 删除所有已登记配置项，让它们回到代码里的默认值。
//
// 采用删除而不是把默认值写进表：默认值是代码的一部分，未来调整默认值后，
// “恢复默认”应当跟着新默认走，而不是被一行旧值钉死。
func ResetDefaults(ctx context.Context, db *sql.DB, log *slog.Logger,
	actor Actor) ([]string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin settings reset: %w", err)
	}
	defer tx.Rollback()
	qt := store.New(db).WithTx(tx)
	rows, err := qt.ListSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	defs := snapshotDefinitions()
	current := Defaults()
	existing := make(map[string]bool, len(rows))
	for _, row := range rows {
		if _, ok := DefinitionOf(row.Key); !ok {
			continue
		}
		existing[row.Key] = true
		current[row.Key] = row.Value
	}
	changed := make([]string, 0, len(existing))
	for _, d := range defs {
		if !existing[d.Key] {
			continue
		}
		if err := qt.DeleteSetting(ctx, d.Key); err != nil {
			return nil, fmt.Errorf("delete setting %s: %w", d.Key, err)
		}
		if current[d.Key] != d.Default {
			changed = append(changed, d.Key)
		}
	}
	if len(changed) == 0 {
		// 没有任何非默认值，删除默认行也不会改变界面，不写审计噪声。
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit settings reset: %w", err)
		}
		return changed, nil
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "settings", Action: "reset", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		RequestID: actor.RequestID, TargetType: "setting", TargetID: strings.Join(changed, ","),
		Detail: map[string]any{"changed": changed},
	}); err != nil {
		return nil, fmt.Errorf("audit settings reset: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit settings reset: %w", err)
	}
	return changed, nil
}
