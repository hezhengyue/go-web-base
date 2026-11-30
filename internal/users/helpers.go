package users

import "strconv"

func userPath(id int64, action string) string {
	return "/users/" + strconv.FormatInt(id, 10) + "/" + action
}

func nextStatus(status string) string {
	if status == "active" {
		return "disabled"
	}
	return "active"
}

func actionLabel(status string) string {
	if status == "active" {
		return "Disable"
	}
	return "Enable"
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
