// Copyright (c) 2026 Reliant Labs

// Package previewtunneltest makes preview grants for tests: a signing key,
// the JSON Web Key Set the tunnel listener is configured with, and grants for
// a machine and a port. It is test infrastructure, as net/http/httptest is;
// nothing that serves imports it.
//
//forge:exclude-contract: test fixtures (a key that signs preview grants), not a service
package previewtunneltest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The issuer and audience test grants carry.
const (
	Issuer   = "reliant-control-plane:test"
	Audience = "reliant-preview-tunnel:test"
)

// Key is a grant signing key.
type Key struct {
	ID      string
	Private *ecdsa.PrivateKey
}

// NewKey is a fresh P-256 signing key named kid.
func NewKey(t testing.TB, kid string) *Key {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Key{ID: kid, Private: priv}
}

// JWK is the key's public half as a JSON Web Key.
func (k *Key) JWK() map[string]string {
	pub, err := k.Private.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		panic(err)
	}
	return map[string]string{
		"kty": "EC", "crv": "P-256", "kid": k.ID, "alg": "ES256", "use": "sig",
		"x": base64.RawURLEncoding.EncodeToString(pub[1:33]),
		"y": base64.RawURLEncoding.EncodeToString(pub[33:]),
	}
}

// KeySet is the JSON Web Key Set of keys' public halves.
func KeySet(keys ...*Key) string {
	set := struct {
		Keys []map[string]string `json:"keys"`
	}{}
	for _, k := range keys {
		set.Keys = append(set.Keys, k.JWK())
	}
	b, err := json.Marshal(set)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Claims are a valid grant's claims for machineID and port, issued now.
func Claims(machineID string, port int, now time.Time) jwt.MapClaims {
	return jwt.MapClaims{
		"iss":        Issuer,
		"aud":        Audience,
		"machine_id": machineID,
		"port":       port,
		"iat":        now.Unix(),
		"exp":        now.Add(time.Minute).Unix(),
	}
}

// Grant is a valid grant for machineID and port, issued now, as the tunnel
// header carries it: "Bearer <grant>".
func (k *Key) Grant(t testing.TB, machineID string, port int) string {
	t.Helper()
	return "Bearer " + k.Sign(t, Claims(machineID, port, time.Now()))
}

// Sign signs claims with the key, ES256, under its kid.
func (k *Key) Sign(t testing.TB, claims jwt.Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = k.ID
	s, err := tok.SignedString(k.Private)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
