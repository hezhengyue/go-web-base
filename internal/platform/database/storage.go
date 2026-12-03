package database

import (
	"fmt"
	"os"
	"path/filepath"
)

// existingDirectory returns path if it is an existing directory, or the
// nearest existing directory ancestor when the data directory has not been
// created yet. Checking the ancestor catches a network-mounted application
// directory before MkdirAll creates anything on it.
func existingDirectory(path string) (string, error) {
	p := filepath.Clean(path)
	for {
		fi, err := os.Stat(p)
		if err == nil {
			if !fi.IsDir() {
				return "", fmt.Errorf("%s 不是目录", p)
			}
			return p, nil
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("stat %s: %w", p, err)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("找不到 %s 的已存在目录", path)
		}
		p = parent
	}
}
