package adminaction

// Operator tokens (this file and its siblings; doc.go is the package's one
// doc comment): single-use, short-lived credentials that let an operator of
// a deployment (a person in the Forge console, a CLI user, a workflow) run
// ONE admin rpc, with ONE request body, against ONE env's app.
//
// The control plane decides who may act (env grant, role, reason, approval)
// and mints the token; the app verifies it and runs the handler. Nothing in
// the app trusts the caller's word: everything the control plane decided is
// either bound into the token or re-checked here.
//
// # The token
//
// A JWS compact token, alg ES256, header typ "forge-operator+jwt" (RFC 8725
// explicit typing: the verifier refuses every other typ, so no other JWT can
// be confused for one) and kid "<env_id>.<generation>.<version>". Its claims
// ([Claims]):
//
//	iss    the control plane's admin-actions issuer       == VerifierConfig.Issuer
//	aud    "forge-admin:<env_id>" (AudienceFor)            == VerifierConfig.Audience
//	sub    the operator, or the impersonated app user
//	act    {sub: operator}, only when impersonating        proc must allow it, env too
//	opr    {email, name, roles, via, run_id, batch_id}
//	proc   "/pkg.Service/Method"                           == the request path
//	req    base64url(sha256(raw HTTP body)) (BodyHash)     == the bytes received
//	rel    release id                                     == VerifierConfig.Release when both set
//	inst   target pod                                     required + matching with default JTI store; otherwise match when both set
//	rsn, apr, idk   reason, approval id, idempotency key   exposed to the handler
//	dry    a dry run                                      == the Forge-Admin-Dry-Run header
//	jti, iat, nbf, exp   exp − iat ≤ 60s, 30s skew        jti single use (JTIStore)
//
// The body is bound by the hash of the exact bytes on the wire, not of a
// re-encoded message: no canonicalisation, no descriptors in the control
// plane, any language can verify it, and a reordered field or added space
// fails the hash.
//
// # Minting (the control plane)
//
// [Mint] takes a [Signer], so the private key can live in OpenBao transit,
// a KMS or a local file; [NewKeySigner] wraps an in-process P-256 key.
// A Signer returns an ASN.1 DER ECDSA signature (what transit, KMSes and
// crypto/ecdsa.SignASN1 produce); Mint converts it to JOSE r‖s. Mint refuses
// a token without a procedure, a body hash or an audience, or one living
// longer than [MaxTTL], so no wildcard or long-lived operator token can
// exist. [KeySet] and [NewJWK] build the JWKS snapshot document the app
// verifies against.
//
// # Verifying (the app)
//
// [NewVerifier] checks tokens against a JWKS snapshot delivered out of band
// (forge/pkg/auth.SnapshotKeys): no live issuer, and it never refuses to
// start. Absent or stale keys (older than 7 days by default) make every
// call fail Unavailable, so a control plane that stops refreshing them
// disables admin access on its own.
//
// An app mounts two pieces, in this order:
//
//  1. [NewGuard], an http.Handler in front of the admin routes. It answers
//     404 for any path not in the admin [Table], requires a POST of
//     uncompressed application/json no larger than MaxBodyBytes, verifies
//     the bearer token against the request path and the sha256 of the body,
//     restores the body and puts the [Operator] on the request context.
//  2. [NewInterceptor], the connect-go v2 auth slot of the admin chain. It
//     refuses any call the guard did not admit, re-checks the procedure,
//     enforces the table's per-procedure policy (impersonation, dry run,
//     roles), installs the impersonated user's claims when both the rpc and
//     the env allow impersonation, and redacts responses ([Redact]).
//
// Handlers read the operator with authn.GetOperator (re-exported as the
// project's middleware.GetOperator). authn.GetUser returns no user on an
// operator call unless it impersonates one; then it returns the user's
// claims with Claims.ImpersonatedBy set. [IsDryRun] reports a dry run.
//
// Every refusal carries a stable reason (the Refusal* constants) as
// svcerr.ReasonOf / the x-forge-error-reason header, and the handler never
// runs.

import (
	"crypto/sha256"
	"encoding/base64"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// TokenType is the JOSE typ header every operator token carries.
	TokenType = "forge-operator+jwt"
	// Algorithm is the only signing algorithm an operator token may use.
	Algorithm = "ES256"
	// MaxTTL bounds an operator token's lifetime, exp − iat.
	MaxTTL = 60 * time.Second
	// DefaultLeeway is the clock skew a verifier allows on exp, nbf and iat.
	DefaultLeeway = 30 * time.Second
	// MaxLeeway is the most clock skew a verifier may be configured with.
	MaxLeeway = 60 * time.Second
	// MaxReasonLen bounds the reason claim, in characters.
	MaxReasonLen = 512
	// AudiencePrefix starts every operator token's audience.
	AudiencePrefix = "forge-admin:"
	// DryRunHeader is the request header asking for a dry run ("1"). It must
	// agree with the token's dry claim.
	DryRunHeader = "Forge-Admin-Dry-Run"
)

// AudienceFor is the audience of operator tokens for env envID:
// "forge-admin:<env_id>". A token minted for one env is refused by every
// other env's app.
func AudienceFor(envID string) string { return AudiencePrefix + envID }

// BodyHash is the req claim for body: the unpadded base64url SHA-256 of the
// exact bytes sent as the HTTP request body.
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Claims are an operator token's claims. [Mint] signs them; [Verifier.Verify]
// returns the [Operator] they describe.
type Claims struct {
	// Issuer is the control plane's admin-actions issuer (iss).
	Issuer string
	// Audience is AudienceFor(env) (aud).
	Audience string
	// Subject is the operator, or, when Actor is set, the app user the call
	// runs as (sub).
	Subject string
	// Actor, when set, is the operator impersonating Subject (RFC 8693 act.sub).
	Actor string
	// Operator describes the operator (opr).
	Operator OperatorInfo

	// Procedure is the one rpc the token authorizes, "/pkg.Service/Method" (proc).
	Procedure string
	// RequestSHA256 is BodyHash of the request body (req).
	RequestSHA256 string
	// Release is the release the action's manifest came from (rel).
	Release string
	// Instance is the pod the token is for (inst); empty when the caller
	// cannot know it (the CLI's port-forward path). Empty requires the
	// verifier to have an explicitly configured JTI store.
	Instance string
	// Reason, ApprovalID and IdempotencyKey are exposed to the handler
	// (rsn, apr, idk).
	Reason         string
	ApprovalID     string
	IdempotencyKey string
	// DryRun is true for a dry run (dry).
	DryRun bool

	// ID is the single-use token id (jti); Mint draws 128 random bits when
	// it is empty.
	ID string
	// IssuedAt, NotBefore and ExpiresAt are iat, nbf and exp. Mint sets
	// IssuedAt to now and ExpiresAt to IssuedAt + MaxTTL when they are zero.
	IssuedAt  time.Time
	NotBefore time.Time
	ExpiresAt time.Time
}

// OperatorInfo is the opr claim: who the operator is, as the control plane
// resolved them.
type OperatorInfo struct {
	Email   string   `json:"email,omitempty"`
	Name    string   `json:"name,omitempty"`
	Roles   []string `json:"roles,omitempty"`
	Via     string   `json:"via,omitempty"`
	RunID   string   `json:"run_id,omitempty"`
	BatchID string   `json:"batch_id,omitempty"`
}

// actor is the RFC 8693 act claim.
type actor struct {
	Subject string `json:"sub"`
}

// wireClaims is the JSON payload. aud is a single string, never an array.
type wireClaims struct {
	Issuer         string           `json:"iss"`
	Audience       string           `json:"aud"`
	Subject        string           `json:"sub"`
	Actor          *actor           `json:"act,omitempty"`
	Operator       OperatorInfo     `json:"opr"`
	Procedure      string           `json:"proc"`
	RequestSHA256  string           `json:"req"`
	Release        string           `json:"rel,omitempty"`
	Instance       string           `json:"inst,omitempty"`
	Reason         string           `json:"rsn,omitempty"`
	ApprovalID     string           `json:"apr,omitempty"`
	IdempotencyKey string           `json:"idk,omitempty"`
	DryRun         bool             `json:"dry,omitempty"`
	ID             string           `json:"jti"`
	IssuedAt       *jwt.NumericDate `json:"iat"`
	NotBefore      *jwt.NumericDate `json:"nbf,omitempty"`
	ExpiresAt      *jwt.NumericDate `json:"exp"`
}

func (c Claims) wire() wireClaims {
	w := wireClaims{
		Issuer:         c.Issuer,
		Audience:       c.Audience,
		Subject:        c.Subject,
		Operator:       c.Operator,
		Procedure:      c.Procedure,
		RequestSHA256:  c.RequestSHA256,
		Release:        c.Release,
		Instance:       c.Instance,
		Reason:         c.Reason,
		ApprovalID:     c.ApprovalID,
		IdempotencyKey: c.IdempotencyKey,
		DryRun:         c.DryRun,
		ID:             c.ID,
		IssuedAt:       jwt.NewNumericDate(c.IssuedAt),
		ExpiresAt:      jwt.NewNumericDate(c.ExpiresAt),
	}
	if c.Actor != "" {
		w.Actor = &actor{Subject: c.Actor}
	}
	if !c.NotBefore.IsZero() {
		w.NotBefore = jwt.NewNumericDate(c.NotBefore)
	}
	return w
}

func (w *wireClaims) claims() Claims {
	c := Claims{
		Issuer:         w.Issuer,
		Audience:       w.Audience,
		Subject:        w.Subject,
		Operator:       w.Operator,
		Procedure:      w.Procedure,
		RequestSHA256:  w.RequestSHA256,
		Release:        w.Release,
		Instance:       w.Instance,
		Reason:         w.Reason,
		ApprovalID:     w.ApprovalID,
		IdempotencyKey: w.IdempotencyKey,
		DryRun:         w.DryRun,
		ID:             w.ID,
	}
	if w.Actor != nil {
		c.Actor = w.Actor.Subject
	}
	if w.IssuedAt != nil {
		c.IssuedAt = w.IssuedAt.Time
	}
	if w.NotBefore != nil {
		c.NotBefore = w.NotBefore.Time
	}
	if w.ExpiresAt != nil {
		c.ExpiresAt = w.ExpiresAt.Time
	}
	return c
}

// jwt.Claims, so the parser runs its own exp/nbf/iat/iss/aud checks.

func (w *wireClaims) GetExpirationTime() (*jwt.NumericDate, error) { return w.ExpiresAt, nil }
func (w *wireClaims) GetIssuedAt() (*jwt.NumericDate, error)       { return w.IssuedAt, nil }
func (w *wireClaims) GetNotBefore() (*jwt.NumericDate, error)      { return w.NotBefore, nil }
func (w *wireClaims) GetIssuer() (string, error)                   { return w.Issuer, nil }
func (w *wireClaims) GetSubject() (string, error)                  { return w.Subject, nil }
func (w *wireClaims) GetAudience() (jwt.ClaimStrings, error) {
	if w.Audience == "" {
		return nil, nil
	}
	return jwt.ClaimStrings{w.Audience}, nil
}
