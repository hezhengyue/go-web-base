package main

import (
	"os/exec"
	"runtime"
)

// openBrowser opens the local URL after the listener is ready. It is a
// best-effort convenience for console mode; a missing desktop session must not
// stop the server.
func openBrowser(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", rawURL)
	case "darwin":
		cmd = exec.Command("open", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	return cmd.Start()
}
