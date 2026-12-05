// Package safepath 在创建或修改文件之前检查路径没有被链接劫持。
//
// MkdirAll、OpenFile、Chmod 都会跟随符号链接：data/media 被换成目录联接后，
// 写品牌图片会落进 /outside/branding，0700 权限也会打在链接目标上。服务安装
// 有预检查兜底，但普通前台启动、reset-admin 和运行期上传都不走那条路，所以
// 每个会落盘的入口都必须自己检查。
//
// 检查覆盖整条路径，而不只是最后一级：中间任何一级被换成链接，最终目录本身
// 仍然是"真实目录"，只看最后一级查不出来。
//
// Dir / File 会返回规范化后的路径，调用方必须用它执行后续的 MkdirAll、Chmod、
// Remove 等操作。传入含 ".." 的路径直接拒绝：`filepath.Clean` 会把
// `link/../x` 折成 `x`，但内核解析时会先跟随 link 再处理 `..`，检查路径与
// 实际操作路径就分叉了。
package safepath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dir 要求 path 的每一级父目录都是真实目录，且 path 本身不存在（随后会被
// 创建）或者是真实目录。符号链接、目录联接、以及不是目录的普通文件都会被
// 拒绝。返回规范化后的路径。
func Dir(path, what string) (string, error) {
	clean, err := cleanPath(path, what)
	if err != nil {
		return "", err
	}
	for _, p := range chain(clean) {
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			// 这一级还不存在，后面几级更不存在，交给调用方 MkdirAll 创建。
			return clean, nil
		}
		if err != nil {
			return "", fmt.Errorf("stat %s %s: %w", what, p, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s %s 是符号链接：拒绝启动，避免数据和权限写到链接目标", what, p)
		}
		// 先判 Reparse Point 再判 IsDir：Windows 的目录联接在 Lstat 里可能既不是
		// 目录也不是符号链接，只报"不是目录"会掩盖真正原因。
		if err := rejectLinkedDir(fi, p); err != nil {
			return "", err
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("%s %s 不是目录", what, p)
		}
	}
	return clean, nil
}

// File 要求 path 的每一级父目录都是真实目录，且 path 本身不存在（随后会被
// 创建）或者是普通文件。OpenFile 与 Chmod 都会跟随符号链接，所以这个检查
// 必须先于它们执行。返回规范化后的路径。
func File(path, what string) (string, error) {
	clean, err := cleanPath(path, what)
	if err != nil {
		return "", err
	}
	if _, err := Dir(filepath.Dir(clean), what); err != nil {
		return "", err
	}
	fi, err := os.Lstat(clean)
	if os.IsNotExist(err) {
		return clean, nil
	}
	if err != nil {
		return "", fmt.Errorf("stat %s %s: %w", what, clean, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s %s 是符号链接：拒绝启动，避免读写或修改外部文件权限", what, clean)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s %s 不是普通文件", what, clean)
	}
	if err := rejectLinkedFile(fi, clean, what); err != nil {
		return "", err
	}
	return clean, nil
}

// OpenFile 是 os.OpenFile 的安全版本：先按 File 确认整条路径，再用同一个
// 规范化路径打开。Unix 带 O_NOFOLLOW；Windows 用 CreateFile 打开句柄后再
// 检查句柄属性，都不给"检查之后被换成链接"留窗口。
func OpenFile(path string, flag int, perm os.FileMode, what string) (*os.File, error) {
	clean, err := File(path, what)
	if err != nil {
		return nil, err
	}
	return openFile(clean, flag, perm)
}

// cleanPath 拒绝含 ".." 组件的路径，并返回规范化路径。
func cleanPath(path, what string) (string, error) {
	for _, part := range pathParts(path) {
		if part == ".." {
			return "", fmt.Errorf("%s %s 包含 .. 路径组件：拒绝，检查路径与实际操作路径可能不一致", what, path)
		}
	}
	return filepath.Clean(path), nil
}

func pathParts(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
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
