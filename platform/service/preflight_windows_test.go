//go:build windows

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hezhengyue/go-web-base/platform/config"
	kservice "github.com/kardianos/service"
)

func TestReparsePointJunction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	link := filepath.Join(dir, "junction")
	if err := os.Symlink(target, link); err != nil {
		// Some non-interactive test processes lack SeCreateSymbolicLinkPrivilege.
		// Fall back to a built-in Windows junction so the detector is still
		// exercised rather than silently skipping the security check.
		for _, builtin := range []string{`C:\Documents and Settings`, `C:\Users\All Users`} {
			if ok, statErr := isReparsePoint(builtin); statErr == nil && ok {
				if err := rejectReparse(builtin); err == nil {
					t.Fatalf("rejectReparse accepted built-in junction %s", builtin)
				}
				return
			}
		}
		t.Skipf("cannot create or find a reparse point in this environment: %v", err)
	}
	ok, err := isReparsePoint(link)
	if err != nil {
		t.Fatalf("isReparsePoint: %v", err)
	}
	if !ok {
		t.Fatal("junction was not detected as a reparse point")
	}
	if err := rejectReparse(link); err == nil {
		t.Fatal("rejectReparse accepted a junction")
	}
}

func TestCheckParentACLRejectsUserWritableParent(t *testing.T) {
	parent, err := os.MkdirTemp(`C:\`, "goweb-acl-parent-")
	if err != nil {
		t.Skipf("cannot create test parent under C:\\: %v", err)
	}
	defer os.RemoveAll(parent)
	out, err := exec.Command("icacls", parent, "/grant", "*S-1-5-11:(OI)(CI)M").CombinedOutput()
	if err != nil {
		t.Skipf("cannot grant Authenticated Users write: %v: %s", err, strings.TrimSpace(string(out)))
	}
	child := filepath.Join(parent, "app")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	if err := checkParentACL(child); err == nil {
		t.Fatal("checkParentACL accepted a user-writable parent")
	}
}

func TestCheckParentACLRejectsUntrustedOwner(t *testing.T) {
	parent, err := os.MkdirTemp(`C:\`, "goweb-owner-parent-")
	if err != nil {
		t.Skipf("cannot create test parent under C:\\: %v", err)
	}
	defer os.RemoveAll(parent)
	out, err := exec.Command("icacls", parent, "/setowner", "*S-1-5-32-545").CombinedOutput()
	if err != nil {
		t.Skipf("cannot set test owner: %v: %s", err, strings.TrimSpace(string(out)))
	}
	child := filepath.Join(parent, "app")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	if err := checkParentACL(child); err == nil {
		t.Fatal("checkParentACL accepted a parent owned by an ordinary group")
	}
}

func TestCheckParentACLRejectsInheritOnlyDangerousACE(t *testing.T) {
	parent, err := os.MkdirTemp(`C:\`, "goweb-inherit-parent-")
	if err != nil {
		t.Skipf("cannot create test parent under C:\\: %v", err)
	}
	defer os.RemoveAll(parent)
	out, err := exec.Command("icacls", parent, "/grant", "*S-1-5-11:(OI)(CI)(IO)(DC)").CombinedOutput()
	if err != nil {
		t.Skipf("cannot grant inherit-only ACE: %v: %s", err, strings.TrimSpace(string(out)))
	}
	child := filepath.Join(parent, "app")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	if err := checkParentACL(child); err == nil {
		t.Fatal("checkParentACL accepted an inherit-only delete-child ACE")
	}
}

func TestCheckParentACLAllowsDriveRootParent(t *testing.T) {
	dir, err := os.MkdirTemp(`C:\`, "goweb-acl-")
	if err != nil {
		t.Skipf("cannot create directory under C:\\: %v", err)
	}
	defer os.RemoveAll(dir)
	if err := checkParentACL(dir); err != nil {
		t.Fatalf("checkParentACL rejected a direct child of C:\\: %v", err)
	}
}

func TestIcaclsHardening(t *testing.T) {
	dir := t.TempDir()
	if err := icacls(dir, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)RX"); err != nil {
		t.Fatalf("icacls hardening: %v", err)
	}
}

func TestIcaclsTreeSetsChildOwner(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "existing.log")
	if err := os.WriteFile(child, []byte("old"), 0600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	// Simulate a file created by a non-administrator before installation.
	if out, err := exec.Command("icacls", child, "/setowner", "*S-1-5-32-545").CombinedOutput(); err != nil {
		t.Skipf("cannot set test owner: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if err := icaclsTree(dir, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)M"); err != nil {
		t.Fatalf("icaclsTree: %v", err)
	}
	owner, err := ownerSID(child)
	if err != nil {
		t.Fatalf("read child owner: %v", err)
	}
	if owner != "S-1-5-32-544" {
		t.Fatalf("child owner = %s, want S-1-5-32-544", owner)
	}
}

// Windows 服务以 LocalService 运行；备份目录必须真的拿到修改权限，而不是
// 只在代码里列了目录名。
func TestIcaclsTreeGrantsLocalServiceModify(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data", "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	if err := icaclsTree(dir, "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)M"); err != nil {
		t.Fatalf("icaclsTree: %v", err)
	}
	ok, err := allowACEHasWrite(dir, windows.WinLocalServiceSid)
	if err != nil {
		t.Fatalf("read DACL: %v", err)
	}
	if !ok {
		t.Fatal("LocalService has no write ACE on data/backups")
	}
}

func allowACEHasWrite(path string, sidType windows.WELL_KNOWN_SID_TYPE) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	if dacl == nil {
		return false, nil
	}
	target, err := windows.CreateWellKnownSid(sidType)
	if err != nil {
		return false, err
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, err
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(target) && ace.Mask&windows.FILE_GENERIC_WRITE != 0 {
			return true, nil
		}
	}
	return false, nil
}

func ownerSID(path string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", err
	}
	return owner.String(), nil
}

func TestHardenExistingWindowsStateBeforeRead(t *testing.T) {
	appDir, err := os.MkdirTemp(`C:\`, "goweb-harden-")
	if err != nil {
		t.Skipf("cannot create test app dir under C:\\: %v", err)
	}
	defer os.RemoveAll(appDir)
	data := filepath.Join(appDir, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	child := filepath.Join(data, "goweb.db")
	if err := os.WriteFile(child, []byte("db"), 0600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	envPath := filepath.Join(appDir, ".env")
	if err := os.WriteFile(envPath, []byte("APP_ENV=production\n"), 0600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	if out, err := exec.Command("icacls", child, "/grant", "*S-1-5-11:(M)").CombinedOutput(); err != nil {
		t.Skipf("cannot grant test ACE: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if err := hardenExistingWindowsState(appDir); err != nil {
		t.Fatalf("hardenExistingWindowsState: %v", err)
	}
	for _, path := range []string{envPath, child} {
		owner, err := ownerSID(path)
		if err != nil {
			t.Fatalf("read owner %s: %v", path, err)
		}
		if owner != "S-1-5-32-544" {
			t.Fatalf("%s owner = %s, want S-1-5-32-544", path, owner)
		}
	}
}

func TestCheckWindowsDataTreeRejectsHardlink(t *testing.T) {
	appDir := t.TempDir()
	// 数据库现在位于 data/db，检查必须递归覆盖到这一层。
	dir := filepath.Join(appDir, "data", "db")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir data/db: %v", err)
	}
	target := filepath.Join(dir, "target.db")
	if err := os.WriteFile(target, []byte("db"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "goweb.db")
	if err := os.Link(target, link); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}
	if err := rejectHardlink(link); err == nil {
		t.Fatal("rejectHardlink accepted a hardlinked database")
	}
	if err := checkWindowsDataTree(appDir); err == nil {
		t.Fatal("checkWindowsDataTree accepted a tree containing a hardlink")
	}
}

func TestWindowsServiceCreatedDisabled(t *testing.T) {
	cfg := config.Config{AppDir: t.TempDir()}
	got := OSConfig(cfg)
	if got.UserName != "" {
		t.Fatalf("service created with UserName %q, want default account before AfterInstall", got.UserName)
	}
	if got.Option["StartType"] != kservice.ServiceStartDisabled {
		t.Fatalf("StartType = %v, want %s", got.Option["StartType"], kservice.ServiceStartDisabled)
	}
	if delayed, ok := got.Option["DelayedAutoStart"].(bool); !ok || delayed {
		t.Fatal("DelayedAutoStart must be false until AfterInstall succeeds")
	}
}

func TestCheckExecutableRejectsHardlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "server.exe")
	if err := os.WriteFile(target, []byte("binary"), 0700); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "another-app.exe")
	if err := os.Link(target, link); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}
	if err := checkExecutableFile(link); err == nil {
		t.Fatal("checkExecutableFile accepted a hardlinked executable")
	}
}
