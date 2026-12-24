package users

import (
	"strconv"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/csvschema"
	"github.com/your-org/go-web-base/internal/platform/security"
)

// userSchema 是用户表在 CSV 里的唯一字段定义。导入解析、导出表头、导入模板
// 三处都从这里派生，不再各自维护一份表头。
//
// 方向规则（与 docs/csv-schema.md 一致）：
//   - ID、状态、创建时间只导出：它们是给人和归档看的，CSV 不是改状态的通道；
//   - 密码、密码哈希、会话一律不出现：初始密码由系统随机生成后只走邮件；
//   - display_name、role 可导入可不填：显示名留空用用户名，角色留空不分配。
var userSchema = csvschema.Schema{Fields: []csvschema.Field{
	{
		Key:         "id",
		Header:      "ID",
		Export:      true,
		Description: "只导出，导入时忽略",
	},
	{
		Key:         "username",
		Header:      "用户名",
		Aliases:     []string{"username"},
		Import:      true,
		Export:      true,
		Required:    true,
		Example:     "zhangsan",
		Description: "必填，2–64 位，汉字/字母/数字及 . _ -",
		Normalize:   func(v string) (string, error) { return security.NormaliseUsername(v), nil },
	},
	{
		Key:         "display_name",
		Header:      "显示名",
		Aliases:     []string{"display_name"},
		Import:      true,
		Export:      true,
		Example:     "张三",
		Description: "可选，留空时用用户名",
		Normalize:   func(v string) (string, error) { return strings.TrimSpace(v), nil },
	},
	{
		Key:      "email",
		Header:   "邮箱",
		Aliases:  []string{"email"},
		Import:   true,
		Export:   true,
		Required: true,
		// 示例故意留空：example.com 不可收信，填进去会让"下载模板直接上传"
		// 看起来可用，实际要么被 SMTP 拒绝，要么投递后退信、账号却已保留。
		Example:     "",
		Description: "必填，请填写真实可接收邮件的邮箱",
		Normalize:   func(v string) (string, error) { return security.NormaliseEmail(v), nil },
	},
	{
		Key:         "role",
		Header:      "角色",
		Aliases:     []string{"role"},
		Import:      true,
		Export:      true,
		Example:     "", // 全新实例没有业务角色，写死示例值会让模板"下载即失败"
		Description: "可选，填角色名称，不能填「超级管理员」",
		Normalize:   func(v string) (string, error) { return strings.TrimSpace(v), nil },
	},
	{
		Key:         "status",
		Header:      "状态",
		Export:      true,
		Description: "只导出，导入时忽略（CSV 不能改状态）",
		Format:      statusLabel,
	},
	{
		Key:         "created_at",
		Header:      "创建时间",
		Export:      true,
		Description: "只导出，导入时忽略",
		Format:      formatUnixTime,
	},
}}

// formatUnixTime 把导出值里的 Unix 秒转成管理员看得懂的时间。解析失败时
// 原样输出，不吞掉数据。
func formatUnixTime(v string) string {
	sec, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return v
	}
	return time.Unix(sec, 0).Format("2006-01-02 15:04:05")
}
