// Copyright (c) 2025 Reliant Labs
package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
)

var (
	ErrInvalidToken     = errors.New("invalid token")
	ErrExpiredToken     = errors.New("token expired")
	ErrInvalidSignature = errors.New("invalid signature")
	ErrInvalidPublicKey = errors.New("invalid public key")
)

// IsCredentialRejection reports whether err is the credential's own verdict —
// verification RAN and the token was rejected (unknown, malformed, wrong kind,
// revoked, expired, bad signature).
//
// Every OTHER error from a validator means verification never happened: the
// token store was unreachable, a query deadline blew, a JWKS fetch failed.
// Those must not be reported as a rejection. A caller that reports them as one
// tells the operator their credential was refused and to mint a new one, which
// cannot fix an unreachable dependency and buries the only real signal — this
// is not hypothetical; a Postgres stall surfaced to the CLI as
// "the API token stored in context "default" was rejected ... run
// 'reliant auth token create'".
//
// ErrInvalidPublicKey is deliberately NOT a rejection: it covers server
// misconfiguration and JWKS fetch failure, which are ours, not the caller's.
//
// A new rejection sentinel belongs in this list. That is the whole point of
// having one predicate instead of an errors.Is chain at each call site.
func IsCredentialRejection(err error) bool {
	return errors.Is(err, ErrInvalidToken) ||
		errors.Is(err, ErrExpiredToken) ||
		errors.Is(err, ErrInvalidSignature) ||
		errors.Is(err, ErrInvalidAPIKey)
}

// JWTClaims represents the JWT claims from Supabase
type JWTClaims struct {
	Sub   string `json:"sub"`   // User ID
	Email string `json:"email"` // User email
	Role  string `json:"role"`  // User role
	Exp   int64  `json:"exp"`   // Expiration time
	Iat   int64  `json:"iat"`   // Issued at
	// ClientID is the OAuth client the token was issued to. Supabase's OAuth
	// server adds it to the tokens it issues third-party clients; a session
	// from signing in to the app has none.
	ClientID string `json:"client_id,omitempty"`
	// Iss and Aud are the token's issuer and audience. JWTValidator checks
	// them against ExpectIssuer and ExpectAudience when those are set.
	Iss string   `json:"iss,omitempty"`
	Aud audience `json:"aud,omitempty"`
	// Credential is the kind of credential these claims were verified from,
	// set by the validator that verified them — never read from the token.
	Credential Credential `json:"-"`
	// ServiceAccount marks an access token acting as a service account
	// (AccessTokenAccount.ServiceAccount), set by ClaimsForAccessToken from
	// the token authority's answer — never read from a token.
	ServiceAccount bool `json:"-"`
	// EndUserID is the end user an end-user session token is bound to
	// (AccessTokenAccount.EndUserID), set by ClaimsForAccessToken from the
	// token authority's answer — never read from a token.
	EndUserID string `json:"-"`
}

// audience is a JWT aud claim, which RFC 7519 §4.1.3 allows as one string or
// an array of them.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

func (a audience) contains(want string) bool {
	for _, v := range a {
		if v == want {
			return true
		}
	}
	return false
}

// JWTHeader represents the JWT header
type JWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// JWTValidator validates Supabase JWT tokens using ECDSA public key (ES256)
type JWTValidator struct {
	publicKey *ecdsa.PublicKey
	// keysByKid holds every EC key the JWKS published, indexed by kid, so a
	// token is verified against the key its header names rather than always
	// the document's first key. Nil for PEM-constructed validators (single
	// key, no kid to match). During an IdP key rotation a JWKS carries both
	// the old and new key; picking Keys[0] unconditionally rejects every
	// token signed with the other one.
	keysByKid map[string]*ecdsa.PublicKey
	// requireEmailVerifiedClaim: a token with no email_verified claim
	// carries no email. Set at construction (RequireEmailVerifiedClaim); see
	// verifiedEmailClaim.
	requireEmailVerifiedClaim bool
	// issuer and audience, when set, are the exact iss and an aud the token
	// must carry (ExpectIssuer, ExpectAudience).
	issuer   string
	audience string
}

// ValidatorOption configures a JWTValidator at construction.
type ValidatorOption func(*JWTValidator)

// RequireEmailVerifiedClaim is the switch for the second half of the
// email_verified rollout (AUTH_REQUIRE_EMAIL_VERIFIED_CLAIM, the API server's
// config; control-plane's validator reads the same variable, and its KCL hands
// both processes one value). On, a token WITHOUT the claim carries no email;
// off keeps that token's email. Turn it on only once the Supabase custom
// access-token hook is live on the project (control-plane docs/runbook.md,
// "Supabase email_verified hook").
func RequireEmailVerifiedClaim(require bool) ValidatorOption {
	return func(v *JWTValidator) { v.requireEmailVerifiedClaim = require }
}

// ExpectIssuer makes the validator refuse a token whose iss is not exactly
// issuer (SUPABASE_JWT_ISSUER: https://<project>.supabase.co/auth/v1, or the
// project's custom domain). Empty checks nothing, as before.
func ExpectIssuer(issuer string) ValidatorOption {
	return func(v *JWTValidator) { v.issuer = issuer }
}

// ExpectAudience makes the validator refuse a token whose aud does not name
// audience (SUPABASE_JWT_AUDIENCE: "authenticated" for a Supabase session).
// Empty checks nothing, as before.
func ExpectAudience(audience string) ValidatorOption {
	return func(v *JWTValidator) { v.audience = audience }
}

func (v *JWTValidator) apply(opts []ValidatorOption) *JWTValidator {
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// NewJWTValidator creates a new JWT validator with ECDSA public key from PEM format
func NewJWTValidator(publicKeyPEM string, opts ...ValidatorOption) (*JWTValidator, error) {
	if publicKeyPEM == "" {
		return nil, ErrInvalidPublicKey
	}

	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil {
		return nil, fmt.Errorf("%w: failed to decode PEM block", ErrInvalidPublicKey)
	}

	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
	}

	ecdsaPub, ok := pub.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: not an ECDSA public key", ErrInvalidPublicKey)
	}

	return (&JWTValidator{publicKey: ecdsaPub}).apply(opts), nil
}

// ecdsaKeyFromCoordinates builds a public key from a JWK's x and y. The JWK
// spec fixes both at the curve's full byte width, but a decoder may hand back
// fewer bytes when the value has leading zeros, so they are left-padded before
// the SEC1 uncompressed point is parsed (which also rejects a point that is
// not on the curve).
func ecdsaKeyFromCoordinates(curve elliptic.Curve, x, y []byte) (*ecdsa.PublicKey, error) {
	size := (curve.Params().BitSize + 7) / 8
	if len(x) > size || len(y) > size {
		return nil, fmt.Errorf("coordinate longer than the %d bytes %s allows", size, curve.Params().Name)
	}
	point := make([]byte, 1+2*size)
	point[0] = 0x04
	copy(point[1+size-len(x):1+size], x)
	copy(point[1+2*size-len(y):], y)
	return ecdsa.ParseUncompressedPublicKey(curve, point)
}

// NewJWTValidatorFromJWKS creates a validator from JWKS JSON
func NewJWTValidatorFromJWKS(jwksJSON string, opts ...ValidatorOption) (*JWTValidator, error) {
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"` // Curve for EC keys
			X   string `json:"x"`   // X coordinate
			Y   string `json:"y"`   // Y coordinate
			Kid string `json:"kid"`
		} `json:"keys"`
	}

	if err := json.Unmarshal([]byte(jwksJSON), &jwks); err != nil {
		return nil, fmt.Errorf("%w: failed to parse JWKS: %v", ErrInvalidPublicKey, err)
	}

	if len(jwks.Keys) == 0 {
		return nil, fmt.Errorf("%w: no keys in JWKS", ErrInvalidPublicKey)
	}

	// Parse every EC key, indexed by kid, so validation can honor the token
	// header's kid. Non-EC entries are skipped (a JWKS may also publish RSA
	// keys for other consumers); at least one EC key is required.
	keysByKid := make(map[string]*ecdsa.PublicKey)
	var firstKey *ecdsa.PublicKey
	for _, key := range jwks.Keys {
		if key.Kty != "EC" {
			continue
		}

		var curve elliptic.Curve
		switch key.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("%w: unsupported curve %s", ErrInvalidPublicKey, key.Crv)
		}

		xBytes, err := base64.RawURLEncoding.DecodeString(key.X)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to decode X coordinate: %v", ErrInvalidPublicKey, err)
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(key.Y)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to decode Y coordinate: %v", ErrInvalidPublicKey, err)
		}

		ecdsaPub, err := ecdsaKeyFromCoordinates(curve, xBytes, yBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
		}
		if firstKey == nil {
			firstKey = ecdsaPub
		}
		if key.Kid != "" {
			keysByKid[key.Kid] = ecdsaPub
		}
	}

	if firstKey == nil {
		return nil, fmt.Errorf("%w: no EC keys in JWKS", ErrInvalidPublicKey)
	}

	return (&JWTValidator{publicKey: firstKey, keysByKid: keysByKid}).apply(opts), nil
}

// emailVerifiedClaim is the top-level claim the Supabase custom access-token
// hook stamps from auth.users.email_confirmed_at (control-plane
// deploy/supabase/hooks/custom_access_token_hook.sql).
const emailVerifiedClaim = "email_verified"

// verifiedEmailClaim returns the token's top-level email when the token
// vouches for it, and "" otherwise. The same rule as control-plane's
// internal/auth, so both services agree on who a caller's address is:
//
//   - An anonymous token never carries a confirmed address: GoTrue clears
//     is_anonymous in the same transaction that confirms one.
//   - When email_verified is PRESENT it decides, and only a JSON boolean true
//     keeps the address. GoTrue's top-level email is not proof of ownership
//     on its own: unlinking an identity promotes another identity's
//     unverified address onto the account and mints it into the next token.
//   - When it is ABSENT the hook did not mint the token. requireClaim off
//     keeps the address (the behaviour before the hook, so this ships first);
//     on, the address is dropped.
//
// Only the top level counts: user_metadata.email_verified is user-writable.
func verifiedEmailClaim(email string, raw map[string]any, requireClaim bool) string {
	if anonymous, _ := raw["is_anonymous"].(bool); anonymous {
		return ""
	}
	verified, present := raw[emailVerifiedClaim]
	if !present {
		if requireClaim {
			return ""
		}
		return email
	}
	if ok, _ := verified.(bool); !ok {
		return ""
	}
	return email
}

// LoadJWKS fetches a JWKS document from the given URL and returns a JWTValidator.
func LoadJWKS(ctx context.Context, jwksURL string, opts ...ValidatorOption) (*JWTValidator, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to create JWKS request: %v", ErrInvalidPublicKey, err)
	}

	client := observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 10 * time.Second})
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to fetch JWKS from %s: %v", ErrInvalidPublicKey, jwksURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: JWKS endpoint returned status %d", ErrInvalidPublicKey, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB limit
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read JWKS response: %v", ErrInvalidPublicKey, err)
	}

	return NewJWTValidatorFromJWKS(string(body), opts...)
}

// ValidateToken validates a JWT token and returns the claims
func (v *JWTValidator) ValidateToken(tokenString string) (*JWTClaims, error) {
	// Split token into parts
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}

	// Decode and verify header
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decode header", ErrInvalidToken)
	}

	var header JWTHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("%w: failed to parse header", ErrInvalidToken)
	}

	// Verify algorithm
	if header.Alg != "ES256" {
		return nil, fmt.Errorf("%w: unsupported algorithm %s, expected ES256", ErrInvalidToken, header.Alg)
	}

	// Pick the verification key. When the JWKS published multiple keys and the
	// token names one by kid, verify against exactly that key — never fall
	// back to another on a named-but-unknown kid, which would let a token
	// shop for a more favorable key. Tokens without a kid, and validators
	// built from a single PEM key, use the default key as before.
	verifyKey := v.publicKey
	if header.Kid != "" && len(v.keysByKid) > 0 {
		key, ok := v.keysByKid[header.Kid]
		if !ok {
			return nil, fmt.Errorf("%w: unknown key id %q", ErrInvalidToken, header.Kid)
		}
		verifyKey = key
	}

	// Verify signature
	if err := v.verifySignatureWithKey(verifyKey, parts[0], parts[1], parts[2]); err != nil {
		return nil, err
	}

	// Decode payload
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decode payload", ErrInvalidToken)
	}

	// Parse claims
	var claims JWTClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("%w: failed to parse claims", ErrInvalidToken)
	}

	// Check expiration. A token must carry one: with no exp (or exp 0) it
	// would be valid forever, and every Supabase session token has one.
	if claims.Exp <= 0 {
		return nil, fmt.Errorf("%w: no expiry", ErrInvalidToken)
	}
	if time.Now().Unix() > claims.Exp {
		return nil, ErrExpiredToken
	}
	// The issuer and audience the deployment expects, when it names them:
	// a token signed with the right key for another issuer or audience is
	// still not a session of this one.
	if v.issuer != "" && claims.Iss != v.issuer {
		return nil, fmt.Errorf("%w: issuer %q is not the expected issuer", ErrInvalidToken, claims.Iss)
	}
	if v.audience != "" && !claims.Aud.contains(v.audience) {
		return nil, fmt.Errorf("%w: audience is not %q", ErrInvalidToken, v.audience)
	}

	// The email rule reads claims JWTClaims does not model, and must not
	// reject a token over their shape — so a second, untyped decode.
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("%w: failed to parse claims", ErrInvalidToken)
	}
	claims.Email = verifiedEmailClaim(claims.Email, raw, v.requireEmailVerifiedClaim)

	// The real provider's tokens are checked against this split after every
	// deploy that changes it: dev-docs/human-only-approvals-verification.md.
	claims.Credential = CredentialSession
	if claims.ClientID != "" {
		claims.Credential = CredentialOAuthClient
	}

	return &claims, nil
}

// verifySignatureWithKey verifies the JWT signature using ECDSA (ES256)
// against the given key (selected by kid when the JWKS published several).
func (v *JWTValidator) verifySignatureWithKey(publicKey *ecdsa.PublicKey, header, payload, signature string) error {
	// Create the message that was signed
	message := header + "." + payload

	// Hash the message
	hash := sha256.Sum256([]byte(message))

	// Decode the signature
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: failed to decode signature", ErrInvalidSignature)
	}

	// ECDSA signature can be in two formats:
	// 1. ASN.1 DER encoded (standard)
	// 2. Raw format (r || s concatenated)
	var r, s *big.Int

	// Try ASN.1 format first
	var ecdsaSig struct {
		R, S *big.Int
	}
	if _, err := asn1.Unmarshal(sig, &ecdsaSig); err == nil {
		r = ecdsaSig.R
		s = ecdsaSig.S
	} else {
		// Try raw format (64 bytes for P-256: 32 bytes R + 32 bytes S)
		if len(sig) != 64 {
			return fmt.Errorf("%w: invalid ECDSA signature length %d, expected 64", ErrInvalidSignature, len(sig))
		}
		r = new(big.Int).SetBytes(sig[:32])
		s = new(big.Int).SetBytes(sig[32:])
	}

	// Verify the signature
	if !ecdsa.Verify(publicKey, hash[:], r, s) {
		return ErrInvalidSignature
	}

	return nil
}
