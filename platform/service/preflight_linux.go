//go:build linux

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hezhengyue/go-web-base/platform/database"
)

// PreflightInstallPath runs before app.Open (and therefore before database,
// migration and certificate creation). It protects the application directory
// and rejects symlinks while the process is still only validating the install.
// Prepare runs the same checks again after initialization to close the window
// between preflight and file creation as far as practical.
func PreflightInstallPath(appDir string) error { return PreflightInstallPathFor(appDir, serviceUser) }

// PreflightInstallPathFor is PreflightInstallPath for a custom Linux service account.
func PreflightInstallPathFor(appDir, username string) error {
	if strings.TrimSpace(username) == "" {
		username = serviceUser
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("安装 Linux 服务需要 root 权限，请使用 sudo")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("解析当前可执行文件失败: %w", err)
	}
	if err := checkExecutableFile(exe); err != nil {
		return err
	}
	// Protect the running binary before app.Open and before any later prepare
	// step. Prepare repeats this after initialization.
	if err := os.Chown(exe, 0, 0); err != nil {
		return fmt.Errorf("chown 可执行文件 %s: %w", exe, err)
	}
	if err := os.Chmod(exe, 0755); err != nil {
		return fmt.Errorf("chmod 可执行文件 %s: %w", exe, err)
	}
	if underUserHome(appDir) {
		return fmt.Errorf("应用目录 %s 位于用户主目录下，服务账号 %s 无法可靠访问；请把整个应用目录移到 /opt、/srv 或 /usr/local 下再安装", appDir, username)
	}
	clean := filepath.Clean(appDir)
	if err := os.MkdirAll(clean, 0755); err != nil {
		return fmt.Errorf("create application directory: %w", err)
	}
	if err := rejectSymlink(clean); err != nil {
		return err
	}
	if err := checkParentSecure(clean); err != nil {
		return err
	}

	// Take ownership before app.Open writes the database or certificate. A
	// non-root owner could otherwise replace the directory entry afterwards.
	if err := os.Chown(clean, 0, 0); err != nil {
		return fmt.Errorf("chown application directory: %w", err)
	}
	if err := os.Chmod(clean, 0755); err != nil {
		return fmt.Errorf("chmod application directory: %w", err)
	}

	uid, _, err := ensureUser(username)
	if err != nil {
		return err
	}
	for _, dir := range managedDataDirs(clean) {
		if err := checkExistingDataDir(dir, uid, username); err != nil {
			return err
		}
	}
	if err := database.CheckDataMounts(filepath.Join(clean, "data")); err != nil {
		return err
	}
	if err := database.CheckLocalFilesystem(filepath.Join(clean, "data")); err != nil {
		return err
	}
	envPath := filepath.Join(clean, ".env")
	if err := checkExistingEnv(envPath); err != nil {
		return err
	}
	if err := checkExistingSensitiveFiles(clean); err != nil {
		return err
	}
	return nil
}

func checkExistingDataDir(path string, serviceUID int, username string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接 %s：服务安装不会跟随链接修改外部文件", path)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s 不是目录", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("无法读取 %s 的所有者", path)
	}
	if st.Uid != 0 && st.Uid != uint32(serviceUID) {
		return fmt.Errorf("数据目录 %s 属于 uid=%d，既不是 root 也不是 %s；请先修正所有者", path, st.Uid, username)
	}
	if fi.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("数据目录 %s 允许组或其他用户写入（%04o）", path, fi.Mode().Perm())
	}
	return nil
}

func checkExistingEnv(path string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接 %s：服务安装不会跟随链接修改外部文件", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("无法读取 %s 的所有者", path)
	}
	if st.Uid != 0 {
		return fmt.Errorf(".env 属于 uid=%d，不是 root；拒绝使用可能被普通用户修改的配置", st.Uid)
	}
	if fi.Mode().Perm()&0022 != 0 {
		return fmt.Errorf(".env 允许组或其他用户写入（%04o）", fi.Mode().Perm())
	}
	if st.Nlink > 1 {
		return fmt.Errorf(".env 存在多个硬链接（%d）；拒绝修改可能指向外部文件的配置", st.Nlink)
	}
	return nil
}

func checkExistingSensitiveFiles(appDir string) error {
	for _, f := range sensitiveInstallFiles(appDir) {
		if err := checkExistingSensitiveFile(f.path, f.rejectHardlink); err != nil {
			return err
		}
	}
	return nil
}

func checkExistingSensitiveFile(path string, rejectHardlink bool) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接 %s：服务安装不会跟随链接修改外部文件", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", path)
	}
	if rejectHardlink {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("无法读取 %s 的链接数", path)
		}
		if st.Nlink > 1 {
			return fmt.Errorf("%s 存在多个硬链接（%d）；拒绝操作可能指向外部数据的文件", path, st.Nlink)
		}
	}
	return nil
}

// checkExecutableFile rejects links before Prepare chowns/chmods the running
// binary. A hardlinked server would share its inode and permissions with
// another path, so a normal install must never touch it.
func checkExecutableFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat 可执行文件 %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("可执行文件 %s 是符号链接；请使用真实文件安装", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("可执行文件 %s 不是普通文件", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("无法读取可执行文件 %s 的链接数", path)
	}
	if st.Nlink != 1 {
		return fmt.Errorf("可执行文件 %s 存在 %d 个硬链接；请使用独立文件安装", path, st.Nlink)
	}
	return nil
}
