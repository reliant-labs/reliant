package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
)

// appleKey is a private key in the form of Apple's .p8 file.
func appleKey(t *testing.T) string {
	t.Helper()
	return ecKey(t, elliptic.P256())
}

func ecKey(t *testing.T, curve elliptic.Curve) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func appleSpec(key string) Spec {
	spec := v2Spec()
	spec.IdPs = append(spec.IdPs, IdP{Name: IdPName(IdPApple), Type: IdPApple, ClientID: "com.acme.web",
		ClientSecret: key, TeamID: "ABCDE12345", KeyID: "FGHIJ67890", Scopes: []string{"name", "email"}})
	return spec
}

func TestAppleIsConvergedAndItsKeyRotated(t *testing.T) {
	f := newFake(t)
	r, _ := newRec(t, f, nil)
	ctx := context.Background()
	first, second := appleKey(t), appleKey(t)
	spec := appleSpec(first)
	rep, err := r.Reconcile(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	apple := f.idp("forge:apple")
	if apple == nil || apple.Secret != first || apple.TeamID != "ABCDE12345" || apple.KeyID != "FGHIJ67890" || apple.ClientID != "com.acme.web" {
		t.Fatalf("apple was not created as declared (key matches: %t)", apple != nil && apple.Secret == first)
	}
	if !contains(f.loginIDPs, apple.ID) {
		t.Error("apple is not linked into the login policy")
	}
	var label string
	for _, s := range rep.Output.LoginPolicy.Social {
		if s.Type == "apple" && s.IdPID == apple.ID {
			label = s.Label
		}
	}
	if label != "Apple" {
		t.Errorf("login policy social = %+v, want an Apple button", rep.Output.LoginPolicy.Social)
	}
	quiet(t, f, r, spec)

	// A settings change keeps the stored key: an empty one is sent.
	f.mu.Lock()
	apple.TeamID = "ZZZZZ99999"
	f.mu.Unlock()
	if _, err := r.Reconcile(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if apple.TeamID != "ABCDE12345" || apple.Secret != first {
		t.Errorf("team id %q; key kept: %t", apple.TeamID, apple.Secret == first)
	}

	// A new key comes with a new key id.
	a := &spec.IdPs[len(spec.IdPs)-1]
	a.ClientSecret, a.KeyID = second, "KLMNO12345"
	if _, err := r.Reconcile(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if apple.Secret != second || apple.KeyID != "KLMNO12345" {
		t.Errorf("key id %q; new key applied: %t", apple.KeyID, apple.Secret == second)
	}
	quiet(t, f, r, spec)
}

// Zitadel parses the key only when a sign-in starts, so a bad one is refused
// here, the provider in use keeps working, and the value is never printed.
func TestAnUnusableAppleKeyIsRefusedAndKeepsTheOldOne(t *testing.T) {
	f := newFake(t)
	r, _ := newRec(t, f, nil)
	ctx := context.Background()
	good := appleKey(t)
	if _, err := r.Reconcile(ctx, appleSpec(good)); err != nil {
		t.Fatal(err)
	}
	apple := f.idp("forge:apple")
	for name, bad := range map[string]string{
		"not PEM":     "hunter2-not-a-key",
		"P-384":       ecKey(t, elliptic.P384()),
		"P-521":       ecKey(t, elliptic.P521()),
		"not PKCS #8": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("hunter2")})),
	} {
		_, err := r.Reconcile(ctx, appleSpec(bad))
		if err == nil || !strings.Contains(err.Error(), ".p8") {
			t.Errorf("%s: err = %v, want one naming the .p8 file", name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "aHVudGVy")) {
			t.Errorf("%s: the error quotes the key", name)
		}
		if apple.Secret != good || !contains(f.loginIDPs, apple.ID) {
			t.Errorf("%s: the working provider was changed", name)
		}
	}
}

func TestAppleNeedsItsTeamAndKeyID(t *testing.T) {
	r, _ := newRec(t, newFake(t), nil)
	spec := appleSpec(appleKey(t))
	spec.IdPs[len(spec.IdPs)-1].TeamID = ""
	if _, err := r.Reconcile(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "team id") {
		t.Errorf("err = %v, want one naming the team id", err)
	}
}
