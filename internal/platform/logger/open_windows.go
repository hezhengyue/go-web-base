//go:build windows

package logger

import "os"

// openLogFile 在 Windows 上没有 O_NOFOLLOW 可用：Reparse Point 与多硬链接
// 已经由调用方的 safepath.File 拒绝，这里保持普通打开。（CreateFile 的
// FILE_FLAG_OPEN_REPARSE_POINT 只会打开链接自身、永远写不到目标，拿来写
// 日志反而会把日志丢掉。）
func openLogFile(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}
