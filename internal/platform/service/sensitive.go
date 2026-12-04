package service

import "path/filepath"

// sensitiveInstallFile is a file that app.Open may create, chmod or migrate.
// These checks must run before app.Open so a link cannot redirect database or
// private-key writes outside the application directory.
type sensitiveInstallFile struct {
	path           string
	rejectHardlink bool
}

func sensitiveInstallFiles(appDir string) []sensitiveInstallFile {
	data := filepath.Join(appDir, "data")
	dbDir := filepath.Join(data, "db")
	certs := filepath.Join(data, "certs")
	return []sensitiveInstallFile{
		{path: filepath.Join(dbDir, "goweb.db"), rejectHardlink: true},
		{path: filepath.Join(dbDir, "goweb.db-wal"), rejectHardlink: true},
		{path: filepath.Join(dbDir, "goweb.db-shm"), rejectHardlink: true},
		{path: filepath.Join(dbDir, "goweb.db-journal"), rejectHardlink: true},
		{path: filepath.Join(certs, "server.crt")},
		{path: filepath.Join(certs, "server.key"), rejectHardlink: true},
		{path: filepath.Join(appDir, ".env"), rejectHardlink: true},
	}
}
