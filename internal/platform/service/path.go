package service

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ValidateInstallPath rejects directories that the service account cannot
// reliably access. It is called before first-run initialization so a failed
// install does not leave a database, certificates, or partial state behind.
func ValidateInstallPath(appDir string) error {
	clean := filepath.Clean(appDir)

	if runtime.GOOS == "linux" {
		for _, root := range []string{"/root", "/home"} {
			if clean == root || strings.HasPrefix(clean, root+string(filepath.Separator)) {
				return fmt.Errorf("服务安装目录不能位于 %s 下：%s；请把整个应用目录移到 /opt、/srv 或 /data 等目录后再执行 service install", root, appDir)
			}
		}
		return nil
	}

	if runtime.GOOS == "windows" {
		profile := strings.TrimSpace(os.Getenv("USERPROFILE"))
		if profile == "" {
			profile, _ = os.UserHomeDir()
		}
		if profile == "" {
			return nil
		}
		root := filepath.Clean(profile)
		if clean == root || strings.HasPrefix(strings.ToLower(clean), strings.ToLower(root)+string(filepath.Separator)) {
			return fmt.Errorf("服务安装目录不能位于当前 Windows 用户目录下：%s；请把整个应用目录移到 C:\\GoWeb 这类目录后再执行 service install", appDir)
		}
	}
	return nil
}
