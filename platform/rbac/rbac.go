// Package rbac 是权限目录与授权规则的唯一来源。
//
// 模型刻意保持简单，参考 iKuai 的「超级管理员 + 权限组」：
//
//   - 一个用户只对应一个角色（权限组）。
//   - 每个业务模块只有三个状态：无权限 / 只读 / 管理，「管理」包含「只读」。
//   - 权限点由代码注册；角色与权限的对应关系存数据库。
//
// 安全边界只有一条通用规则：非超级管理员授出的权限必须是自己已经拥有的
// 权限的子集。除此之外都是固定硬规则（内置角色不可改、最后一个管理员受
// 保护、普通账号动不了管理员账号），不引入权限继承、授权范围引擎或委派。
package rbac

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// 内置角色只有超级管理员。其他角色由管理员在「角色与权限」页面按需创建。
const (
	SystemAdminCode = "admin"
)

// 权限点常量。模块级：只读 + 管理（管理包含只读）。
// 非超级管理员要拿到 roles:write，必须自身已拥有 roles:write，且授出的
// 角色权限不能超出自己的权限集合；服务层会逐项校验，避免提权。
const (
	PermUsersRead     = "users:read"
	PermUsersWrite    = "users:write"
	PermRolesRead     = "roles:read"
	PermRolesWrite    = "roles:write"
	PermAuditRead     = "audit:read"
	PermSettingsRead  = "settings:read"
	PermSettingsWrite = "settings:write"
	PermBackupRead    = "backup:read"
	PermBackupWrite   = "backup:write"
	PermTasksRead     = "tasks:read"
	PermTasksWrite    = "tasks:write"
)

// Permission 是一个可授予的权限点。
type Permission struct {
	Code  string // 稳定代码，例如 users:read
	Label string // 界面文案
}

// Module 是一组权限点，界面上按模块成组显示。
// 只声明一个权限点的模块（如审计日志）只有「无权限 / 只读」两种状态。
type Module struct {
	Key         string
	Label       string
	Permissions []Permission
}

// Level 是模块权限的三种状态。Value 是表单里提交的值。
type Level struct {
	Value string
	Label string
}

// Levels 是界面上的三选一控件顺序：无权限 / 只读 / 管理。
var Levels = []Level{
	{Value: "none", Label: "无权限"},
	{Value: "read", Label: "只读"},
	{Value: "write", Label: "管理"},
}

// coreModules 是 Base 内置权限目录，顺序即界面分组顺序。
// 业务模块通过 baseapp.Module.Permissions 注册，启动时拼到目录末尾。
var coreModules = []Module{
	{Key: "users", Label: "用户管理", Permissions: []Permission{
		{Code: PermUsersRead, Label: "只读"},
		{Code: PermUsersWrite, Label: "管理（含只读）"},
	}},
	{Key: "roles", Label: "角色与权限", Permissions: []Permission{
		{Code: PermRolesRead, Label: "只读"},
		{Code: PermRolesWrite, Label: "管理（含只读）"},
	}},
	// 审计日志只有只读：记录型数据不允许普通用户修改、伪造或删除。
	{Key: "audit", Label: "审计日志", Permissions: []Permission{
		{Code: PermAuditRead, Label: "只读"},
	}},
	{Key: "settings", Label: "系统设置", Permissions: []Permission{
		{Code: PermSettingsRead, Label: "只读"},
		{Code: PermSettingsWrite, Label: "管理（含只读）"},
	}},
	{Key: "backup", Label: "备份", Permissions: []Permission{
		{Code: PermBackupRead, Label: "只读"},
		{Code: PermBackupWrite, Label: "管理（含只读）"},
	}},
	{Key: "tasks", Label: "任务中心", Permissions: []Permission{
		{Code: PermTasksRead, Label: "只读"},
		{Code: PermTasksWrite, Label: "管理（含只读）"},
	}},
}

var (
	catalogMu sync.RWMutex
	catalog   = cloneModules(coreModules)
)

func cloneModules(src []Module) []Module {
	out := make([]Module, len(src))
	for i, m := range src {
		perms := make([]Permission, len(m.Permissions))
		copy(perms, m.Permissions)
		out[i] = Module{Key: m.Key, Label: m.Label, Permissions: perms}
	}
	return out
}

// ReadWriteModule 构造标准的「只读 + 管理」模块权限目录。
// 业务项目通常直接用这个辅助函数，避免手写 code 与模块 key 不一致。
func ReadWriteModule(key, label string) Module {
	key = strings.TrimSpace(key)
	return Module{Key: key, Label: label, Permissions: []Permission{
		{Code: key + ":read", Label: "只读"},
		{Code: key + ":write", Label: "管理（含只读）"},
	}}
}

// ReadOnlyModule 构造只有只读权限的模块目录（例如记录、日志类模块）。
func ReadOnlyModule(key, label string) Module {
	key = strings.TrimSpace(key)
	return Module{Key: key, Label: label, Permissions: []Permission{
		{Code: key + ":read", Label: "只读"},
	}}
}

// Configure 用「Base 内置目录 + 业务模块目录」重建进程权限目录。
// 平台按单进程单实例设计（appstate、SQLite 单连接均为进程级），因此目录在
// 启动阶段一次性发布；重复 key 或权限点、或试图覆盖内置模块会直接报错。
func Configure(extra ...Module) error {
	combined := make([]Module, 0, len(coreModules)+len(extra))
	combined = append(combined, cloneModules(coreModules)...)
	seenModules := make(map[string]bool, len(combined)+len(extra))
	seenPerms := make(map[string]bool, len(combined)*2)
	for _, m := range combined {
		seenModules[m.Key] = true
		for _, p := range m.Permissions {
			seenPerms[p.Code] = true
		}
	}
	for _, m := range extra {
		if strings.TrimSpace(m.Key) == "" || strings.TrimSpace(m.Label) == "" {
			return fmt.Errorf("权限模块缺少 key 或名称")
		}
		if seenModules[m.Key] {
			return fmt.Errorf("权限模块 %q 重复注册", m.Key)
		}
		if len(m.Permissions) < 1 || len(m.Permissions) > 2 {
			return fmt.Errorf("权限模块 %q 只能声明 1（只读）或 2（只读 + 管理）个权限点", m.Key)
		}
		cp := Module{Key: m.Key, Label: m.Label, Permissions: make([]Permission, len(m.Permissions))}
		copy(cp.Permissions, m.Permissions)
		for i, p := range cp.Permissions {
			if strings.TrimSpace(p.Code) == "" || strings.TrimSpace(p.Label) == "" {
				return fmt.Errorf("权限模块 %q 的第 %d 个权限点缺少 code 或名称", m.Key, i+1)
			}
			wantSuffix := ":read"
			if i == 1 {
				wantSuffix = ":write"
			}
			if p.Code != m.Key+wantSuffix {
				return fmt.Errorf("权限模块 %q 的权限点 %q 必须命名为 %q", m.Key, p.Code, m.Key+wantSuffix)
			}
			if seenPerms[p.Code] {
				return fmt.Errorf("权限点 %q 重复注册", p.Code)
			}
			seenPerms[p.Code] = true
		}
		seenModules[m.Key] = true
		combined = append(combined, cp)
	}
	catalogMu.Lock()
	catalog = combined
	catalogMu.Unlock()
	return nil
}

// ResetCatalog 恢复为 Base 内置权限目录。供测试和运行时关闭后清理全局状态。
func ResetCatalog() {
	catalogMu.Lock()
	catalog = cloneModules(coreModules)
	catalogMu.Unlock()
}

func snapshotModules() []Module {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return cloneModules(catalog)
}

// Modules 返回当前权限目录的副本：调用方拿到的是自己的切片，
// 改它不会污染全局登记表。
func Modules() []Module { return snapshotModules() }

// HasManage 报告该模块是否支持「管理」级别。审计日志这类记录型模块没有。
func HasManage(m Module) bool { return len(m.Permissions) > 1 }

// LevelOf 计算权限集合在某个模块上的级别：none / read / write。
func LevelOf(perms []string, m Module) string {
	if HasManage(m) && Allows(perms, m.Permissions[1].Code) {
		return "write"
	}
	if Allows(perms, m.Permissions[0].Code) {
		return "read"
	}
	return "none"
}

// PermissionsFromLevels 把界面提交的「模块 → 级别」映射转换成权限点集合。
// 缺少的模块按无权限处理；给不支持管理的模块提交 write 会报错。
func PermissionsFromLevels(levels map[string]string) ([]string, error) {
	mods := snapshotModules()
	out := make([]string, 0, len(mods)*2)
	for _, m := range mods {
		level := strings.TrimSpace(levels[m.Key])
		if level == "" {
			level = "none"
		}
		switch level {
		case "none":
			// 无权限：不写入任何权限点。
		case "read":
			out = append(out, m.Permissions[0].Code)
		case "write":
			if !HasManage(m) {
				return nil, fmt.Errorf("模块「%s」不提供管理权限", m.Label)
			}
			out = append(out, m.Permissions[1].Code)
		default:
			return nil, fmt.Errorf("模块「%s」的权限级别不合法：%s", m.Label, level)
		}
	}
	return ValidatePermissions(out)
}

// All 返回按目录顺序展开的全部权限点。
func All() []Permission {
	mods := snapshotModules()
	out := make([]Permission, 0, len(mods)*2)
	for _, m := range mods {
		out = append(out, m.Permissions...)
	}
	return out
}

// Codes 返回全部权限点代码，顺序与目录一致。
func Codes() []string {
	all := All()
	out := make([]string, 0, len(all))
	for _, p := range all {
		out = append(out, p.Code)
	}
	return out
}

// Exists 报告权限点是否在目录中注册过。
func Exists(code string) bool {
	for _, p := range All() {
		if p.Code == code {
			return true
		}
	}
	return false
}

// Label 返回权限点的界面文案；未注册的代码原样返回。
func Label(code string) string {
	for _, p := range All() {
		if p.Code == code {
			return p.Label
		}
	}
	return code
}

// Has 报告集合里是否原样包含某个权限点。
func Has(perms []string, code string) bool {
	for _, p := range perms {
		if p == code {
			return true
		}
	}
	return false
}

// Allows 判断集合是否允许某个权限点，并实现「管理包含查看」：
// 持有 users:write 的账号自动通过 users:read 的检查。
func Allows(perms []string, code string) bool {
	if Has(perms, code) {
		return true
	}
	if strings.HasSuffix(code, ":read") {
		return Has(perms, strings.TrimSuffix(code, ":read")+":write")
	}
	return false
}

// IsSystemRole 报告该角色是否是受保护的内置超级管理员角色。
func IsSystemRole(code string) bool { return code == SystemAdminCode }

// EffectivePermissions 计算账号的最终权限。
//
// 持有内置 admin 角色时直接返回当前代码注册的全部权限点：以后新增业务
// 模块时管理员立刻拥有新权限，不会因为某次迁移漏写而被挡在新功能外。
// 其他角色以数据库里的 role_permissions 为准。
func EffectivePermissions(roleCode string, stored []string) []string {
	if roleCode == SystemAdminCode {
		return Codes()
	}
	return SortedByCatalog(stored)
}

// SortedByCatalog 把权限点按目录顺序排序，未知代码排在最后。
func SortedByCatalog(codes []string) []string {
	all := All()
	order := make(map[string]int, len(all))
	for i, p := range all {
		order[p.Code] = i
	}
	out := Normalise(codes)
	sort.SliceStable(out, func(i, j int) bool {
		oi, iok := order[out[i]]
		oj, jok := order[out[j]]
		switch {
		case iok && jok:
			return oi < oj
		case iok:
			return true
		case jok:
			return false
		default:
			return out[i] < out[j]
		}
	})
	return out
}

// Normalise 去空格、去重，并丢弃空串。不校验是否存在。
func Normalise(codes []string) []string {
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

// ValidatePermissions 校验一组权限点：必须全部已注册，且数量合理。
// 勾了「管理」就自动补上同模块的「查看」，保证权限集合显式完整。
func ValidatePermissions(codes []string) ([]string, error) {
	codes = Normalise(codes)
	all := All()
	known := make(map[string]bool, len(all))
	for _, p := range all {
		known[p.Code] = true
	}
	if len(codes) > len(all)*2 {
		return nil, fmt.Errorf("权限点数量超出上限")
	}
	for _, c := range codes {
		if !known[c] {
			return nil, fmt.Errorf("未注册的权限点：%s", c)
		}
	}
	for _, c := range codes {
		if strings.HasSuffix(c, ":write") {
			read := strings.TrimSuffix(c, ":write") + ":read"
			if known[read] && !Has(codes, read) {
				codes = append(codes, read)
			}
		}
	}
	return SortedByCatalog(codes), nil
}

// Covers 判断 actor 的权限是否覆盖 target 的每一项。
// 这是本模板唯一的授权范围规则：不能授出自己都没有的权限。
func Covers(actorPermissions, target []string) bool {
	for _, p := range target {
		if !Allows(actorPermissions, p) {
			return false
		}
	}
	return true
}

// 角色名称规则：1-64 个字符，创建后不可修改，因此直接作为角色的对外标识。
func ValidateRoleName(name string) error {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	if n < 1 || n > 64 {
		return fmt.Errorf("角色名称需在 1-64 个字符之间")
	}
	return nil
}

// RoleNameKey 生成角色名称的数据库唯一键：去掉首尾空白后，把每个 rune 映射
// 到其 Unicode 简单折叠环里的最小 code point。这样 Σ、σ、ς 会得到同一个键，
// 与 strings.EqualFold 的逐 rune 语义一致；SQLite 的 NOCASE 只折叠 ASCII，
// 不能覆盖这类 Unicode 变体，必须单独存这一列并建唯一索引。
func RoleNameKey(name string) string {
	name = strings.TrimSpace(name)
	return strings.Map(func(r rune) rune {
		min := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < min {
				min = f
			}
		}
		return min
	}, name)
}

// ValidateRoleDescription 校验说明长度（允许为空）。
func ValidateRoleDescription(desc string) error {
	if utf8.RuneCountInString(strings.TrimSpace(desc)) > 200 {
		return fmt.Errorf("角色说明不能超过 200 个字符")
	}
	return nil
}
