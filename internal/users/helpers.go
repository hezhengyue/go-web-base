package users

import "strconv"

// 用户管理的所有子路径都挂在 /admin/users 下：系统模块与业务路由彻底分层。
func userPath(id int64, action string) string {
	return "/admin/users/" + strconv.FormatInt(id, 10) + "/" + action
}

// rolePath 返回角色详情/保存地址。
func rolePath(id int64) string {
	return "/admin/roles/" + strconv.FormatInt(id, 10)
}

// levelLabel 把权限级别转换成界面文案。
func levelLabel(level string) string {
	switch level {
	case "read":
		return "只读"
	case "write":
		return "管理"
	default:
		return "无权限"
	}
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
