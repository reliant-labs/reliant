package adminaction

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/reliant-labs/forge/pkg/auth"
)

// Operator is the operator a verified token names: an alias for
// auth.Operator, which authn.GetOperator returns to handlers.
type Operator = auth.Operator

// VerifierConfig configures a [Verifier]. Issuer, Audience and a Keys source
// are required.
type VerifierConfig struct {
	// Keys is the delivered JWKS snapshot of this env's signing keys
	// (forge/pkg/auth): a File re-read when it changes, or an Inline value.
	// MaxAge defaults to 7 days; past it every call fails Unavailable until
	// keys are re-delivered. Keys.Issuer defaults to Issuer.
	Keys auth.JWKSSnapshot
	// Issuer is the control plane's admin-actions issuer; iss must equal it.
	Issuer string
	// Audience is AudienceFor(this env); aud must equal it.
	Audience string
	// Release is the running release id (FORGE_RELEASE). When it and the
	// token's rel are both set they must match (FailedPrecondition
	// release_skew). Empty skips the check.
	Release string
	// Instance is this pod's unique name (HOSTNAME). With the default JTI
	// store, both Instance and the token's inst must be set and match.
	// With an explicit JTI store, they must match when both are set.
	Instance string
	// JTI records spent token ids. Nil means a [MemoryJTIStore] of
	// DefaultJTICapacity, accepting only tokens pinned to this instance.
	// Unbound tokens require an explicit store shared by all accepting
	// processes. A single-process listener can explicitly use MemoryJTIStore.
	// Custom stores must retain ids using the same clock as Now.
	JTI JTIStore
	// Leeway is the clock skew allowed on exp, nbf and iat. Zero means
	// DefaultLeeway; it may not exceed MaxLeeway.
	Leeway time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Verifier checks operator tokens. It is safe for concurrent use.
type Verifier struct {
	keys     *auth.SnapshotKeys
	issuer   string
	audience string
	release  string
	instance string
	jti      JTIStore
	localJTI bool
	leeway   time.Duration
	now      func() time.Time
}

// NewVerifier builds a verifier. It fails only on a configuration no token
// could pass, never on the keys: absent or stale keys make each call fail
// Unavailable (see [Verifier.KeysReady]) so the app still boots.
func NewVerifier(cfg VerifierConfig) (*Verifier, error) {
	var problems []string
	if cfg.Issuer == "" {
		problems = append(problems, "Issuer is required")
	}
	if !strings.HasPrefix(cfg.Audience, AudiencePrefix) || cfg.Audience == AudiencePrefix {
		problems = append(problems, fmt.Sprintf("Audience must be AudienceFor(<env_id>), got %q", cfg.Audience))
	}
	if cfg.Keys.File == "" && cfg.Keys.Inline == "" {
		problems = append(problems, "Keys needs a File or an Inline JWKS snapshot")
	}
	if cfg.Leeway < 0 || cfg.Leeway > MaxLeeway {
		problems = append(problems, fmt.Sprintf("Leeway %s is outside [0, %s]", cfg.Leeway, MaxLeeway))
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("adminaction: NewVerifier: %s", strings.Join(problems, "; "))
	}
	keys := cfg.Keys
	if keys.Issuer == "" {
		keys.Issuer = cfg.Issuer
	}
	v := &Verifier{
		keys:     auth.NewSnapshotKeys(keys),
		issuer:   cfg.Issuer,
		audience: cfg.Audience,
		release:  cfg.Release,
		instance: cfg.Instance,
		jti:      cfg.JTI,
		leeway:   cfg.Leeway,
		now:      cfg.Now,
	}
	if v.now == nil {
		v.now = time.Now
	}
	if v.jti == nil {
		store := NewMemoryJTIStore(0)
		store.now = v.now
		v.jti = store
		v.localJTI = true
	}
	if v.leeway == 0 {
		v.leeway = DefaultLeeway
	}
	return v, nil
}

// KeysReady reports whether fresh keys are delivered. The error wraps
// auth.ErrJWKSSnapshotUnusable and says why not.
func (v *Verifier) KeysReady() error {
	_, err := v.keys.Check()
	return err
}

// Request is the call a token is presented with, as received.
type Request struct {
	// Procedure is the request path, "/pkg.Service/Method".
	Procedure string
	// Body is the exact HTTP request body, before any decoding.
	Body []byte
	// DryRun is true when the request carried DryRunHeader: 1.
	DryRun bool
}

// Verify checks token for req and returns the operator it names. Every
// failure is a svcerr error carrying one of the Refusal* constants:
// Unauthenticated for a token that is not valid at all, PermissionDenied for
// a valid token presented for another call, FailedPrecondition for release
// skew and Unavailable when no keys are delivered.
//
// The token's id is spent only once every other check passed, so the same
// token presented again — to any procedure, with any body — is refused.
func (v *Verifier) Verify(ctx context.Context, token string, req Request) (*Operator, error) {
	if token == "" {
		return nil, unauthenticated(RefusalMissingToken, "no operator token")
	}
	if err := checkHeader(token); err != nil {
		return nil, err
	}

	var w wireClaims
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{Algorithm}),
		jwt.WithLeeway(v.leeway),
		jwt.WithTimeFunc(v.now),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	)
	if _, err := parser.ParseWithClaims(token, &w, v.keys.Keyfunc); err != nil {
		return nil, parseRefusal(err)
	}
	c := w.claims()

	switch {
	case c.IssuedAt.IsZero():
		return nil, unauthenticated(RefusalLifetime, "operator token has no iat")
	case c.ExpiresAt.Sub(c.IssuedAt) <= 0 || c.ExpiresAt.Sub(c.IssuedAt) > MaxTTL:
		return nil, unauthenticated(RefusalLifetime, "operator token lifetime %s is outside (0, %s]", c.ExpiresAt.Sub(c.IssuedAt), MaxTTL)
	case c.ID == "" || len(c.ID) > 128:
		return nil, unauthenticated(RefusalMalformed, "operator token jti is missing or too long")
	case c.Subject == "":
		return nil, unauthenticated(RefusalMalformed, "operator token has no sub")
	}

	if c.Procedure != req.Procedure {
		return nil, permissionDenied(RefusalProcedure, "operator token is for %s, not %s", c.Procedure, req.Procedure)
	}
	if subtle.ConstantTimeCompare([]byte(c.RequestSHA256), []byte(BodyHash(req.Body))) != 1 {
		return nil, permissionDenied(RefusalBodyHash, "request body is not the one the operator token was minted for")
	}
	if c.DryRun != req.DryRun {
		return nil, permissionDenied(RefusalDryRun, "the %s header (%t) disagrees with the operator token (dry run %t)", DryRunHeader, req.DryRun, c.DryRun)
	}
	if v.release != "" && c.Release != "" && c.Release != v.release {
		return nil, failedPrecondition(RefusalReleaseSkew, "operator token was minted for release %s; this pod runs %s", c.Release, v.release)
	}
	if v.localJTI && (v.instance == "" || c.Instance == "") {
		return nil, permissionDenied(RefusalInstance, "the default replay store requires a token bound to this instance")
	}
	if v.instance != "" && c.Instance != "" && c.Instance != v.instance {
		return nil, permissionDenied(RefusalInstance, "operator token was minted for pod %s, not %s", c.Instance, v.instance)
	}

	fresh, err := v.jti.Use(ctx, c.ID, c.ExpiresAt.Add(v.leeway))
	switch {
	case errors.Is(err, ErrJTIStoreFull):
		return nil, unavailable(RefusalReplayCacheFull, "%v", err)
	case err != nil:
		return nil, unavailable(RefusalReplayCacheFull, "record the operator token id: %v", err)
	case !fresh:
		return nil, unauthenticated(RefusalReplay, "operator token was already used")
	}
	return operatorOf(c), nil
}

// checkHeader refuses a token by its protected header before any key is
// looked up: the explicit type (RFC 8725 §3.11), the algorithm and a kid.
func checkHeader(token string) error {
	head, _, ok := strings.Cut(token, ".")
	if !ok {
		return unauthenticated(RefusalMalformed, "operator token is not a compact JWS")
	}
	raw, err := base64.RawURLEncoding.DecodeString(head)
	if err != nil {
		return unauthenticated(RefusalMalformed, "operator token header is not base64url")
	}
	var h struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return unauthenticated(RefusalMalformed, "operator token header is not JSON")
	}
	switch {
	case !strings.EqualFold(h.Typ, TokenType):
		return unauthenticated(RefusalType, "token typ %q is not %s", h.Typ, TokenType)
	case h.Alg != Algorithm:
		return unauthenticated(RefusalAlgorithm, "token alg %q is not %s", h.Alg, Algorithm)
	case h.Kid == "":
		return unauthenticated(RefusalUnknownKey, "operator token names no kid")
	}
	return nil
}

// parseRefusal maps a jwt parse failure to its reason.
func parseRefusal(err error) error {
	switch {
	case errors.Is(err, auth.ErrJWKSSnapshotUnusable):
		return unavailable(RefusalKeysUnavailable, "admin keys stale: %v", err)
	case errors.Is(err, jwt.ErrTokenMalformed):
		return unauthenticated(RefusalMalformed, "operator token is malformed: %v", err)
	case errors.Is(err, jwt.ErrTokenUnverifiable):
		return unauthenticated(RefusalUnknownKey, "operator token key is not delivered to this env: %v", err)
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return unauthenticated(RefusalSignature, "operator token signature is invalid")
	case errors.Is(err, jwt.ErrTokenExpired):
		return unauthenticated(RefusalExpired, "operator token expired")
	case errors.Is(err, jwt.ErrTokenNotValidYet), errors.Is(err, jwt.ErrTokenUsedBeforeIssued):
		return unauthenticated(RefusalNotYetValid, "operator token is not valid yet (check the clocks): %v", err)
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return unauthenticated(RefusalIssuer, "operator token issuer is not this env's")
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return unauthenticated(RefusalAudience, "operator token audience is not this env")
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return unauthenticated(RefusalLifetime, "operator token is missing a required claim: %v", err)
	}
	return unauthenticated(RefusalMalformed, "operator token is invalid: %v", err)
}

func operatorOf(c Claims) *Operator {
	op := &Operator{
		Subject:        c.Subject,
		Email:          c.Operator.Email,
		Name:           c.Operator.Name,
		Roles:          c.Operator.Roles,
		Via:            c.Operator.Via,
		RunID:          c.Operator.RunID,
		BatchID:        c.Operator.BatchID,
		Procedure:      c.Procedure,
		Reason:         c.Reason,
		ApprovalID:     c.ApprovalID,
		IdempotencyKey: c.IdempotencyKey,
		DryRun:         c.DryRun,
		Release:        c.Release,
		Instance:       c.Instance,
		TokenID:        c.ID,
		ExpiresAt:      c.ExpiresAt,
	}
	if c.Actor != "" {
		op.Subject = c.Actor
		op.ImpersonatedUserID = c.Subject
	}
	return op
}
