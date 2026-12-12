// Copyright (c) 2025 Reliant Labs
package secretexec

import (
	"bytes"
	"strings"
	"testing"
)

// TestArgvDigestGolden pins the digest both reliant and the control plane
// compute over argv. Changing it breaks every ticket in flight between versions.
func TestArgvDigestGolden(t *testing.T) {
	cases := map[string][]string{
		"4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945": {},
		"26ae0d2a0bc47e2b764fc978317612e6bcbd2cea82eec40835ca2df0e0f2eb29": {"scripts/downloads-cdn.sh", "--apply"},
	}
	for want, argv := range cases {
		if got := ArgvDigest(argv); got != want {
			t.Errorf("ArgvDigest(%q) = %s, want %s", argv, got, want)
		}
	}
	if ArgvDigest([]string{"a<b"}) == ArgvDigest([]string{"a\\u003cb"}) {
		t.Fatal("HTML escaping must be off: <, > and & are encoded literally")
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ref := SecretRef{Environment: "reliant/prod", Name: "CLOUDFLARE_API_TOKEN"}
	value := []byte("cf-token-0123456789")
	sealed, err := Seal(pub, ref, value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, string(value)) {
		t.Fatal("sealed form carries the plaintext")
	}
	got, err := Open(pub, priv, ref, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, value) {
		t.Fatalf("Open = %q, want %q", got, value)
	}

	if _, err := Open(pub, priv, SecretRef{Environment: "reliant/prod", Name: "OTHER"}, sealed); err == nil {
		t.Fatal("a box moved to another slot must not open")
	}
	pub2, priv2, _ := GenerateKey()
	if _, err := Open(pub2, priv2, ref, sealed); err == nil {
		t.Fatal("a box must not open with another exec's key")
	}
	short, _ := Seal(pub, ref, []byte("short"))
	if _, err := Open(pub, priv, ref, short); err == nil {
		t.Fatal("a value shorter than MinValueLen must be refused")
	}
}

func TestKeyEncoding(t *testing.T) {
	pub, _, _ := GenerateKey()
	got, err := DecodeKey(EncodeKey(pub))
	if err != nil || *got != *pub {
		t.Fatalf("round trip failed: %v", err)
	}
	if _, err := DecodeKey("AAAA"); err == nil {
		t.Fatal("a short key must be refused")
	}
}
