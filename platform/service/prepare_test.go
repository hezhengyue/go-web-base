package service

import (
	"path/filepath"
	"testing"
)

func TestManagedDataDirsIncludeBackups(t *testing.T) {
	appDir := t.TempDir()
	dirs := managedDataDirs(appDir)
	want := filepath.Join(appDir, "data", "backups")
	for _, dir := range dirs {
		if dir == want {
			return
		}
	}
	t.Fatalf("managedDataDirs missing %s: %v", want, dirs)
}
