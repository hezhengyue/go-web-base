//go:build linux

package service

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/database"
)

const serviceUser = "goweb"

// Prepare creates the unprivileged service account and fixes ownership before
// the systemd unit is installed. It must run as root.
func Prepare(cfg config.Config) error { return PrepareFor(cfg, DefaultMetadata()) }

// PrepareFor creates the unprivileged service account and fixes ownership
// before the systemd unit is installed. username comes from service metadata.
func PrepareFor(cfg config.Config, meta Metadata) error {
	m, err := NormalizeMetadata(meta)
	if err != nil {
		return err
	}
	username := m.LinuxUser
	if os.Geteuid() != 0 {
		return fmt.Errorf("安装 Linux 服务需要 root 权限，请使用 sudo")
	}
	if underUserHome(cfg.AppDir) {
		return fmt.Errorf("应用目录 %s 位于用户主目录下，服务账号 %s 无法可靠访问；请把整个应用目录移到 /opt、/srv 或 /usr/local 下再安装", cfg.AppDir, username)
	}

	uid, gid, err := ensureUser(username)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.AppDir, 0755); err != nil {
		return fmt.Errorf("create application directory: %w", err)
	}
	if err := rejectSymlink(cfg.AppDir); err != nil {
		return err
	}
	if err := checkParentSecure(cfg.AppDir); err != nil {
		return err
	}
	// The application directory is controlled by root. Otherwise the account
	// that happened to create /opt/goweb could replace the root-owned binary.
	if err := os.Chown(cfg.AppDir, 0, 0); err != nil {
		return fmt.Errorf("chown application directory: %w", err)
	}
	if err := os.Chmod(cfg.AppDir, 0755); err != nil {
		return fmt.Errorf("chmod application directory: %w", err)
	}
	dataRoot := filepath.Join(cfg.AppDir, "data")
	if err := database.CheckDataMounts(dataRoot); err != nil {
		return err
	}
	for _, dir := range managedDataDirs(cfg.AppDir) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		// Recheck after MkdirAll in case data/certs is already a mount point.
		if err := database.CheckDataMounts(dataRoot); err != nil {
			return err
		}
		// MkdirAll follows an existing symlink. Reject it explicitly before
		// chown/chmod, which would otherwise operate on the link target.
		if err := rejectSymlink(dir); err != nil {
			return err
		}
		if err := os.Chown(dir, uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", dir, err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return fmt.Errorf("chmod %s: %w", dir, err)
		}
	}
	if err := checkExistingSensitiveFiles(cfg.AppDir); err != nil {
		return err
	}
	// app.Open runs as root during `service install` and may already have
	// created goweb.db and the certificate. Hand every existing file to the
	// service account; SQLite needs write access to the database and WAL files.
	if err := chownTree(filepath.Join(cfg.AppDir, "data"), uid, gid); err != nil {
		return err
	}

	envPath := filepath.Join(cfg.AppDir, ".env")
	if _, err := os.Lstat(envPath); err == nil {
		if err := rejectSymlink(envPath); err != nil {
			return err
		}
		if err := os.Chown(envPath, 0, gid); err != nil {
			return fmt.Errorf("chown %s: %w", envPath, err)
		}
		if err := os.Chmod(envPath, 0640); err != nil {
			return fmt.Errorf("chmod %s: %w", envPath, err)
		}
	}

	exe, err := os.Executable()
	if err == nil {
		if resolved, e := filepath.EvalSymlinks(exe); e == nil {
			exe = resolved
		}
		if err := os.Chown(exe, 0, 0); err != nil {
			return fmt.Errorf("chown executable: %w", err)
		}
		if err := os.Chmod(exe, 0755); err != nil {
			return fmt.Errorf("chmod executable: %w", err)
		}
	}
	// The application directory itself is traversable but not writable by the
	// service account; the binary and .env live there.
	if err := os.Chmod(cfg.AppDir, 0755); err != nil {
		return fmt.Errorf("chmod application directory: %w", err)
	}
	return nil
}

func ensureUser(username string) (uid, gid int, err error) {
	if u, e := user.Lookup(username); e == nil {
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
		if uid == 0 || gid == 0 {
			return 0, 0, fmt.Errorf("服务账号 %s 不能是 root", username)
		}
		if err := validateExistingServiceAccount(username); err != nil {
			return 0, 0, err
		}
		return uid, gid, nil
	}
	if err := ensureServiceGroup(username); err != nil {
		return 0, 0, err
	}
	shell := "/usr/sbin/nologin"
	if _, e := os.Stat(shell); e != nil {
		shell = "/bin/false"
	}
	if out, e := exec.Command("useradd", "--system", "--gid", username,
		"--no-create-home", "--shell", shell, username).CombinedOutput(); e != nil {
		return 0, 0, fmt.Errorf("创建服务账号 %s 失败: %w: %s", username, e, strings.TrimSpace(string(out)))
	}
	u, e := user.Lookup(username)
	if e != nil {
		return 0, 0, fmt.Errorf("查询服务账号 %s 失败: %w", username, e)
	}
	uid, _ = strconv.Atoi(u.Uid)
	gid, _ = strconv.Atoi(u.Gid)
	if uid == 0 || gid == 0 {
		return 0, 0, fmt.Errorf("服务账号 %s 不能是 root", username)
	}
	return uid, gid, nil
}

func ensureServiceGroup(username string) error {
	g, err := user.LookupGroup(username)
	if err != nil {
		if out, e := exec.Command("groupadd", "--system", username).CombinedOutput(); e != nil {
			return fmt.Errorf("创建服务组 %s 失败: %w: %s", username, e, strings.TrimSpace(string(out)))
		}
		g, err = user.LookupGroup(username)
		if err != nil {
			return fmt.Errorf("查询服务组 %s 失败: %w", username, err)
		}
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil || gid == 0 {
		return fmt.Errorf("服务组 %s 的 GID %q 无效", username, g.Gid)
	}
	return validateDedicatedGroup(username, gid)
}

// validateExistingServiceAccount refuses to reuse an account that can still be
// used for interactive login, or one whose primary/supplementary groups are
// shared. The service account owns the database, private key and logs, so its
// identity must be reviewed rather than silently trusting whatever already
// exists under the name "goweb".
func validateExistingServiceAccount(username string) error {
	u, err := user.Lookup(username)
	if err != nil {
		return fmt.Errorf("查询服务账号 %s 失败: %w", username, err)
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil || gid == 0 {
		return fmt.Errorf("服务账号 %s 的 GID %q 无效", username, u.Gid)
	}
	g, err := user.LookupGroupId(u.Gid)
	if err != nil {
		return fmt.Errorf("查询服务账号 %s 的主组失败: %w", username, err)
	}
	if g.Name != username {
		return fmt.Errorf("已有账号 %s 的主组是 %s（GID %s），不是专用的 %s 组；请删除该账号并重新安装", username, g.Name, u.Gid, username)
	}
	ids, err := u.GroupIds()
	if err != nil {
		return fmt.Errorf("查询服务账号 %s 的附加组失败: %w", username, err)
	}
	for _, id := range ids {
		if id == u.Gid {
			continue
		}
		groupName := id
		if extra, e := user.LookupGroupId(id); e == nil {
			groupName = extra.Name
		}
		return fmt.Errorf("已有账号 %s 加入了附加组 %s（GID %s）；专用服务账号不能属于 docker、sudo、wheel 等附加组，请移出后重试", username, groupName, id)
	}
	if err := validateDedicatedGroup(username, gid); err != nil {
		return err
	}
	shell, err := accountShell(username)
	if err != nil {
		return fmt.Errorf("无法确认服务账号 %s 的登录 Shell: %w", username, err)
	}
	if !isNonLoginShell(shell) {
		return fmt.Errorf("已有账号 %s 的登录 Shell 是 %q，不是非登录账号；请先设为 /usr/sbin/nologin，或删除该账号后重新安装", username, shell)
	}
	out, err := exec.Command("passwd", "-S", username).CombinedOutput()
	if err != nil {
		return fmt.Errorf("无法确认服务账号 %s 的密码状态: %w: %s", username, err, strings.TrimSpace(string(out)))
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return fmt.Errorf("无法解析服务账号 %s 的密码状态: %q", username, strings.TrimSpace(string(out)))
	}
	status := fields[1]
	if status == "P" {
		return fmt.Errorf("已有账号 %s 设置了可用密码，不是专用非登录账号；请锁定该账号后再安装", username)
	}
	if status != "NP" && !strings.HasPrefix(status, "L") {
		return fmt.Errorf("已有账号 %s 的密码状态为 %q，无法确认是锁定/无密码账号；请先锁定该账号", username, status)
	}
	return nil
}

// validateDedicatedGroup ensures the service GID has no other members and is
// not used as another account's primary group. A shared group would make .env
// (root:goweb 0640) readable by unrelated accounts.
func validateDedicatedGroup(groupName string, gid int) error {
	out, err := exec.Command("getent", "group", groupName).Output()
	if err != nil {
		return fmt.Errorf("无法确认服务组 %s: %w", groupName, err)
	}
	line := strings.TrimSpace(string(out))
	fields := strings.Split(line, ":")
	if len(fields) < 4 {
		return fmt.Errorf("无法解析服务组 %s 的输出 %q", groupName, line)
	}
	if fields[3] != "" {
		return fmt.Errorf("服务组 %s 含有附加成员 %q；服务组必须是专用组", groupName, fields[3])
	}
	out, err = exec.Command("getent", "passwd").Output()
	if err != nil {
		return fmt.Errorf("无法检查服务组 %s 是否被其他账号使用: %w", groupName, err)
	}
	for _, entry := range strings.Split(string(out), "\n") {
		entryFields := strings.Split(entry, ":")
		if len(entryFields) < 4 || entryFields[0] == groupName {
			continue
		}
		entryGID, e := strconv.Atoi(entryFields[3])
		if e == nil && entryGID == gid {
			return fmt.Errorf("服务组 %s（GID %d）被账号 %s 作为主组使用；服务组必须是专用组", groupName, gid, entryFields[0])
		}
	}
	return nil
}

func accountShell(username string) (string, error) {
	out, err := exec.Command("getent", "passwd", username).Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(out))
	fields := strings.Split(line, ":")
	if len(fields) < 7 {
		return "", fmt.Errorf("unexpected getent output %q", line)
	}
	return fields[6], nil
}

func isNonLoginShell(shell string) bool {
	switch shell {
	case "/usr/sbin/nologin", "/sbin/nologin", "/bin/false", "/usr/bin/false":
		return true
	default:
		return false
	}
}

// AfterInstall is a no-op on Linux: the unit already contains User=<linux user>.
func AfterInstall() error { return nil }

// AfterInstallFor is a no-op on Linux: the unit already contains User=...
func AfterInstallFor(string) error { return nil }

// DisableAutoStart is a no-op on Linux: systemd unit removal removes its
// enablement links as well.
func DisableAutoStart() error { return nil }

// DisableAutoStartFor is a no-op on Linux.
func DisableAutoStartFor(string) error { return nil }

func underUserHome(dir string) bool {
	clean := filepath.Clean(dir)
	for _, root := range []string{"/home", "/root"} {
		if clean == root || strings.HasPrefix(clean, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func chownTree(root string, uid, gid int) error {
	if err := rejectSymlink(root); err != nil {
		return err
	}
	if err := database.CheckDataMounts(root); err != nil {
		return err
	}
	fi, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("stat %s: %w", root, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s 不是目录", root)
	}
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// filepath.WalkDir does not descend into symlinked directories, but
		// os.Chown/os.Chmod would still follow a symlink to its target. Never
		// let a planted link such as data/x -> /etc/shadow touch outside files.
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("服务数据目录中不允许符号链接: %s", path)
		}
		if d.IsDir() {
			if err := os.Chown(path, uid, gid); err != nil {
				return fmt.Errorf("chown %s: %w", path, err)
			}
			return os.Chmod(path, 0700)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s 不是普通文件；服务数据目录只允许普通文件和目录", path)
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink != 1 {
			return fmt.Errorf("%s 存在多个硬链接；拒绝修改可能指向外部数据的文件", path)
		}
		if err := os.Chown(path, uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", path, err)
		}
		return os.Chmod(path, 0600)
	})
}

// rejectSymlink refuses a path that is itself a symbolic link. It is used for
// directories and files that Prepare is about to chown/chmod.
func rejectSymlink(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接 %s：服务安装不会跟随链接修改外部文件", path)
	}
	return nil
}

// checkParentSecure requires every ancestor of the application directory to be
// owned by root:root and not group/world writable. A root-owned app directory
// is not enough if an ordinary user owns its parent and can rename or replace it.
func checkParentSecure(appDir string) error {
	dir := filepath.Dir(filepath.Clean(appDir))
	for {
		fi, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("stat parent %s: %w", dir, err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("无法读取上级目录 %s 的所有者", dir)
		}
		if st.Uid != 0 || st.Gid != 0 {
			return fmt.Errorf("应用目录的上级 %s 不属于 root:root（uid=%d gid=%d）；请把应用目录放到 /opt、/srv 或 /usr/local 等 root 控制的目录", dir, st.Uid, st.Gid)
		}
		if fi.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("应用目录的上级 %s 允许组或其他用户写入（%04o）；服务安装拒绝继续", dir, fi.Mode().Perm())
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
