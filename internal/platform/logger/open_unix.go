//go:build unix

package logger

import (
	"os"
	"syscall"
)

// openLogFile 用 O_NOFOLLOW 打开当天日志：safepath.File 检查与这次 open
// 之间存在窗口，带 O_NOFOLLOW 时即使文件在窗口里被换成符号链接，open 也
// 会直接失败而不是写到链接目标。
func openLogFile(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
}
