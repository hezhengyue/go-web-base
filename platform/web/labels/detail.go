package labels

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// detailOrder 是审计明细里常见字段的展示顺序与中文名。
// 顺序按"读起来最顺"排列：谁 → 改了什么 → 结果类字段。
var detailOrder = []struct {
	Key   string
	Label string
}{
	{"username", "用户名"},
	{"display_name", "显示名"},
	{"email", "邮箱"},
	{"role", "角色"},
	{"roles", "角色"},
	{"previous_role", "原角色"},
	{"new_role", "新角色"},
	{"previous_roles", "原角色"},
	{"new_roles", "新角色"},
	{"role_name", "角色名称"},
	{"role_code", "角色代码"},
	{"permissions", "权限"},
	{"previous_permissions", "原权限"},
	{"status", "状态"},
	{"previous_status", "原状态"},
	{"new_status", "新状态"},
	{"changed", "变更项"},
	{"event_type", "事件类型"},
	{"outcome", "结果"},
	{"phase", "阶段"},
	{"size_bytes", "大小（字节）"},
	{"from", "起始日期"},
	{"to", "结束日期"},
	{"user_count", "账号数"},
	{"target", "目标"},
	{"reason", "原因"},
	{"field", "字段"},
	{"count", "数量"},
	{"page", "页码"},
	{"page_size", "每页"},
	{"q", "搜索词"},
	{"must_change_password", "需改密"},
	{"failed_attempts", "失败次数"},
	{"locked_until", "锁定至"},
	{"deleted", "删除"},
	{"retention_days", "保留天数"},
	{"valid_days", "有效天数"},
	{"changed_at", "修改时间"},
	{"expired_at", "过期时间"},
	{"error", "错误"},
}

// detailTimeKeys 是审计里以 Unix 秒存储的时间字段，展示时要格式化，
// 不能把裸时间戳直接丢给界面或 CSV。
var detailTimeKeys = map[string]bool{
	"changed_at": true, "expired_at": true, "locked_until": true,
}

// detailValues 把库里存的内部代码翻成界面文案。
// 只翻译取值有限的枚举，其余原样显示，避免把角色代码等误译。
var detailValues = map[string]string{
	"active":       "启用中",
	"disabled":     "停用",
	"success":      "成功",
	"failure":      "失败",
	"true":         "是",
	"false":        "否",
	"started":      "开始",
	"written":      "写入完成",
	"write_failed": "写入失败",
	"open_failed":  "打开失败",
	"changed":      "已变更",
}

// hiddenDetailKeys 只用于定位目标，已在「目标」列展示，不在明细里重复一遍。
var hiddenDetailKeys = map[string]bool{"target_name": true}

// Detail 把审计明细的 JSON 渲染成「键：值；键：值」。
// 空对象返回空串，解析失败时原样返回，方便发现格式异常而不是静默丢弃。
func Detail(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "null" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return raw
	}
	parts := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, item := range detailOrder {
		value, ok := fields[item.Key]
		if !ok {
			continue
		}
		seen[item.Key] = true
		if hiddenDetailKeys[item.Key] {
			continue
		}
		if text := formatDetailValue(item.Key, value); text != "" {
			parts = append(parts, item.Label+"："+text)
		}
	}
	// 未登记的新字段按字母序追加，既不丢信息，也不打乱已知字段的顺序。
	rest := make([]string, 0, len(fields))
	for key := range fields {
		if !seen[key] && !hiddenDetailKeys[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		if text := formatDetailValue(key, fields[key]); text != "" {
			parts = append(parts, key+"："+text)
		}
	}
	return strings.Join(parts, "；")
}

// formatDetailValue 把 JSON 值压成单行文本。空字符串与 null 直接省略，
// 避免出现「原因：」这种只有标签没有内容的碎片。
func formatDetailValue(key string, v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		value = strings.TrimSpace(value)
		if value == "" {
			return ""
		}
		if label, ok := detailValues[value]; ok {
			return label
		}
		return value
	case bool:
		if value {
			return "是"
		}
		return "否"
	case float64:
		if value == float64(int64(value)) {
			if detailTimeKeys[key] {
				return formatUnixTime(key, int64(value))
			}
			return strconv.FormatInt(int64(value), 10)
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	case []any:
		items := make([]string, 0, len(value))
		for _, item := range value {
			if text := formatDetailValue("", item); text != "" {
				items = append(items, text)
			}
		}
		return strings.Join(items, "、")
	default:
		return fmt.Sprint(value)
	}
}

// formatUnixTime 把 Unix 秒格式化成界面可读的本地时间。locked_until=0
// 表示未锁定，-1 表示管理员把锁定时长设为 0（永久锁定）；其余 <=0 的
// 占位值显示为短横线，不能把永久锁定误读成「未锁定」。
func formatUnixTime(key string, n int64) string {
	if key == "locked_until" {
		if n < 0 {
			return "永久锁定"
		}
		if n == 0 {
			return "未锁定"
		}
	}
	if n <= 0 {
		return "—"
	}
	return time.Unix(n, 0).Format("2006-01-02 15:04:05")
}
