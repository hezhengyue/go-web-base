// Package tlsutil generates and maintains the optional built-in HTTPS
// certificate. It uses only the Go standard library: no OpenSSL, PowerShell or
// platform certificate tooling.
package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/safepath"
)

// EnsureCertificate makes certFile/keyFile a valid ECDSA P-256 self-signed
// certificate with ten-year validity and SANs for the current host. It reuses
// an existing certificate when the key pair, algorithm, validity and SAN set
// still match; otherwise it regenerates both files.
func EnsureCertificate(certFile, keyFile string) error {
	// 证书里是私钥：目录或文件被换成符号链接/目录联接时，写下去就等于
	// 把密钥放到别人的目录里。检查必须在读旧证书和任何写入之前。
	// 返回的规范化路径用于后面的 MkdirAll 与写入，检查和操作保持一致。
	dir, err := safepath.Dir(filepath.Dir(certFile), "证书目录")
	if err != nil {
		return err
	}
	certFile, err = safepath.File(certFile, "证书文件")
	if err != nil {
		return err
	}
	keyFile, err = safepath.File(keyFile, "私钥文件")
	if err != nil {
		return err
	}
	dns, ips, err := localSANs()
	if err != nil {
		return err
	}
	if valid, err := certificateMatches(certFile, keyFile, dns, ips); err != nil {
		return err
	} else if valid {
		return nil
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create certificate directory: %w", err)
	}
	certPEM, keyPEM, err := generate(dns, ips)
	if err != nil {
		return err
	}
	// Write the key first. If the process dies between the two writes, the
	// next start sees a mismatched pair and regenerates both files.
	if err := replaceFile(keyFile, keyPEM, 0600); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}
	if err := replaceFile(certFile, certPEM, 0644); err != nil {
		return fmt.Errorf("write certificate: %w", err)
	}
	return protectPrivateKey(keyFile)
}

func generate(dns []string, ips []net.IP) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate private key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, fmt.Errorf("generate serial: %w", err)
	}
	cn := "goweb"
	for _, name := range dns {
		if name != "localhost" {
			cn = name
			break
		}
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"GoWeb"}},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal private key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func certificateMatches(certFile, keyFile string, dns []string, ips []net.IP) (bool, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, nil // damaged or mismatched pair: regenerate
	}
	if len(pair.Certificate) == 0 {
		return false, nil
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return false, nil
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return false, nil
	}
	// A certificate that expires within a day is replaced early so a running
	// service does not suddenly fail at midnight.
	if cert.NotAfter.Before(now.Add(24 * time.Hour)) {
		return false, nil
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return false, nil
	}
	if !sameStrings(cert.DNSNames, dns) || !sameIPs(cert.IPAddresses, ips) {
		return false, nil
	}
	return true, nil
}

// localSANs returns the current host name and all usable unicast interface
// addresses. Loopback IPs are included so 127.0.0.1 / ::1 work without a
// hostname warning; link-local, unspecified and multicast addresses are
// excluded. localhost is provided as a DNS SAN.
func localSANs() (dns []string, ips []net.IP, err error) {
	host, err := os.Hostname()
	if err != nil {
		return nil, nil, fmt.Errorf("read hostname: %w", err)
	}
	dns = uniqueStrings([]string{"localhost", strings.ToLower(strings.TrimSpace(host))})

	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil, fmt.Errorf("list interfaces: %w", err)
	}
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var ip net.IP
			switch a := raw.(type) {
			case *net.IPNet:
				ip = a.IP
			case *net.IPAddr:
				ip = a.IP
			default:
				continue
			}
			if ip == nil || ip.IsUnspecified() ||
				ip.IsLinkLocalUnicast() || ip.IsMulticast() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				ip = v4
			} else if ip.To16() == nil {
				continue
			}
			key := ip.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			ips = append(ips, ip)
		}
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return dns, ips, nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	for i := range x {
		x[i] = strings.ToLower(strings.TrimSpace(x[i]))
	}
	for i := range y {
		y[i] = strings.ToLower(strings.TrimSpace(y[i]))
	}
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func sameIPs(a, b []net.IP) bool {
	if len(a) != len(b) {
		return false
	}
	x := make([]string, 0, len(a))
	y := make([]string, 0, len(b))
	for _, ip := range a {
		x = append(x, normalizeIP(ip))
	}
	for _, ip := range b {
		y = append(y, normalizeIP(ip))
	}
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func normalizeIP(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".goweb-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err == nil {
		return nil
	}
	// Windows does not replace an existing file with os.Rename. The small
	// remove+rename window is acceptable here because a crash simply causes a
	// regeneration on the next start.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(tmpName, path)
}

// AccessURLs returns the URLs a user can try for the configured listener.
// Wildcard listeners expand to localhost plus every usable interface address.
func AccessURLs(addr string, tlsEnabled bool) []string {
	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return []string{scheme + "://" + addr}
	}
	if port == "" {
		port = "24443"
	}
	seen := map[string]bool{}
	var out []string
	add := func(h string) {
		if h == "" {
			return
		}
		h = strings.Trim(h, "[]")
		if ip := net.ParseIP(h); ip != nil {
			h = ip.String()
		} else {
			h = strings.ToLower(h)
		}
		u := scheme + "://" + net.JoinHostPort(h, port)
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	if host != "" && host != "0.0.0.0" && host != "::" {
		add(host)
		return out
	}
	add("127.0.0.1")
	add("localhost")
	_, ips, err := localSANs()
	if err == nil {
		for _, ip := range ips {
			if ip.IsLoopback() {
				continue
			}
			add(ip.String())
		}
	}
	return out
}
