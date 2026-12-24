package users

import (
	"strconv"

	"github.com/your-org/go-web-base/internal/platform/rbac"
)

// 用户管理的所有子路径都挂在 /admin/users 下：系统模块与业务路由彻底分层。
func userPath(id int64, action string) string {
	return "/admin/users/" + strconv.FormatInt(id, 10) + "/" + action
}

// rolePath 返回角色详情/保存地址。
func rolePath(id int64) string {
	return "/admin/roles/" + strconv.FormatInt(id, 10)
}

// levelLabel 把权限级别转换成界面文案。
// 单权限点模块（审计日志只有「只读」）没有「管理」这一档，直接用权限点
// 自己的文案，避免出现「审计日志：只读」这种把格子名重复一遍的行。
func levelLabel(m rbac.Module, level string) string {
	switch level {
	case "read":
		if !rbac.HasManage(m) {
			return m.Permissions[0].Label
		}
		return "只读"
	case "write":
		return "管理"
	default:
		return "无权限"
	}
}

// levelOptionLabel 是权限编辑表单里单选项的文案：单权限点模块把「只读」
// 换成它自己的名字。
func levelOptionLabel(m rbac.Module, l rbac.Level) string {
	if !rbac.HasManage(m) && l.Value == "read" {
		return m.Permissions[0].Label
	}
	return l.Label
}

func nextStatus(status string) string {
	if status == "active" {
		return "disabled"
	}
	return "active"
}

func actionLabel(status string) string {
	if status == "active" {
		return "停用"
	}
	return "启用"
}

func statusLabel(status string) string {
	switch status {
	case "active":
		return "启用中"
	case "disabled":
		return "已停用"
	default:
		return status
	}
}
