//go:build unix

package safepath

import (
	"fmt"
	"os"
	"syscall"
)

// rejectLinkedFile 拒绝多硬链接的文件：同一个 inode 还挂在别的路径上时，
// chmod 会连带改掉那个文件，写入也会被对方看见。
func rejectLinkedFile(_ os.FileInfo, path, what string) error {
	n, err := Links(path)
	if err != nil {
		return fmt.Errorf("读取 %s %s 的链接数: %w", what, path, err)
	}
	if n > 1 {
		return fmt.Errorf("%s %s 存在多个硬链接（%d）：拒绝启动，chmod 会改到同一 inode 的其他路径", what, path, n)
	}
	return nil
}

// rejectLinkedDir 在 Unix 上不需要额外检查：目录的链接数天然 ≥2（自身一个
// 加 "." 一个），无法用 Nlink 判断是否被硬链接，而目录硬链接本来就不允许
// 由普通用户创建；符号链接已经在 Dir 里用 ModeSymlink 拦住。
func rejectLinkedDir(os.FileInfo, string) error {
	return nil
}

// openFile 带 O_NOFOLLOW：即使文件在 Lstat 与 open 之间被换成符号链接，
// 打开也会直接失败，而不是写到链接目标。
func openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}

// Links 返回文件的硬链接数。Lstat 不跟随符号链接，读到的是链接自身的
// 链接数（通常为 1）。
func Links(path string) (uint64, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("无法读取 %s 的链接数", path)
	}
	return uint64(st.Nlink), nil
}
