//go:build unix

package tlsutil

import (
	"os"
	"path/filepath"
	"testing"
)

// 证书目录被换成符号链接时拒绝生成：私钥不能写进链接目标。
func TestEnsureCertificateRefusesSymlinkedCertDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "certs")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	err := EnsureCertificate(filepath.Join(link, "server.crt"), filepath.Join(link, "server.key"))
	if err == nil {
		t.Fatal("EnsureCertificate wrote through a symlinked cert directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files were created outside: %v", entries)
	}
}

// 已存在的私钥是符号链接时拒绝覆盖，外部文件必须保持原样。
func TestEnsureCertificateRefusesSymlinkedKeyFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "certs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.key")
	if err := os.WriteFile(victim, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "server.key")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	err := EnsureCertificate(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	if err == nil {
		t.Fatal("EnsureCertificate accepted a symlinked key file")
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep-me" {
		t.Fatalf("external key file was overwritten: %q", data)
	}
}

// 证书文件本身是符号链接时也要拒绝，不能借它把证书写到外部路径。
func TestEnsureCertificateRefusesSymlinkedCertFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "certs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.crt")
	if err := os.WriteFile(victim, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "server.crt")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	err := EnsureCertificate(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	if err == nil {
		t.Fatal("EnsureCertificate accepted a symlinked cert file")
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep-me" {
		t.Fatalf("external cert file was overwritten: %q", data)
	}
}
