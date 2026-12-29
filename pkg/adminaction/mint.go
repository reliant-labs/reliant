package adminaction

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// Signer signs operator tokens with an ES256 (ECDSA P-256) private key it
// holds. Implement it over OpenBao/Vault transit, a cloud KMS or an HSM;
// [NewKeySigner] wraps an in-process key.
type Signer interface {
	// KeyID is the kid the verifier finds the public key under, by
	// convention "<env_id>.<generation>.<version>". It must name the key
	// version Sign uses: a transit-backed Signer pins the version, or checks
	// the version transit reports and fails on a mismatch.
	KeyID() string
	// Sign signs SHA-256(signingInput) and returns the ASN.1 DER ECDSA
	// signature (the form transit, KMSes and crypto/ecdsa.SignASN1 return).
	// It hashes signingInput itself; it is never handed a digest.
	Sign(ctx context.Context, signingInput []byte) ([]byte, error)
}

// NewKeySigner is a [Signer] over an in-process P-256 private key, for
// tests, self-hosted envs and tools that hold the key themselves.
func NewKeySigner(kid string, key *ecdsa.PrivateKey) (Signer, error) {
	if kid == "" {
		return nil, errors.New("adminaction: a signer needs a key id")
	}
	if key == nil || key.Curve != elliptic.P256() {
		return nil, errors.New("adminaction: ES256 needs a P-256 private key")
	}
	return &keySigner{kid: kid, key: key}, nil
}

type keySigner struct {
	kid string
	key *ecdsa.PrivateKey
}

func (s *keySigner) KeyID() string { return s.kid }

func (s *keySigner) Sign(_ context.Context, signingInput []byte) ([]byte, error) {
	digest := sha256.Sum256(signingInput)
	return ecdsa.SignASN1(rand.Reader, s.key, digest[:])
}

// Mint signs c as an operator token with signer and returns the compact JWS.
//
// It fills ID (128 random bits), IssuedAt (now) and ExpiresAt (IssuedAt +
// MaxTTL) when they are zero, and refuses claims no verifier would accept:
// no issuer, audience, subject, procedure or body hash; a procedure not of
// the form "/pkg.Service/Method"; a body hash that is not a SHA-256; a
// lifetime above MaxTTL; a reason over MaxReasonLen characters. A token
// bound to no procedure or no body cannot be minted.
func Mint(ctx context.Context, signer Signer, c Claims) (string, error) {
	if signer == nil {
		return "", errors.New("adminaction: Mint needs a signer")
	}
	kid := signer.KeyID()
	if kid == "" {
		return "", errors.New("adminaction: the signer has no key id")
	}
	if c.ID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", fmt.Errorf("adminaction: draw a token id: %w", err)
		}
		c.ID = hex.EncodeToString(b[:])
	}
	if c.IssuedAt.IsZero() {
		c.IssuedAt = time.Now()
	}
	if c.ExpiresAt.IsZero() {
		c.ExpiresAt = c.IssuedAt.Add(MaxTTL)
	}
	if err := c.validate(); err != nil {
		return "", err
	}

	header, err := json.Marshal(map[string]string{"alg": Algorithm, "typ": TokenType, "kid": kid})
	if err != nil {
		return "", fmt.Errorf("adminaction: encode the header: %w", err)
	}
	payload, err := json.Marshal(c.wire())
	if err != nil {
		return "", fmt.Errorf("adminaction: encode the claims: %w", err)
	}
	signingInput := b64(header) + "." + b64(payload)
	der, err := signer.Sign(ctx, []byte(signingInput))
	if err != nil {
		return "", fmt.Errorf("adminaction: sign the operator token: %w", err)
	}
	sig, err := joseSignature(der)
	if err != nil {
		return "", err
	}
	return signingInput + "." + b64(sig), nil
}

// validate is Mint's refusal of a token no verifier should accept.
func (c Claims) validate() error {
	var problems []string
	need := func(v, name string) {
		if v == "" {
			problems = append(problems, name+" is required")
		}
	}
	need(c.Issuer, "issuer (iss)")
	need(c.Audience, "audience (aud)")
	need(c.Subject, "subject (sub)")
	need(c.Procedure, "procedure (proc)")
	need(c.RequestSHA256, "body hash (req)")
	if c.Procedure != "" && !validProcedure(c.Procedure) {
		problems = append(problems, fmt.Sprintf("procedure %q is not of the form /pkg.Service/Method", c.Procedure))
	}
	if c.RequestSHA256 != "" {
		if raw, err := base64.RawURLEncoding.DecodeString(c.RequestSHA256); err != nil || len(raw) != sha256.Size {
			problems = append(problems, "body hash (req) is not an unpadded base64url SHA-256; use BodyHash")
		}
	}
	if ttl := c.ExpiresAt.Sub(c.IssuedAt); ttl <= 0 || ttl > MaxTTL {
		problems = append(problems, fmt.Sprintf("lifetime %s is outside (0, %s]", ttl, MaxTTL))
	}
	if !c.NotBefore.IsZero() && c.NotBefore.After(c.ExpiresAt) {
		problems = append(problems, "not-before (nbf) is after expiry (exp)")
	}
	if utf8.RuneCountInString(c.Reason) > MaxReasonLen {
		problems = append(problems, fmt.Sprintf("reason is longer than %d characters", MaxReasonLen))
	}
	if len(problems) > 0 {
		return fmt.Errorf("adminaction: refusing to mint: %s", strings.Join(problems, "; "))
	}
	return nil
}

// validProcedure reports whether p is "/pkg.Service/Method".
func validProcedure(p string) bool {
	rest, ok := strings.CutPrefix(p, "/")
	if !ok {
		return false
	}
	svc, method, ok := strings.Cut(rest, "/")
	return ok && svc != "" && method != "" && strings.Contains(svc, ".") && !strings.Contains(method, "/")
}

// joseSignature converts an ASN.1 DER ECDSA P-256 signature to the JOSE
// form, r‖s, each left-padded to 32 bytes (RFC 7518 §3.4).
func joseSignature(der []byte) ([]byte, error) {
	var sig struct{ R, S *big.Int }
	rest, err := asn1.Unmarshal(der, &sig)
	if err != nil || len(rest) != 0 || sig.R == nil || sig.S == nil {
		return nil, errors.New("adminaction: the signer did not return an ASN.1 DER ECDSA signature")
	}
	const size = 32
	if sig.R.Sign() <= 0 || sig.S.Sign() <= 0 || sig.R.BitLen() > size*8 || sig.S.BitLen() > size*8 {
		return nil, errors.New("adminaction: the signer's signature is not a P-256 signature")
	}
	out := make([]byte, 2*size)
	sig.R.FillBytes(out[:size])
	sig.S.FillBytes(out[size:])
	return out, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
