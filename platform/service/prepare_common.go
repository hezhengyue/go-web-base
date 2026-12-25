package service

import "path/filepath"

// managedDataDirs lists every data subdirectory the service account must be
// able to write. backups is included explicitly: the backup page creates the
// directory on demand (and the backup package calls MkdirAll), so a missing ACL
// would only surface at runtime in Windows service mode.
func managedDataDirs(appDir string) []string {
	data := filepath.Join(appDir, "data")
	return []string{
		data,
		filepath.Join(data, "certs"),
		filepath.Join(data, "db"),
		filepath.Join(data, "media"),
		filepath.Join(data, "backups"),
	}
}
