package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/queryapi"
)

func TestServingCertificateGenerated(t *testing.T) {
	before := time.Now()
	pair, err := servingCertificate("", "", "shop-prod")
	if err != nil {
		t.Fatal(err)
	}
	if len(pair.Certificate) != 1 || pair.PrivateKey == nil {
		t.Fatal("missing serving certificate or private key")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if cert.SerialNumber.Sign() <= 0 || cert.NotBefore.After(before) || cert.NotAfter.Before(before.Add(time.Hour)) {
		t.Fatal("invalid serial or validity interval")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	for _, host := range []string{queryapi.ServiceName, queryapi.ServiceName + ".shop-prod.svc", queryapi.ServiceName + ".shop-prod.svc.cluster.local", "127.0.0.1"} {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: host, CurrentTime: before, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			t.Fatalf("generated serving certificate for %s: %v", host, err)
		}
	}
	if err := cert.VerifyHostname("another-namespace.svc"); err == nil {
		t.Fatal("generated certificate accepted an unrelated hostname")
	}
	certPEM, keyPEM := servingPEM(t, pair)
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		t.Fatalf("generated key does not match certificate: %v", err)
	}
}

func servingPEM(t *testing.T, pair tls.Certificate) ([]byte, []byte) {
	t.Helper()
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
}

func TestServingCertificateExplicitPair(t *testing.T) {
	pair, err := servingCertificate("", "", "explicit")
	if err != nil {
		t.Fatal(err)
	}
	other, err := servingCertificate("", "", "other")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM := servingPEM(t, pair)
	_, otherKey := servingPEM(t, other)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	certFile := write("cert.pem", certPEM)
	keyFile := write("key.pem", keyPEM)
	badFile := write("malformed.pem", []byte("not a certificate or key"))
	mismatchFile := write("other-key.pem", otherKey)
	loaded, err := servingCertificate(certFile, keyFile, "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if string(loaded.Certificate[0]) != string(pair.Certificate[0]) {
		t.Fatal("explicit certificate replaced by a generated certificate")
	}
	for _, tc := range []struct{ name, cert, key string }{
		{"missing certificate", filepath.Join(dir, "absent"), keyFile},
		{"missing key", certFile, filepath.Join(dir, "absent")},
		{"certificate only", certFile, ""},
		{"key only", "", keyFile},
		{"malformed certificate", badFile, keyFile},
		{"malformed key", certFile, badFile},
		{"mismatched key", certFile, mismatchFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := servingCertificate(tc.cert, tc.key, "shop-prod"); err == nil {
				t.Fatal("invalid explicit pair must fail, not fall back to generation")
			}
		})
	}
}
