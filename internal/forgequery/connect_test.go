package forgequery

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMount(t *testing.T, path string, value []byte) {
	t.Helper()
	if err := os.WriteFile(path, value, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Each fixture has an independent trust root, so rotation must replace trust,
// not merely keep using a previously parsed pool.
func databaseCertificate(t *testing.T, name string) ([]byte, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	root, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root}), tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func databaseHandshake(t *testing.T, config *tls.Config, cert tls.Certificate) error {
	t.Helper()
	if config == nil {
		t.Fatal("connection omitted TLS")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		_ = tls.Server(server, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}).HandshakeContext(ctx)
	}()
	err := tls.Client(client, config).HandshakeContext(ctx)
	_ = client.Close()
	<-done
	return err
}

func mountedDatabase(t *testing.T) Database {
	t.Helper()
	dir := t.TempDir()
	d := Database{Name: "ledger", Host: "db.example", Port: 5432, Database: "ledger", Username: "reader", PasswordFile: filepath.Join(dir, "password"), CAFile: filepath.Join(dir, "ca"), SSLMode: sslVerifyFull}
	writeMount(t, d.PasswordFile, []byte("opaque-password\r\n\n"))
	return d
}

func TestConnConfigVerifiedTLS(t *testing.T) {
	root, cert := databaseCertificate(t, "db.example")
	otherRoot, otherCert := databaseCertificate(t, "db.example")
	_, wrongName := databaseCertificate(t, "wrong.example")
	for _, tc := range []struct {
		name       string
		root       []byte
		cert       tls.Certificate
		serverName string
		wantOK     bool
	}{
		{name: "host default", root: root, cert: cert, wantOK: true},
		{name: "explicit name", root: root, cert: cert, serverName: "db.example", wantOK: true},
		{name: "untrusted CA", root: otherRoot, cert: cert},
		{name: "wrong configured name", root: root, cert: cert, serverName: "wrong.example"},
		{name: "wrong certificate name", root: root, cert: wrongName},
		{name: "untrusted server", root: root, cert: otherCert},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := mountedDatabase(t)
			d.TLSServerName = tc.serverName
			if tc.serverName != "" {
				d.Host = "route.example" // Verification must use the explicit name, not the dial address.
			}
			writeMount(t, d.CAFile, tc.root)
			cfg, err := connConfig(d, "query-test")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Password != "opaque-password\r\n\n" || cfg.RuntimeParams["application_name"] != "query-test" {
				t.Fatal("credential bytes or application name changed")
			}
			if len(cfg.Fallbacks) != 0 || cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.RootCAs == nil || cfg.TLSConfig.MinVersion < tls.VersionTLS12 {
				t.Fatal("verify-full lost trust, verification, minimum TLS, or gained a fallback")
			}
			if err := databaseHandshake(t, cfg.TLSConfig, tc.cert); (err == nil) != tc.wantOK {
				t.Fatalf("handshake = %v, want success %v", err, tc.wantOK)
			}
		})
	}
}

func TestConnConfigMountedRotation(t *testing.T) {
	d := mountedDatabase(t)
	root, cert := databaseCertificate(t, d.Host)
	writeMount(t, d.CAFile, root)
	old, err := connConfig(d, "old")
	if err != nil {
		t.Fatal(err)
	}
	if err := databaseHandshake(t, old.TLSConfig, cert); err != nil {
		t.Fatal(err)
	}
	newRoot, newCert := databaseCertificate(t, d.Host)
	writeMount(t, d.CAFile, newRoot)
	writeMount(t, d.PasswordFile, []byte("rotated\n\r"))
	current, err := connConfig(d, "current")
	if err != nil {
		t.Fatal(err)
	}
	if current.Password != "rotated\n\r" {
		t.Fatal("mounted password was not reread exactly")
	}
	if err := databaseHandshake(t, current.TLSConfig, newCert); err != nil {
		t.Fatalf("rotated trust rejected: %v", err)
	}
	if databaseHandshake(t, old.TLSConfig, newCert) == nil || databaseHandshake(t, current.TLSConfig, cert) == nil {
		t.Fatal("old and rotated trust were not isolated")
	}
	for _, malformed := range []string{"", "not PEM", "-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----"} {
		writeMount(t, d.CAFile, []byte(malformed))
		if cfg, err := connConfig(d, "invalid"); err == nil || cfg != nil {
			t.Fatal("malformed mounted trust did not fail closed")
		}
	}
}

func TestConnConfigRejectsInvalidTrust(t *testing.T) {
	d := mountedDatabase(t)
	root, cert := databaseCertificate(t, d.Host)
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"malformed PEM", []byte("-----BEGIN CERTIFICATE-----\nprivate-sentinel\n-----END CERTIFICATE-----")},
		{"invalid DER", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("private-sentinel")})},
		{"private key", keyPEM},
		{"certificate then private key", append(append([]byte{}, root...), keyPEM...)},
		{"certificate then garbage", append(append([]byte{}, root...), []byte("private-sentinel")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeMount(t, d.CAFile, tc.data)
			cfg, err := connConfig(d, "invalid")
			if err == nil || cfg != nil {
				t.Fatal("invalid trust must fail closed, not return a connection or plaintext fallback")
			}
			// Only these bounded diagnostics may leave the credential holder.
			switch err.Error() {
			case "database ledger: CA bundle is not certificate PEM", "database ledger: CA bundle contains an invalid certificate":
			default:
				t.Fatal("unexpected diagnostic for invalid trust")
			}
			if strings.Contains(err.Error(), "private-sentinel") || strings.Contains(err.Error(), string(keyPEM)) {
				t.Fatal("trust material leaked in error")
			}
		})
	}
}

func TestConnConfigRequire(t *testing.T) {
	d := mountedDatabase(t)
	d.SSLMode = sslRequire // The CA file intentionally does not exist.
	cfg, err := connConfig(d, "require")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLSConfig == nil || !cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.MinVersion < tls.VersionTLS12 || len(cfg.Fallbacks) != 0 {
		t.Fatal("require must encrypt without verification or plaintext fallback")
	}
	_, cert := databaseCertificate(t, "unrelated.example")
	if err := databaseHandshake(t, cfg.TLSConfig, cert); err != nil {
		t.Fatalf("explicit require rejected untrusted/name-mismatched certificate: %v", err)
	}
}
