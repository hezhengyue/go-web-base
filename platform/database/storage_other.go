//go:build !linux && !windows

package database

// CheckLocalFilesystem is a no-op on platforms without a storage policy yet;
// the supported production targets are Linux and Windows.
func CheckLocalFilesystem(path string) error {
	_, err := existingDirectory(path)
	return err
}

// CheckDataMounts is a no-op on platforms without a storage policy yet.
func CheckDataMounts(path string) error {
	return nil
}
