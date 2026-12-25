// Package labels 把审计日志里的内部代码翻成界面文案。
//
// 库里存的是稳定的英文代码（authentication / users / create …），
// 界面上要显示中文。映射集中放在这里，审计页用这一套，
// 避免两处各写一份、以后加事件类型只改一处漏一处。
// 未知代码原样返回，方便发现新增但未翻译的类型，而不是静默吞掉。
package labels

// EventType 事件大类。
func EventType(v string) string {
	switch v {
	case "authentication":
		return "登录认证"
	case "authorization":
		return "权限校验"
	case "data_change":
		return "数据变更"
	case "security":
		return "安全事件"
	case "system":
		return "系统事件"
	default:
		return v
	}
}

// Module 事件发生的模块。认证类事件与事件类型本身同义，返回空串，
// 界面上不再显示「登录认证（认证）」这种重复括号。
func Module(v string) string {
	switch v {
	case "auth":
		return ""
	case "users":
		return "用户"
	case "roles":
		return "角色"
	case "settings":
		return "设置"
	case "audit":
		return "审计"
	case "backup":
		return "备份"
	case "taskcenter":
		return "任务中心"
	case "security":
		return "安全"
	default:
		return v
	}
}

// Action 具体动作。
func Action(v string) string {
	switch v {
	case "login":
		return "登录"
	case "login_blocked":
		return "登录拦截"
	case "lock":
		return "账号锁定"
	case "unlock":
		return "解锁"
	case "logout":
		return "退出登录"
	case "create":
		return "新建"
	case "update":
		return "修改"
	case "reset":
		return "恢复默认"
	case "delete":
		return "删除"
	case "reset_password":
		return "重置密码"
	case "change_password":
		return "修改密码"
	case "password_expired":
		return "口令过期"
	case "purge":
		return "清理"
	case "export":
		return "导出"
	case "export_result":
		return "导出结果"
	case "backup":
		return "备份"
	case "download":
		return "下载"
	case "assign_role", "set_role":
		// set_role 是早期版本写入的历史动作名，老记录仍要能正常显示。
		return "分配角色"
	case "enable":
		return "启用"
	case "disable":
		return "停用"
	case "access":
		return "访问"
	default:
		return v
	}
}

// Outcome 事件结果。
func Outcome(v string) string {
	switch v {
	case "success":
		return "成功"
	case "failure":
		return "失败"
	default:
		return v
	}
}

// TargetType 目标对象类型。
func TargetType(v string) string {
	switch v {
	case "user", "users":
		return "用户"
	case "role":
		return "角色"
	case "setting":
		return "配置项"
	case "session":
		return "会话"
	case "route":
		return "路由"
	case "backup":
		return "备份"
	case "audit_log":
		return "审计记录"
	case "task_center_tasks":
		return "任务记录"
	default:
		return v
	}
}

// ModuleFor 返回审计行里的模块角标，已经带好中文括号；空串表示不必显示。
// 模块与事件类型同义时（如「登录认证（认证）」）就不重复，否则只是噪声。
func ModuleFor(eventType, module string) string {
	m := Module(module)
	if m == "" || m == EventType(eventType) {
		return ""
	}
	return "（" + m + "）"
}
