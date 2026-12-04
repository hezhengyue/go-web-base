//go:build windows

package safepath

import (
	"fmt"
	"os"
	"syscall"
)

// hasReparsePoint 判断文件属性里是否带 Reparse Point：符号链接、目录联接
// （junction）、OneDrive 与去重卷的占位文件都属于这一类，都能把读写和权限
// 变更重定向到外部路径。junction 普通用户就能创建，所以不能只靠
// ModeSymlink 判断。Windows 上创建硬链接需要特权，这里不检查链接数。
func hasReparsePoint(fi os.FileInfo, path, what string) (bool, error) {
	st, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false, fmt.Errorf("无法读取 %s %s 的文件属性", what, path)
	}
	return st.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func rejectLinkedFile(fi os.FileInfo, path, what string) error {
	reparse, err := hasReparsePoint(fi, path, what)
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("%s %s 是 Reparse Point：拒绝启动，避免读写和权限变更被重定向到外部路径", what, path)
	}
	return nil
}

func rejectLinkedDir(fi os.FileInfo, path string) error {
	reparse, err := hasReparsePoint(fi, path, "目录")
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("目录 %s 是 Reparse Point：拒绝启动，避免数据写入和权限变更被重定向到外部路径", path)
	}
	return nil
}
