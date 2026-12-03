//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"goweb/internal/platform/database"
)

// PreflightInstallPath runs before app.Open. It rejects symlinks and directory
// junctions/reparse points so initialization cannot write the database or
// certificate through a link, then hardens the application directory ACL.
func PreflightInstallPath(appDir string) error {
	profile := strings.TrimSpace(os.Getenv("USERPROFILE"))
	if profile != "" {
		clean := filepath.Clean(appDir)
		root := filepath.Clean(profile)
		if clean == root || strings.HasPrefix(strings.ToLower(clean), strings.ToLower(root)+string(filepath.Separator)) {
			return fmt.Errorf("应用目录 %s 位于当前用户目录下，LocalService 无法可靠访问；请把整个应用目录移到 C:\\GoWeb 这类目录再安装", appDir)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("解析当前可执行文件失败: %w", err)
	}
	if err := checkExecutableFile(exe); err != nil {
		return err
	}
	// Protect the running binary before app.Open. Prepare repeats the final
	// grants after initialization.
	if err := icacls(exe, "*S-1-5-18:F", "*S-1-5-32-544:F", "*S-1-5-19:RX"); err != nil {
		return fmt.Errorf("设置可执行文件 ACL: %w", err)
	}
	clean := filepath.Clean(appDir)
	if err := rejectReparse(clean); err != nil {
		return err
	}
	if err := checkParentACL(clean); err != nil {
		return err
	}
	if err := database.CheckLocalFilesystem(filepath.Join(clean, "data")); err != nil {
		return err
	}
	for _, path := range []string{
		filepath.Join(clean, "data"),
		filepath.Join(clean, "data", "certs"),
		filepath.Join(clean, ".env"),
	} {
		if err := rejectReparse(path); err != nil {
			return err
		}
	}
	if err := checkExistingSensitiveFiles(clean); err != nil {
		return err
	}
	if err := checkWindowsDataTree(clean); err != nil {
		return err
	}
	if err := icacls(clean, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)RX"); err != nil {
		return fmt.Errorf("设置应用目录 ACL: %w", err)
	}
	if err := hardenExistingWindowsState(clean); err != nil {
		return err
	}
	return nil
}

// hardenExistingWindowsState runs before config.Load/app.Open. It removes
// inherited or explicit user ACEs from existing .env and data/ before the
// elevated installer reads or migrates them. Prepare repeats the final grants
// after initialization for LocalService.
func hardenExistingWindowsState(appDir string) error {
	data := filepath.Join(appDir, "data")
	if _, err := os.Lstat(data); err == nil {
		if err := icaclsTree(data, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)M"); err != nil {
			return fmt.Errorf("初始化前设置 %s ACL: %w", data, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", data, err)
	}
	envPath := filepath.Join(appDir, ".env")
	if _, err := os.Lstat(envPath); err == nil {
		if err := icacls(envPath, "*S-1-5-18:F", "*S-1-5-32-544:F", "*S-1-5-19:R"); err != nil {
			return fmt.Errorf("初始化前设置 .env ACL: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", envPath, err)
	}
	return nil
}

func checkExistingSensitiveFiles(appDir string) error {
	for _, f := range sensitiveInstallFiles(appDir) {
		if err := rejectReparse(f.path); err != nil {
			return err
		}
		fi, err := os.Lstat(f.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("stat %s: %w", f.path, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝符号链接 %s：服务安装不会跟随链接修改外部文件", f.path)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s 不是普通文件", f.path)
		}
		if f.rejectHardlink {
			if err := rejectHardlink(f.path); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkWindowsDataTree checks every existing entry before icaclsTree resets
// DACLs and owners recursively. Directories are allowed; every file must be a
// regular file with a single link.
func checkWindowsDataTree(appDir string) error {
	data := filepath.Join(appDir, "data")
	fi, err := os.Lstat(data)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", data, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s 不是目录", data)
	}
	if err := rejectReparse(data); err != nil {
		return err
	}
	return filepath.WalkDir(data, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := rejectReparse(path); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s 不是普通文件；服务数据目录只允许普通文件和目录", path)
		}
		return rejectHardlink(path)
	})
}

func rejectHardlink(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("打开 %s: %w", path, err)
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("打开 %s 读取链接数: %w", path, err)
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fmt.Errorf("读取 %s 链接数: %w", path, err)
	}
	if info.NumberOfLinks > 1 {
		return fmt.Errorf("%s 存在多个硬链接（%d）；拒绝修改可能指向外部数据的文件", path, info.NumberOfLinks)
	}
	return nil
}

// checkExecutableFile rejects a symlink, junction or hardlinked server binary
// before Prepare changes its ACL. A hardlinked executable shares one ACL with
// every other link, so changing it would affect files outside the app directory.
func checkExecutableFile(path string) error {
	if err := rejectReparse(path); err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat 可执行文件 %s: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("可执行文件 %s 不是普通文件", path)
	}
	if err := rejectHardlink(path); err != nil {
		return err
	}
	return nil
}

// checkParentACL rejects ancestors where an ordinary authenticated user can
// delete or replace the application directory entry. Windows ACLs inherit in
// ways that a simple path check cannot model, so ask the OS for the effective
// access rules and treat delete/change-permission/ownership rights as unsafe.
func checkParentACL(appDir string) error {
	dir := filepath.Dir(filepath.Clean(appDir))
	for {
		if err := checkWindowsDirACL(dir); err != nil {
			return err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func checkWindowsDirACL(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("读取上级目录安全信息 %s: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("读取上级目录所有者 %s: %w", path, err)
	}
	if owner == nil || !isTrustedSID(owner.String()) {
		ownerName := "<unknown>"
		if owner != nil {
			ownerName = owner.String()
		}
		return fmt.Errorf("上级目录 %s 的所有者 %s 不是可信系统主体；请把应用目录放到 C:\\GoWeb 这类管理员控制的目录", path, ownerName)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("读取上级目录 DACL %s: %w", path, err)
	}
	if dacl == nil {
		return fmt.Errorf("上级目录 %s 的 DACL 为空，所有用户都有完全控制；请先收紧 ACL", path)
	}
	root := isDriveRoot(path)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("读取上级目录 ACE %s: %w", path, err)
		}
		// Inherit-only ACEs do not affect the parent directory itself, but an
		// ACE carrying OBJECT_INHERIT/CONTAINER_INHERIT can flow down to the
		// application directory and its files. Check those on ordinary parent
		// directories. A drive root's standard inherited ACE (for example
		// Authenticated Users with inherited Modify) is not a usable placement
		// boundary; the application directory's own ACL is reset separately.
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			if root && isStandardDriveRootInheritedACE(ace) {
				continue
			}
			if ace.Header.AceFlags&(windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE) == 0 {
				continue
			}
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if hasDangerousWrite(uint32(ace.Mask)) && !isTrustedSID(sid.String()) {
				return fmt.Errorf("上级目录 %s 允许非管理员主体删除或替换（SID %s，权限 0x%X）；请把应用目录放到 C:\\GoWeb 这类受管理员控制的目录，或先收紧上级 ACL", path, sid.String(), uint32(ace.Mask))
			}
		case windows.ACCESS_DENIED_ACE_TYPE,
			2,  // SYSTEM_AUDIT_ACE_TYPE
			3,  // SYSTEM_ALARM_ACE_TYPE
			6,  // ACCESS_DENIED_OBJECT_ACE_TYPE
			7,  // SYSTEM_AUDIT_OBJECT_ACE_TYPE
			8,  // SYSTEM_ALARM_OBJECT_ACE_TYPE
			10, // ACCESS_DENIED_CALLBACK_ACE_TYPE
			12, // ACCESS_DENIED_CALLBACK_OBJECT_ACE_TYPE
			13, // SYSTEM_AUDIT_CALLBACK_ACE_TYPE
			14, // SYSTEM_AUDIT_CALLBACK_OBJECT_ACE_TYPE
			15, // SYSTEM_ALARM_CALLBACK_ACE_TYPE
			16: // SYSTEM_ALARM_CALLBACK_OBJECT_ACE_TYPE
			// Deny/audit/alarm ACEs do not grant access. Ignore them.
		default:
			// Object/callback/compound allowed ACEs need a real Authz effective
			// access check. Do not treat an ACE this code cannot parse as safe.
			return fmt.Errorf("上级目录 %s 含有无法识别的 ACE 类型 0x%X；为避免遗漏允许权限，拒绝安装", path, ace.Header.AceType)
		}
	}
	return nil
}

func isDriveRoot(path string) bool {
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean)
	if volume == "" {
		return false
	}
	root := strings.TrimRight(volume, `\/`) + `\`
	return strings.EqualFold(clean, root)
}

// isStandardDriveRootInheritedACE identifies the stock Windows drive-root ACE
// for Authenticated Users. Every drive root carries this inherited-only generic
// ACE; treating it as an installation-specific dangerous grant would reject
// every path on the system. A deliberately added root ACE has a different mask
// and is still evaluated below.
func isStandardDriveRootInheritedACE(ace *windows.ACCESS_ALLOWED_ACE) bool {
	if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return false
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	return sid.String() == "S-1-5-11" && uint32(ace.Mask) == 0xE0010000
}

func isTrustedSID(sid string) bool {
	switch sid {
	case "S-1-5-18", // NT AUTHORITY\SYSTEM
		"S-1-5-32-544", // BUILTIN\Administrators
		"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464": // NT SERVICE\TrustedInstaller
		return true
	default:
		return false
	}
}

func hasDangerousWrite(rights uint32) bool {
	const (
		deleteChild  = 0x00000040
		delete       = 0x00010000
		writeDAC     = 0x00040000
		writeOwner   = 0x00080000
		genericAll   = 0x10000000
		genericWrite = 0x40000000
	)
	return rights&(deleteChild|delete|writeDAC|writeOwner|genericAll|genericWrite) != 0
}

func rejectReparse(path string) error {
	ok, err := isReparsePoint(path)
	if err != nil {
		return fmt.Errorf("检查 %s 重解析点: %w", path, err)
	}
	if ok {
		return fmt.Errorf("拒绝重解析点/目录联接 %s：服务安装不会跟随链接修改外部文件", path)
	}
	return nil
}

func isReparsePoint(path string) (bool, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := syscall.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	return attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}
