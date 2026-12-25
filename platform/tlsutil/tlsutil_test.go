package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnsureCertificateGeneratesAndReuses(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "certs", "server.crt")
	keyFile := filepath.Join(dir, "certs", "server.key")
	if err := EnsureCertificate(certFile, keyFile); err != nil {
		t.Fatalf("EnsureCertificate: %v", err)
	}
	firstCert, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	firstKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}

	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatalf("load generated pair: %v", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		t.Fatalf("public key = %T, want ECDSA P-256", cert.PublicKey)
	}
	if !cert.NotAfter.After(time.Now().AddDate(9, 0, 0)) {
		t.Fatalf("certificate expires too soon: %s", cert.NotAfter)
	}
	if !containsString(cert.DNSNames, "localhost") {
		t.Fatalf("DNS SANs = %v, want localhost", cert.DNSNames)
	}
	if !containsIP(cert.IPAddresses, "127.0.0.1") {
		t.Fatalf("IP SANs = %v, want 127.0.0.1", cert.IPAddresses)
	}

	if err := EnsureCertificate(certFile, keyFile); err != nil {
		t.Fatalf("second EnsureCertificate: %v", err)
	}
	secondCert, _ := os.ReadFile(certFile)
	secondKey, _ := os.ReadFile(keyFile)
	if string(firstCert) != string(secondCert) || string(firstKey) != string(secondKey) {
		t.Fatal("valid certificate was regenerated instead of reused")
	}
}

func TestEnsureCertificateReplacesDamagedPair(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "server.crt")
	keyFile := filepath.Join(dir, "server.key")
	if err := os.WriteFile(certFile, []byte("not a certificate"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte("not a key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCertificate(certFile, keyFile); err != nil {
		t.Fatalf("EnsureCertificate: %v", err)
	}
	if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		t.Fatalf("damaged pair was not replaced: %v", err)
	}
}

func TestAccessURLs(t *testing.T) {
	urls := AccessURLs("0.0.0.0:24443", true)
	if len(urls) == 0 || urls[0] != "https://127.0.0.1:24443" {
		t.Fatalf("wildcard URLs = %v, first must be 127.0.0.1", urls)
	}
	for _, u := range urls {
		if strings.Contains(u, "[::1]") {
			t.Fatalf("wildcard URLs should not list IPv6 loopback: %v", urls)
		}
	}
	if got := AccessURLs("127.0.0.1:24443", false); len(got) != 1 || got[0] != "http://127.0.0.1:24443" {
		t.Fatalf("loopback URL = %v", got)
	}
}

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func containsIP(ips []net.IP, want string) bool {
	for _, ip := range ips {
		if ip.String() == want {
			return true
		}
	}
	return false
}
