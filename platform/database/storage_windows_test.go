//go:build windows

package database

import "testing"

func TestCheckLocalFilesystemRejectsUNC(t *testing.T) {
	if err := CheckLocalFilesystem(`\\server\share\goweb\data`); err == nil {
		t.Fatal("CheckLocalFilesystem accepted a UNC path")
	}
	if err := CheckLocalFilesystem(`\\?\UNC\server\share\goweb\data`); err == nil {
		t.Fatal("CheckLocalFilesystem accepted an extended UNC path")
	}
}

func TestCheckLocalFilesystemAcceptsTempDir(t *testing.T) {
	if err := CheckLocalFilesystem(t.TempDir()); err != nil {
		t.Fatalf("CheckLocalFilesystem rejected a local temp directory: %v", err)
	}
}
