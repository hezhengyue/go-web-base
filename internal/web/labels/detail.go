package labels

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// detailOrder 是审计明细里常见字段的展示顺序与中文名。
// 顺序按"读起来最顺"排列：谁 → 改了什么 → 结果类字段。
var detailOrder = []struct {
	Key   string
	Label string
}{
	{"username", "用户名"},
	{"display_name", "显示名"},
	{"role", "角色"},
	{"roles", "角色"},
	{"previous_role", "原角色"},
	{"new_role", "新角色"},
	{"previous_roles", "原角色"},
	{"new_roles", "新角色"},
	{"role_name", "角色名称"},
	{"permissions", "权限"},
	{"previous_permissions", "原权限"},
	{"status", "状态"},
	{"previous_status", "原状态"},
	{"new_status", "新状态"},
	{"changed", "变更项"},
	{"user_count", "账号数"},
	{"target", "目标"},
	{"reason", "原因"},
	{"field", "字段"},
	{"count", "数量"},
	{"page", "页码"},
	{"page_size", "每页"},
	{"q", "搜索词"},
	{"must_change_password", "需改密"},
	{"error", "错误"},
}

// detailValues 把库里存的内部代码翻成界面文案。
// 只翻译取值有限的枚举，其余原样显示，避免把角色代码等误译。
var detailValues = map[string]string{
	"active":   "启用中",
	"disabled": "停用",
	"success":  "成功",
	"failure":  "失败",
	"true":     "是",
	"false":    "否",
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
		if text := formatDetailValue(value); text != "" {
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
		if text := formatDetailValue(fields[key]); text != "" {
			parts = append(parts, key+"："+text)
		}
	}
	return strings.Join(parts, "；")
}

// formatDetailValue 把 JSON 值压成单行文本。空字符串与 null 直接省略，
// 避免出现「原因：」这种只有标签没有内容的碎片。
func formatDetailValue(v any) string {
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
			return strconv.FormatInt(int64(value), 10)
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	case []any:
		items := make([]string, 0, len(value))
		for _, item := range value {
			if text := formatDetailValue(item); text != "" {
				items = append(items, text)
			}
		}
		return strings.Join(items, "、")
	default:
		return fmt.Sprint(value)
	}
}
