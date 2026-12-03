//go:build !windows

package tlsutil

import "os"

func protectPrivateKey(path string) error {
	return os.Chmod(path, 0600)
}
