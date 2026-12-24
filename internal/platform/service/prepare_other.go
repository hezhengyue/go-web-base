//go:build !linux && !windows

package service

import "github.com/your-org/go-web-base/internal/config"

// Prepare is a no-op on platforms without an implemented service backend.
func Prepare(cfg config.Config) error { return nil }

// PreflightInstallPath is a no-op on platforms without an implemented service backend.
func PreflightInstallPath(appDir string) error { return nil }

// AfterInstall is a no-op on platforms without an implemented service backend.
func AfterInstall() error { return nil }

// DisableAutoStart is a no-op on platforms without a service backend.
func DisableAutoStart() error { return nil }
