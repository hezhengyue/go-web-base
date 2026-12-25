//go:build !linux && !windows

package service

import "github.com/hezhengyue/go-web-base/platform/config"

// Prepare is a no-op on platforms without an implemented service backend.
func Prepare(cfg config.Config) error { return nil }

func PrepareFor(cfg config.Config, meta Metadata) error { return nil }

// PreflightInstallPath is a no-op on platforms without an implemented service backend.
func PreflightInstallPath(appDir string) error { return nil }

func PreflightInstallPathFor(appDir, username string) error { return nil }

// AfterInstall is a no-op on platforms without an implemented service backend.
func AfterInstall() error { return nil }

func AfterInstallFor(string) error { return nil }

// DisableAutoStart is a no-op on platforms without a service backend.
func DisableAutoStart() error { return nil }

func DisableAutoStartFor(string) error { return nil }
