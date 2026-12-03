//go:build windows

package database

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func isUNCVolume(volume string) bool {
	lower := strings.ToLower(volume)
	return strings.HasPrefix(lower, `\\?\unc\`) ||
		(strings.HasPrefix(volume, `\\`) && !strings.HasPrefix(volume, `\\?\`))
}

// CheckLocalFilesystem rejects UNC paths and mapped network drives. SQLite
// needs a local filesystem for byte-range locking and WAL; a network share can
// appear to work until two processes or a reconnect expose its locking model.
func CheckLocalFilesystem(path string) error {
	clean, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("解析数据目录 %s: %w", path, err)
	}
	volume := filepath.VolumeName(clean)
	if isUNCVolume(volume) {
		return fmt.Errorf("数据目录 %s 位于 UNC 网络路径；SQLite WAL 只能在本地磁盘运行，请把整个应用目录放到本地磁盘", clean)
	}
	if volume != "" && !strings.HasPrefix(volume, `\\`) {
		root, err := windows.UTF16PtrFromString(volume + `\`)
		if err != nil {
			return fmt.Errorf("解析驱动器 %s: %w", volume, err)
		}
		if windows.GetDriveType(root) == windows.DRIVE_REMOTE {
			return fmt.Errorf("数据目录 %s 位于网络驱动器 %s；SQLite WAL 只能在本地磁盘运行，请把整个应用目录放到本地磁盘", clean, volume)
		}
	}
	if _, err := existingDirectory(clean); err != nil {
		return err
	}
	return nil
}

// CheckDataMounts is a no-op on Windows; reparse points and junctions are
// rejected by the service preflight and ACL checks instead.
func CheckDataMounts(path string) error {
	return nil
}
