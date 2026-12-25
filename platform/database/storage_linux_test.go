//go:build linux

package database

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hezhengyue/go-web-base/platform/config"
)

func TestNetworkFilesystemNames(t *testing.T) {
	for _, magic := range []int64{
		nfsSuperMagic,
		cifsSuperMagic,
		smb2SuperMagic,
		smbSuperMagic,
		afsSuperMagic,
		cephSuperMagic,
		codaSuperMagic,
		ncpSuperMagic,
		fuseSuperMagic,
		ninePSuperMagic,
	} {
		if _, ok := networkFilesystems[magic]; !ok {
			t.Fatalf("filesystem magic %#x is not classified as network storage", magic)
		}
	}
}

func TestCheckLocalFilesystemAcceptsTempDir(t *testing.T) {
	if err := CheckLocalFilesystem(t.TempDir()); err != nil {
		t.Fatalf("CheckLocalFilesystem rejected a local temp directory: %v", err)
	}
}

func TestCheckMountPointsUnderRejectsRootAndNested(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "backup")
	if err := checkMountPointsUnder(root, []string{root, nested}); err == nil {
		t.Fatal("checkMountPointsUnder accepted a nested mount point")
	}
	if err := checkMountPointsUnder(root, []string{root}); err == nil {
		t.Fatal("checkMountPointsUnder accepted data root as a mount point")
	}
}

func TestParseMountPoints(t *testing.T) {
	points := parseMountPoints([]byte("36 35 98:0 / /opt/goweb/data rw - ext4 /dev/sda1 rw\n" +
		"37 36 0:50 / /opt/goweb/data/backup\\040old rw - tmpfs tmpfs rw\n"))
	if len(points) != 2 || points[1] != "/opt/goweb/data/backup old" {
		t.Fatalf("parseMountPoints = %#v", points)
	}
}

func requireMountTest(t *testing.T) {
	t.Helper()
	if os.Getenv("GOWEB_TEST_MOUNT") != "1" {
		t.Skip("set GOWEB_TEST_MOUNT=1 to run mount namespace tests")
	}
	if os.Geteuid() != 0 {
		t.Skip("mount tests require root")
	}
}

func TestCheckDataMountsRejectsActualNestedMount(t *testing.T) {
	requireMountTest(t)
	data := t.TempDir()
	nested := filepath.Join(data, "backup")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatalf("mkdir mount point: %v", err)
	}
	if err := unix.Mount("tmpfs", nested, "tmpfs", 0, ""); err != nil {
		t.Skipf("cannot mount tmpfs: %v", err)
	}
	defer unix.Unmount(nested, unix.MNT_DETACH)
	if err := CheckDataMounts(data); err == nil {
		t.Fatal("CheckDataMounts accepted a nested tmpfs mount")
	}
}

func TestCheckDataMountsRejectsActualBindMount(t *testing.T) {
	requireMountTest(t)
	data := t.TempDir()
	source := t.TempDir()
	nested := filepath.Join(data, "backup")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatalf("mkdir mount point: %v", err)
	}
	if err := unix.Mount(source, nested, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("cannot bind mount: %v", err)
	}
	defer unix.Unmount(nested, unix.MNT_DETACH)
	if err := CheckDataMounts(data); err == nil {
		t.Fatal("CheckDataMounts accepted a nested bind mount")
	}
}

func TestCheckDataMountsRejectsActualDataBindMount(t *testing.T) {
	requireMountTest(t)
	data := t.TempDir()
	source := t.TempDir()
	if err := unix.Mount(source, data, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("cannot bind mount data directory: %v", err)
	}
	defer unix.Unmount(data, unix.MNT_DETACH)
	if err := CheckDataMounts(data); err == nil {
		t.Fatal("CheckDataMounts accepted data/ itself as a bind mount")
	}
}

// TestOpenRejectsDataBindMountWithoutChangingSource simulates a data/
// directory becoming a bind mount after installation. Open must fail before
// MkdirAll/Chmod and must leave the external source directory untouched.
func TestOpenRejectsDataBindMountWithoutChangingSource(t *testing.T) {
	requireMountTest(t)
	source := t.TempDir()
	if err := os.Chmod(source, 0755); err != nil {
		t.Fatalf("chmod source: %v", err)
	}
	marker := filepath.Join(source, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	if err := os.Mkdir(data, 0755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := unix.Mount(source, data, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("cannot bind mount data directory: %v", err)
	}
	defer unix.Unmount(data, unix.MNT_DETACH)

	before, err := os.Stat(source)
	if err != nil {
		t.Fatalf("stat source before Open: %v", err)
	}
	cfg := config.Config{
		AppDir:  appDir,
		DataDir: data,
		DBPath:  filepath.Join(data, "db", "goweb.db"),
		DBDSN:   config.SQLiteDSN(filepath.Join(data, "db", "goweb.db")),
	}
	if _, err := Open(cfg); err == nil {
		t.Fatal("Open accepted data/ as a bind mount")
	}
	after, err := os.Stat(source)
	if err != nil {
		t.Fatalf("stat source after Open: %v", err)
	}
	if after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("Open changed external directory mode from %04o to %04o", before.Mode().Perm(), after.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(source, "goweb.db")); !os.IsNotExist(err) {
		t.Fatalf("Open created a database in the external source directory: %v", err)
	}
}
