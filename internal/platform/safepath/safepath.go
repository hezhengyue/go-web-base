// Package safepath 在创建或修改文件之前检查路径没有被链接劫持。
//
// MkdirAll、OpenFile、Chmod 都会跟随符号链接：data/ 被换成目录联接后，
// 0700 会打在链接目标上，数据库也会写进别人的目录。服务安装有预检查兜底，
// 但普通前台启动和 reset-admin 都不走那条路，所以 Database.Open、日志目录
// 创建这类会落盘的入口必须自己先检查一次。
package safepath

import (
	"fmt"
	"os"
)

// Dir 要求 path 不存在（随后会被创建）或者是真实目录。
// 符号链接、目录联接、以及不是目录的普通文件都会被拒绝。
func Dir(path, what string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s %s: %w", what, path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s 是符号链接：拒绝启动，避免数据和权限写到链接目标", what, path)
	}
	// 先判 Reparse Point 再判 IsDir：Windows 的目录联接在 Lstat 里可能既不是
	// 目录也不是符号链接，只报"不是目录"会掩盖真正原因。
	if err := rejectLinkedDir(fi, path); err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s %s 不是目录", what, path)
	}
	return nil
}

// File 要求 path 不存在（随后会被创建）或者是普通文件。
// OpenFile 与 Chmod 都会跟随符号链接，所以这个检查必须先于它们执行。
func File(path, what string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s %s: %w", what, path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s 是符号链接：拒绝启动，避免读写或修改外部文件权限", what, path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s %s 不是普通文件", what, path)
	}
	return rejectLinkedFile(fi, path, what)
}
