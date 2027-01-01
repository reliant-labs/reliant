package adminaction

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// JWK is the public half of an operator-token signing key, as published in
// the env's key set.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
}

// NewJWK publishes pub (a P-256 public key) under kid.
func NewJWK(kid string, pub *ecdsa.PublicKey) (JWK, error) {
	if kid == "" {
		return JWK{}, errors.New("adminaction: a JWK needs a key id")
	}
	if pub == nil || pub.Curve != elliptic.P256() {
		return JWK{}, errors.New("adminaction: ES256 needs a P-256 public key")
	}
	raw, err := pub.Bytes() // 0x04 ‖ X ‖ Y, each 32 bytes
	if err != nil {
		return JWK{}, fmt.Errorf("adminaction: encode the public key: %w", err)
	}
	return JWK{Kty: "EC", Crv: "P-256", X: b64(raw[1:33]), Y: b64(raw[33:]), Kid: kid, Alg: Algorithm, Use: "sig"}, nil
}

// NewJWKFromPEM is [NewJWK] for a PEM "PUBLIC KEY" (PKIX) block, the form
// transit returns public key versions in.
func NewJWKFromPEM(kid, pemKey string) (JWK, error) {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return JWK{}, errors.New("adminaction: the public key is not PEM")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return JWK{}, fmt.Errorf("adminaction: parse the public key: %w", err)
	}
	pub, ok := key.(*ecdsa.PublicKey)
	if !ok {
		return JWK{}, fmt.Errorf("adminaction: the public key is %T, not ECDSA", key)
	}
	return NewJWK(kid, pub)
}

// KeySet is the JWKS snapshot document an app verifies operator tokens
// against (the forge/pkg/auth JWKS snapshot format): a JWKS with the issuer
// it is for and when it was delivered. A verifier refuses it once
// DeliveredAt is older than its MaxAge, so the publisher re-delivers it on a
// schedule. During a rotation it holds the old and the new key.
type KeySet struct {
	Issuer      string    `json:"issuer"`
	DeliveredAt time.Time `json:"delivered_at"`
	Keys        []JWK     `json:"keys"`
}

// Marshal encodes the document, refusing one a verifier could not use.
func (s KeySet) Marshal() ([]byte, error) {
	if len(s.Keys) == 0 {
		return nil, errors.New("adminaction: a key set needs at least one key")
	}
	if s.DeliveredAt.IsZero() {
		return nil, errors.New("adminaction: a key set needs delivered_at, or its age cannot be judged")
	}
	return json.Marshal(s)
}
