//go:build windows

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hezhengyue/go-web-base/platform/config"
)

// Prepare grants the LocalService account exactly the access it needs. The
// service runs as NT AUTHORITY\LocalService, which kardianos does not configure
// by itself. Prepare uses Base's default identity.
func Prepare(cfg config.Config) error { return PrepareFor(cfg, DefaultMetadata()) }

// PrepareFor is Prepare with custom service metadata (service account/ACL
// setup itself is Windows LocalService-based and independent of the name).
func PrepareFor(cfg config.Config, meta Metadata) error {
	if _, err := NormalizeMetadata(meta); err != nil {
		return err
	}
	profile := strings.TrimSpace(os.Getenv("USERPROFILE"))
	if profile != "" {
		clean := filepath.Clean(cfg.AppDir)
		root := filepath.Clean(profile)
		if clean == root || strings.HasPrefix(strings.ToLower(clean), strings.ToLower(root)+string(filepath.Separator)) {
			return fmt.Errorf("应用目录 %s 位于当前用户目录下，LocalService 无法可靠访问；请把整个应用目录移到 C:\\GoWeb 这类目录再安装", cfg.AppDir)
		}
	}

	if err := rejectReparse(cfg.AppDir); err != nil {
		return err
	}
	for _, path := range append(managedDataDirs(cfg.AppDir), filepath.Join(cfg.AppDir, ".env")) {
		if err := rejectReparse(path); err != nil {
			return err
		}
	}
	if err := checkExistingSensitiveFiles(cfg.AppDir); err != nil {
		return err
	}
	if err := checkWindowsDataTree(cfg.AppDir); err != nil {
		return err
	}

	if err := icacls(cfg.AppDir, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)RX"); err != nil {
		return fmt.Errorf("设置应用目录 ACL: %w", err)
	}
	for _, dir := range managedDataDirs(cfg.AppDir) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		// /T applies the inheritable grant to files created by app.Open while
		// running as the administrator, including goweb.db, WAL files and the
		// certificate pair.
		if err := icaclsTree(dir, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)M"); err != nil {
			return fmt.Errorf("设置 %s ACL: %w", dir, err)
		}
	}
	envPath := filepath.Join(cfg.AppDir, ".env")
	if _, err := os.Stat(envPath); err == nil {
		if err := icacls(envPath, "*S-1-5-18:F", "*S-1-5-32-544:F", "*S-1-5-19:R"); err != nil {
			return fmt.Errorf("设置 .env ACL: %w", err)
		}
	}
	exe, err := os.Executable()
	if err == nil {
		if resolved, e := filepath.EvalSymlinks(exe); e == nil {
			exe = resolved
		}
		if err := icacls(exe, "*S-1-5-18:F", "*S-1-5-32-544:F", "*S-1-5-19:RX"); err != nil {
			return fmt.Errorf("设置可执行文件 ACL: %w", err)
		}
	}
	return nil
}

// AfterInstall switches the freshly-created service from the default
// LocalSystem account to LocalService. Passing the built-in account directly
// to CreateService fails with a misleading 1115 error on this platform.
func AfterInstall() error { return AfterInstallFor(Name) }

// AfterInstallFor switches a freshly-created custom-named service from the
// default LocalSystem account to LocalService, then enables delayed auto start.
func AfterInstallFor(serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = Name
	}
	out, err := exec.Command("sc.exe", "config", serviceName, "obj=", `NT AUTHORITY\LocalService`).CombinedOutput()
	if err != nil {
		return fmt.Errorf("设置服务账号为 LocalService 失败: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// The service was created disabled. Enable delayed automatic startup only
	// after the account switch has succeeded.
	out, err = exec.Command("sc.exe", "config", serviceName, "start=", "delayed-auto").CombinedOutput()
	if err != nil {
		return fmt.Errorf("设置服务延迟自动启动失败: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DisableAutoStart prevents a partially configured service from starting as
// LocalSystem on the next boot while RollbackInstall removes it.
func DisableAutoStart() error { return DisableAutoStartFor(Name) }

// DisableAutoStartFor is DisableAutoStart for a custom service name.
func DisableAutoStartFor(serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = Name
	}
	out, err := exec.Command("sc.exe", "config", serviceName, "start=", "disabled").CombinedOutput()
	if err != nil {
		return fmt.Errorf("禁用服务自动启动: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func icacls(path string, grants ...string) error {
	// Reset the DACL before granting access so an ACE inherited from a
	// user-writable parent, or an explicit ACE left by an older installation,
	// cannot survive. The owner is pinned to Administrators for the same reason.
	if out, err := exec.Command("icacls", path, "/setowner", "*S-1-5-32-544").CombinedOutput(); err != nil {
		return fmt.Errorf("设置 %s 所有者为 Administrators: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("icacls", path, "/reset").CombinedOutput(); err != nil {
		return fmt.Errorf("重置 %s ACL: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	args := []string{path, "/inheritance:r"}
	for _, g := range grants {
		args = append(args, "/grant", g)
	}
	out, err := exec.Command("icacls", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func icaclsTree(path string, grants ...string) error {
	// The DACL reset does not change file owners. Existing files created by an
	// ordinary user would still be able to rewrite their own DACL, so pin the
	// whole tree to Administrators before resetting ACLs.
	if out, err := exec.Command("icacls", path, "/setowner", "*S-1-5-32-544", "/T").CombinedOutput(); err != nil {
		return fmt.Errorf("递归设置 %s 所有者为 Administrators: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	// Existing files may carry explicit or inherited ACEs from before the
	// service was installed. Reset the whole tree first, then apply only the
	// grants this service needs.
	if out, err := exec.Command("icacls", path, "/reset", "/T").CombinedOutput(); err != nil {
		return fmt.Errorf("递归重置 %s ACL: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	// Remove inheritance on the directory itself, then grant each child an
	// explicit entry. Applying /inheritance:r recursively as well would leave
	// existing files with an empty DACL on some Windows versions.
	if err := icacls(path, grants...); err != nil {
		return err
	}
	fileGrants := make([]string, 0, len(grants))
	for _, grant := range grants {
		fileGrants = append(fileGrants, fileGrant(grant))
	}
	args := append([]string{path, "/T", "/grant"}, fileGrants...)
	out, err := exec.Command("icacls", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// fileGrant drops directory-only inheritance flags from an icacls grant.
func fileGrant(grant string) string {
	i := strings.Index(grant, ":")
	if i < 0 {
		return grant
	}
	perms := strings.NewReplacer("(OI)", "", "(CI)", "").Replace(grant[i+1:])
	return grant[:i+1] + perms
}
