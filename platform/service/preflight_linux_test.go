//go:build linux

package service

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRejectSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := rejectSymlink(link); err == nil {
		t.Fatal("rejectSymlink accepted a symlink")
	}
}

func TestCheckParentSecureRejectsGroupWritableParent(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "srv")
	if err := os.Mkdir(parent, 0775); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	child := filepath.Join(parent, "goweb")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	if err := os.Chmod(parent, 0775); err != nil {
		t.Fatalf("chmod parent: %v", err)
	}
	if err := checkParentSecure(child); err == nil {
		t.Fatal("checkParentSecure accepted a group-writable parent")
	}
}

func TestCheckParentSecureRejectsNonRootParent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("test process is root; cannot create a non-root-owned parent")
	}
	parent := t.TempDir()
	child := filepath.Join(parent, "goweb")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	if err := checkParentSecure(child); err == nil {
		t.Fatal("checkParentSecure accepted a non-root-owned parent")
	}
}

func TestCheckExistingDataDirRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	link := filepath.Join(dir, "data")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := checkExistingDataDir(link, os.Geteuid(), "goweb"); err == nil {
		t.Fatal("checkExistingDataDir accepted a symlink")
	}
}

func TestCheckExistingEnvRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.env")
	if err := os.WriteFile(target, []byte("APP_ENV=dev\n"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := checkExistingEnv(link); err == nil {
		t.Fatal("checkExistingEnv accepted a symlink")
	}
}

func TestCheckExistingEnvRejectsHardlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.env")
	if err := os.WriteFile(target, []byte("APP_ENV=dev\n"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Link(target, link); err != nil {
		t.Fatalf("create hardlink: %v", err)
	}
	if err := checkExistingEnv(link); err == nil {
		t.Fatal("checkExistingEnv accepted a hardlinked .env")
	}
}

func TestCheckExistingEnvRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Skipf("cannot create FIFO here: %v", err)
	}
	if err := checkExistingEnv(path); err == nil {
		t.Fatal("checkExistingEnv accepted a FIFO as .env")
	}
}

func TestCheckExistingSensitiveFileRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.db")
	if err := os.WriteFile(target, []byte("db"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "goweb.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := checkExistingSensitiveFile(link, true); err == nil {
		t.Fatal("checkExistingSensitiveFile accepted a symlink")
	}
}

func TestCheckExistingSensitiveFileRejectsHardlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.db")
	if err := os.WriteFile(target, []byte("db"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "goweb.db")
	if err := os.Link(target, link); err != nil {
		t.Fatalf("create hardlink: %v", err)
	}
	if err := checkExistingSensitiveFile(link, true); err == nil {
		t.Fatal("checkExistingSensitiveFile accepted a hardlinked database")
	}
}

func TestChownTreeRejectsHardlink(t *testing.T) {
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.log")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	root := t.TempDir()
	if err := os.Link(outside, filepath.Join(root, "server.log")); err != nil {
		t.Fatalf("create hardlink: %v", err)
	}
	if err := chownTree(root, os.Geteuid(), os.Getegid()); err == nil {
		t.Fatal("chownTree accepted a hardlinked file")
	}
}

func TestChownTreeRejectsNonDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := chownTree(file, os.Geteuid(), os.Getegid()); err == nil {
		t.Fatal("chownTree accepted a regular file as its root")
	}
}

func TestNonLoginShellClassification(t *testing.T) {
	for _, shell := range []string{"/usr/sbin/nologin", "/sbin/nologin", "/bin/false", "/usr/bin/false"} {
		if !isNonLoginShell(shell) {
			t.Fatalf("non-login shell %s was rejected", shell)
		}
	}
	for _, shell := range []string{"/bin/bash", "/bin/sh", ""} {
		if isNonLoginShell(shell) {
			t.Fatalf("login shell %q was accepted", shell)
		}
	}
}

func TestCheckExecutableRejectsHardlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "server")
	if err := os.WriteFile(target, []byte("binary"), 0700); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "another-app")
	if err := os.Link(target, link); err != nil {
		t.Fatalf("create hardlink: %v", err)
	}
	if err := checkExecutableFile(link); err == nil {
		t.Fatal("checkExecutableFile accepted a hardlinked executable")
	}
}

// This is an opt-in check for a real pre-existing service account on a test
// host; it is skipped in normal unit runs because it depends on host state.
func TestExistingGowebAccountIsDedicated(t *testing.T) {
	if os.Getenv("GOWEB_TEST_EXISTING_ACCOUNT") != "1" {
		t.Skip("set GOWEB_TEST_EXISTING_ACCOUNT=1 on a host with an existing goweb account")
	}
	if err := validateExistingServiceAccount("goweb"); err != nil {
		t.Fatalf("existing goweb account rejected: %v", err)
	}
}
