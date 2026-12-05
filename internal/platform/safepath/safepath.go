// Package safepath 在创建或修改文件之前检查路径没有被链接劫持。
//
// MkdirAll、OpenFile、Chmod 都会跟随符号链接：data/media 被换成目录联接后，
// 写品牌图片会落进 /outside/branding，0700 权限也会打在链接目标上。服务安装
// 有预检查兜底，但普通前台启动、reset-admin 和运行期上传都不走那条路，所以
// 每个会落盘的入口都必须自己检查。
//
// 检查覆盖整条路径，而不只是最后一级：中间任何一级被换成链接，最终目录本身
// 仍然是"真实目录"，只看最后一级查不出来。
package safepath

import (
	"fmt"
	"os"
	"path/filepath"
)

// Dir 要求 path 的每一级父目录都是真实目录，且 path 本身不存在（随后会被
// 创建）或者是真实目录。符号链接、目录联接、以及不是目录的普通文件都会被
// 拒绝。
func Dir(path, what string) error {
	for _, p := range chain(path) {
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			// 这一级还不存在，后面几级更不存在，交给调用方 MkdirAll 创建。
			return nil
		}
		if err != nil {
			return fmt.Errorf("stat %s %s: %w", what, p, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s %s 是符号链接：拒绝启动，避免数据和权限写到链接目标", what, p)
		}
		// 先判 Reparse Point 再判 IsDir：Windows 的目录联接在 Lstat 里可能既不是
		// 目录也不是符号链接，只报"不是目录"会掩盖真正原因。
		if err := rejectLinkedDir(fi, p); err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s %s 不是目录", what, p)
		}
	}
	return nil
}

// File 要求 path 的每一级父目录都是真实目录，且 path 本身不存在（随后会被
// 创建）或者是普通文件。OpenFile 与 Chmod 都会跟随符号链接，所以这个检查
// 必须先于它们执行。
func File(path, what string) error {
	clean := filepath.Clean(path)
	if err := Dir(filepath.Dir(clean), what); err != nil {
		return err
	}
	fi, err := os.Lstat(clean)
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

// OpenFile 是 os.OpenFile 的安全版本：先按 File 确认整条路径，再打开；
// Unix 上带 O_NOFOLLOW，关掉"检查之后被替换成符号链接"的窗口。
//
// 多几次 Lstat 的开销可以忽略，换来的是所有落盘入口同一套判断。
func OpenFile(path string, flag int, perm os.FileMode, what string) (*os.File, error) {
	if err := File(path, what); err != nil {
		return nil, err
	}
	return openFile(path, flag, perm)
}

// chain 返回从卷根到 path 自身的各级路径，按由外到内的顺序。
func chain(path string) []string {
	clean := filepath.Clean(path)
	var out []string
	for {
		out = append(out, clean)
		parent := filepath.Dir(clean)
		if parent == clean {
			break
		}
		clean = parent
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
