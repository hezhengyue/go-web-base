//go:build windows

package tlsutil

import (
	"fmt"
	"os/exec"
	"os/user"
)

// protectPrivateKey restricts the key to SYSTEM, Administrators, the service
// account used by the Windows service, and the account that generated it. The
// last entry keeps a console run working: without it, the first `icacls
// /inheritance:r` would remove the current user's own read access and the next
// start could not load the key.
func protectPrivateKey(path string) error {
	args := []string{
		path,
		"/inheritance:r",
		"/grant:r", "*S-1-5-18:(F)", // SYSTEM
		"/grant:r", "*S-1-5-32-544:(F)", // Administrators
		"/grant:r", "*S-1-5-19:(R)", // NT AUTHORITY\LocalService
	}
	if current, err := user.Current(); err == nil && current.Username != "" {
		args = append(args, "/grant:r", current.Username+":(R)")
	}
	cmd := exec.Command("icacls", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("protect private key ACL: %w: %s", err, string(out))
	}
	return nil
}
