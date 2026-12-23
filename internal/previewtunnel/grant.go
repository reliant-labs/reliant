// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/golang-jwt/jwt/v5"
)

// A preview grant is what lets one forwarded request through the tunnel
// listener: a short-lived JWT the control plane signs for exactly one machine
// and one port, carried in HeaderAuthorization as "Bearer <grant>". The
// listener verifies it against the public keys it is configured with
// (GatewayConfig preview_grant_keys) and holds no key that could make one.
//
//	header:  {"alg": "ES256", "kid": "<key id>"}
//	payload: {"iss": "<issuer>", "aud": "<audience>", "machine_id": "<daemon id>",
//	          "port": <1-65535>, "iat": <unix seconds>, "exp": <unix seconds>}
//
// Every claim is required. iss and aud must equal the listener's configured
// issuer and audience, which name the environment, so a grant for one
// environment is refused in another. machine_id must equal the
// X-Reliant-Tunnel-Daemon header exactly, and port the port the request's
// path starts with. exp may be at most GrantMaxLifetime after iat, and the
// clocks may disagree by at most GrantLeeway. iat, exp and nbf (which a
// grant need not carry) are whole seconds, JSON integers. A header naming
// critical extensions ("crit") is refused: the listener implements none.
const (
	// GrantAlgorithm is the only signature algorithm a grant may use.
	GrantAlgorithm = "ES256"
	// ClaimMachineID is the machine (daemon id) a grant is for.
	ClaimMachineID = "machine_id"
	// ClaimPort is the port on that machine a grant is for: a JSON integer.
	ClaimPort = "port"
	// GrantMaxLifetime is the longest a grant may live, exp minus iat.
	GrantMaxLifetime = 120 * time.Second
	// GrantLeeway is how far the signer's clock and this one may disagree.
	GrantLeeway = 5 * time.Second
)

// Why a grant was refused: the "reason" of the refusal's log line and the
// body of its 401/403. Neither ever carries the grant itself.
const (
	// GrantMissing: no grant, or not "Bearer <grant>".
	GrantMissing = "grant_missing"
	// GrantNoKeys: the listener has no usable grant keys; it refuses all.
	GrantNoKeys = "grant_no_keys"
	// GrantMalformed: not a well-formed JWT, or one whose header names
	// critical extensions.
	GrantMalformed = "grant_malformed"
	// GrantAlgorithmRefused: an algorithm other than ES256 (none included).
	GrantAlgorithmRefused = "grant_algorithm"
	// GrantUnknownKey: no kid, or a kid the listener has no key for.
	GrantUnknownKey = "grant_unknown_key"
	// GrantBadSignature: the signature does not verify.
	GrantBadSignature = "grant_signature"
	// GrantExpired: past exp (plus the leeway).
	GrantExpired = "grant_expired"
	// GrantNotYetValid: iat (or nbf) in the future past the leeway.
	GrantNotYetValid = "grant_not_yet_valid"
	// GrantTooLong: exp is more than GrantMaxLifetime after iat, or not
	// after it at all.
	GrantTooLong = "grant_lifetime"
	// GrantWrongIssuer: iss is not the configured issuer.
	GrantWrongIssuer = "grant_issuer"
	// GrantWrongAudience: aud is not exactly the configured audience.
	GrantWrongAudience = "grant_audience"
	// GrantBadClaims: a required claim is missing or malformed (a time
	// that is not whole seconds included).
	GrantBadClaims = "grant_claims"
	// GrantOtherMachine: machine_id is not the request's machine.
	GrantOtherMachine = "grant_machine"
	// GrantOtherPort: port is not the request's port.
	GrantOtherPort = "grant_port"
)

// GrantConfig is what a listener verifies grants with.
type GrantConfig struct {
	// Keys is a JSON Web Key Set of the public keys grants may be signed
	// with: EC P-256 keys, each with a unique kid. Two or more during a
	// rotation. Empty refuses every grant.
	Keys string
	// Issuer is the iss every grant must carry.
	Issuer string
	// Audience is the aud every grant must carry.
	Audience string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Grant is a verified grant.
type Grant struct {
	KeyID     string
	MachineID string
	Port      int
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// grantVerifier verifies grants. A nil verifier refuses every one
// (GrantNoKeys).
type grantVerifier struct {
	keys     map[string]*ecdsa.PublicKey
	issuer   string
	audience string
	now      func() time.Time
	parser   *jwt.Parser
}

// newGrantVerifier builds a verifier from cfg. With no keys it returns nil
// and no error: the listener refuses everything, which is the state before
// the keys are configured. Keys without an issuer and audience, or a key set
// that does not parse, are an error.
func newGrantVerifier(cfg GrantConfig) (*grantVerifier, error) {
	if strings.TrimSpace(cfg.Keys) == "" {
		return nil, nil
	}
	keys, err := ParseGrantKeys(cfg.Keys)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Issuer) == "" || strings.TrimSpace(cfg.Audience) == "" {
		return nil, errors.New("preview grant keys are configured without PREVIEW_GRANT_ISSUER and PREVIEW_GRANT_AUDIENCE")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &grantVerifier{
		keys:     keys,
		issuer:   cfg.Issuer,
		audience: cfg.Audience,
		now:      now,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{GrantAlgorithm}),
			jwt.WithIssuer(cfg.Issuer),
			jwt.WithAudience(cfg.Audience),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithLeeway(GrantLeeway),
			jwt.WithTimeFunc(now),
			jwt.WithStrictDecoding(),
		),
	}, nil
}

// ParseGrantKeys reads a JSON Web Key Set of grant public keys. Every entry
// must be a public EC P-256 key ("kty": "EC", "crv": "P-256", "x", "y") with
// a kid no other entry has; "alg", when present, must be ES256 and "use",
// when present, "sig". An entry carrying a private key ("d") is refused: the
// listener's configuration holds public keys only.
func ParseGrantKeys(jwks string) (map[string]*ecdsa.PublicKey, error) {
	var set struct {
		Keys []map[string]json.RawMessage `json:"keys"`
	}
	dec := json.NewDecoder(strings.NewReader(jwks))
	if err := dec.Decode(&set); err != nil {
		return nil, fmt.Errorf("preview grant keys: not a JSON Web Key Set: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("preview grant keys: something follows the key set")
	}
	if len(set.Keys) == 0 {
		return nil, errors.New("preview grant keys: the key set has no keys")
	}
	keys := make(map[string]*ecdsa.PublicKey, len(set.Keys))
	for i, entry := range set.Keys {
		str := func(name string) string {
			var s string
			_ = json.Unmarshal(entry[name], &s)
			return s
		}
		kid := str("kid")
		switch {
		case kid == "":
			return nil, fmt.Errorf("preview grant keys: key %d has no kid", i)
		case keys[kid] != nil:
			return nil, fmt.Errorf("preview grant keys: kid %q appears twice", kid)
		case entry["d"] != nil:
			return nil, fmt.Errorf("preview grant keys: key %q is a private key; configure the public key only", kid)
		case str("kty") != "EC" || str("crv") != "P-256":
			return nil, fmt.Errorf("preview grant keys: key %q is not an EC P-256 key", kid)
		case entry["alg"] != nil && str("alg") != GrantAlgorithm:
			return nil, fmt.Errorf("preview grant keys: key %q is not for %s", kid, GrantAlgorithm)
		case entry["use"] != nil && str("use") != "sig":
			return nil, fmt.Errorf("preview grant keys: key %q is not a signing key", kid)
		}
		x, errX := base64.RawURLEncoding.DecodeString(str("x"))
		y, errY := base64.RawURLEncoding.DecodeString(str("y"))
		if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
			return nil, fmt.Errorf("preview grant keys: key %q has malformed coordinates", kid)
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return nil, fmt.Errorf("preview grant keys: key %q is not a point on P-256: %w", kid, err)
		}
		keys[kid] = pub
	}
	return keys, nil
}

// errors a key lookup returns, mapped to their reasons in verify.
var (
	errGrantAlgorithm  = errors.New("preview grant: algorithm is not " + GrantAlgorithm)
	errGrantUnknownKey = errors.New("preview grant: unknown key id")
	errGrantCritical   = errors.New("preview grant: the header names critical extensions")
)

// grantClaims is a grant's payload.
type grantClaims struct {
	jwt.RegisteredClaims
	MachineID *string         `json:"machine_id"`
	Port      json.RawMessage `json:"port"`
}

// grantPortLiteral is the port claim as the signer must write it: a JSON
// integer with no sign, fraction, exponent or leading zero.
var grantPortLiteral = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)

// grantTimes are a grant's time claims as written. The library reads a
// NumericDate with a fraction and drops the fraction, so the lifetime and
// the leeway would be measured on rounded times; a grant's times must be
// whole seconds instead. The tags match grantClaims', so the payload is read
// the same way (a name in another case, a repeated name).
type grantTimes struct {
	IssuedAt  json.RawMessage `json:"iat"`
	ExpiresAt json.RawMessage `json:"exp"`
	NotBefore json.RawMessage `json:"nbf"`
}

// grantSecondsLiteral is a time claim as the signer must write it: whole
// unix seconds, a JSON integer with no sign, fraction or exponent.
var grantSecondsLiteral = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})$`)

// wholeSeconds reports whether every time claim in the token's payload is
// written in whole seconds (nbf may be absent). The token has already
// parsed, so its payload decodes.
func wholeSeconds(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return false
	}
	var times grantTimes
	if err := json.Unmarshal(payload, &times); err != nil {
		return false
	}
	whole := func(raw json.RawMessage, optional bool) bool {
		if raw == nil {
			return optional
		}
		return grantSecondsLiteral.Match(bytes.TrimSpace(raw))
	}
	return whole(times.IssuedAt, false) && whole(times.ExpiresAt, false) && whole(times.NotBefore, true)
}

// verify checks a grant's signature and claims. It returns the verified
// grant, or the refusal reason and the kid the grant named (for the log
// line; "" when it named none).
func (v *grantVerifier) verify(token string) (*Grant, string, string) {
	if v == nil {
		return nil, GrantNoKeys, ""
	}
	var claims grantClaims
	var kid string
	_, err := v.parser.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		kid, _ = t.Header["kid"].(string)
		if t.Method == nil || t.Method.Alg() != GrantAlgorithm {
			return nil, errGrantAlgorithm
		}
		key := v.keys[kid]
		if key == nil {
			return nil, errGrantUnknownKey
		}
		if _, ok := t.Header["crit"]; ok {
			return nil, errGrantCritical
		}
		return key, nil
	})
	kid = loggableKeyID(kid)
	if err != nil {
		return nil, grantErrorReason(err), kid
	}
	if claims.IssuedAt == nil || claims.ExpiresAt == nil || !wholeSeconds(token) {
		return nil, GrantBadClaims, kid
	}
	if life := claims.ExpiresAt.Sub(claims.IssuedAt.Time); life <= 0 || life > GrantMaxLifetime {
		return nil, GrantTooLong, kid
	}
	if len(claims.Audience) != 1 {
		return nil, GrantWrongAudience, kid
	}
	if claims.MachineID == nil || *claims.MachineID == "" {
		return nil, GrantBadClaims, kid
	}
	port, ok := parseGrantPort(claims.Port)
	if !ok {
		return nil, GrantBadClaims, kid
	}
	return &Grant{
		KeyID:     kid,
		MachineID: *claims.MachineID,
		Port:      port,
		IssuedAt:  claims.IssuedAt.Time,
		ExpiresAt: claims.ExpiresAt.Time,
	}, "", kid
}

// parseGrantPort reads the port claim: a JSON integer literal, 1-65535.
func parseGrantPort(raw json.RawMessage) (int, bool) {
	lit := string(bytes.TrimSpace(raw))
	if !grantPortLiteral.MatchString(lit) {
		return 0, false
	}
	port, err := strconv.Atoi(lit)
	return port, err == nil && port <= 65535
}

// grantErrorReason maps a parse error to its refusal reason. The order
// matters: a grant can fail several checks, and the first that applies
// names it.
func grantErrorReason(err error) string {
	switch {
	case errors.Is(err, errGrantAlgorithm):
		return GrantAlgorithmRefused
	case errors.Is(err, errGrantUnknownKey):
		return GrantUnknownKey
	case errors.Is(err, errGrantCritical), errors.Is(err, jwt.ErrTokenMalformed):
		return GrantMalformed
	case errors.Is(err, jwt.ErrTokenSignatureInvalid), errors.Is(err, jwt.ErrTokenUnverifiable):
		// An algorithm outside WithValidMethods is reported here too.
		if strings.Contains(err.Error(), "signing method") {
			return GrantAlgorithmRefused
		}
		return GrantBadSignature
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return GrantBadClaims
	case errors.Is(err, jwt.ErrTokenExpired):
		return GrantExpired
	case errors.Is(err, jwt.ErrTokenUsedBeforeIssued), errors.Is(err, jwt.ErrTokenNotValidYet):
		return GrantNotYetValid
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return GrantWrongIssuer
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return GrantWrongAudience
	case errors.Is(err, jwt.ErrTokenInvalidClaims):
		return GrantBadClaims
	default:
		return GrantMalformed
	}
}

// loggableKeyID is a grant's kid as a log line may carry it: the kid is the
// caller's text, so anything but a short printable one is dropped.
func loggableKeyID(kid string) string {
	if len(kid) > 64 {
		return ""
	}
	for _, r := range kid {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return ""
		}
	}
	return kid
}
