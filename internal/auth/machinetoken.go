package auth

import (
	"context"
	"errors"
	"fmt"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/authz"
)

// Machine credentials are `rlat_` access tokens (forge/pkg/accesstoken),
// resolved by the deployment's token authority. internal/auth knows only the
// narrow shapes below, declared here where they are consumed; the authority
// (internal/tokenauthority) satisfies them.

// IsAccessTokenFormat reports whether a bearer has the exact shape of an
// `rlat_` access token (forge/pkg/accesstoken.HasFormat). It is the ONE
// machine-credential recognizer; no other token family is accepted.
func IsAccessTokenFormat(token string) bool { return fat.HasFormat(token) }

// AccessTokenIntrospector resolves a presented access token to its principal,
// or an error for one that is not live. Transport failures must be reported as
// errors that are NOT credential rejections (see IsCredentialRejection), so a
// control-plane outage is never told to a caller as "your token is bad".
type AccessTokenIntrospector interface {
	Introspect(ctx context.Context, token string) (*fat.Principal, error)
}

// AccessTokenAccount is a live access token's principal and the email of the
// account it acts as.
type AccessTokenAccount struct {
	Principal *fat.Principal
	// Email is the acting user's email as the authority knows it at that
	// moment, or "" when it names none — self-hosted, an older control plane,
	// a token acting as no user. An empty email is never a reason to refuse
	// the token.
	Email string
	// MachineOrgID is the organization of the machine a daemon-bound token
	// is bound to (control-plane's daemons.org_id), as the authority names it
	// at introspection, or "" when it names none: an unbound token, a machine
	// with no recorded org, a self-hosted authority, or an older control
	// plane. It is the machine's org, which need not be the token's own
	// (Principal.OrgID): a machine's credential is minted in its owner's
	// primary org. An empty one is never a reason to refuse the token.
	MachineOrgID string
	// ServiceAccount reports that the token acts as a service-account user:
	// an org's app principal with no login (dev-docs/design/reliant-engine.md
	// §4.1, D2), named by control-plane's IntrospectResponse.service_account.
	// false for a person's token, from a self-hosted authority (it has no
	// service accounts) and from a control plane that predates the field,
	// which cannot have minted a service-account key. A service account
	// reaches only the procedures the API allowlists for it
	// (interceptors.serviceAccountProcedures).
	ServiceAccount bool
}

// AccessTokenAccountIntrospector resolves a presented access token like
// AccessTokenIntrospector, and also names the account's email.
//
// The daemon gateway resolves daemon credentials through it so a daemon can
// tell the person running it which account it connected as. That email goes
// only back to the credential's own holder.
type AccessTokenAccountIntrospector interface {
	IntrospectAccount(ctx context.Context, token string) (AccessTokenAccount, error)
}

// machineTokenKey marks a request authenticated by an access token rather than
// an interactive session.
type machineTokenKey struct{}

// WithMachineToken records that ctx is authenticated by the access token p.
//
// The token's org binds every authz decision on ctx to that org
// (authz.WithCredentialOrg): a credential of one org never reaches another's
// resources, whichever path decides.
func WithMachineToken(ctx context.Context, p *fat.Principal) context.Context {
	ctx = context.WithValue(ctx, machineTokenKey{}, p)
	if p != nil {
		ctx = authz.WithCredentialOrg(ctx, p.OrgID)
	}
	return ctx
}

// MachineTokenFromContext returns the access-token principal authenticating
// ctx, or (nil, false) for an interactive session. Surfaces that must refuse a
// machine credential (minting tokens) check this.
//
//forge:resolves-caller
func MachineTokenFromContext(ctx context.Context) (*fat.Principal, bool) {
	p, ok := ctx.Value(machineTokenKey{}).(*fat.Principal)
	return p, ok && p != nil
}

// serviceAccountKey marks a request authenticated by a service account's
// access token.
type serviceAccountKey struct{}

// withServiceAccount records that ctx's access token acts as a service
// account. Only Verified.Bind sets it, beside WithMachineToken, so no other
// credential carries it.
func withServiceAccount(ctx context.Context) context.Context {
	return context.WithValue(ctx, serviceAccountKey{}, true)
}

// IsServiceAccount reports whether ctx is authenticated by an access token
// acting as a service account (AccessTokenAccount.ServiceAccount): an org's
// app principal, never a person (dev-docs/design/reliant-engine.md §4.1, D2).
// It is false for every other credential: a person's access token, a
// session, the shared key, an OAuth client and an unauthenticated context.
func IsServiceAccount(ctx context.Context) bool {
	sa, _ := ctx.Value(serviceAccountKey{}).(bool)
	return sa
}

// ErrAccessTokenNotAPI reports an access token that is live but does not
// carry reliant:api (or a runs/triggers slice of it) — a daemon credential, an LLM key or a connector
// credential presented to the API. A credential rejection: the caller must use
// a different token, not retry.
var ErrAccessTokenNotAPI = fmt.Errorf("%w: access token does not grant reliant:api", ErrInvalidToken)

// ClaimsForAPIToken authenticates an `rlat_` presented to reliant's API. It
// must be live, hold reliant:api, and act as a user; the claims it yields are
// that user's, exactly as their session would produce.
//
// An inactive token is ErrInvalidToken (a credential rejection); an
// introspection failure is returned as-is (NOT a rejection — the auth layer
// reports it as Unavailable).
//
// This is the strict form, for surfaces with no per-procedure scope policy.
// A narrow runs/triggers token is refused here; the Connect interceptor uses
// ClaimsForAccessToken and enforces the scope per rpc.
func ClaimsForAPIToken(ctx context.Context, introspector AccessTokenIntrospector, token string) (*JWTClaims, *fat.Principal, error) {
	claims, p, err := ClaimsForAccessToken(ctx, introspector, token)
	if err != nil {
		return nil, nil, err
	}
	if !p.Scopes.Has(fat.ScopeReliantAPI) {
		return nil, nil, ErrAccessTokenNotAPI
	}
	return claims, p, nil
}

// ClaimsForAccessToken authenticates an `rlat_` that may be narrow: it must be
// live, act as a user, and hold reliant:api or one of the runs and triggers
// scopes (fat.RunsAndTriggersScopes, fat.InboxScopes). Which rpcs the token may reach is the
// caller's job (interceptors.RequireProcedureScope); this only admits it.
//
// The claims' ServiceAccount is the authority's word on whether the token
// acts as a service account, read when introspector also names the account
// (AccessTokenAccountIntrospector, which every production introspector is).
func ClaimsForAccessToken(ctx context.Context, introspector AccessTokenIntrospector, token string) (*JWTClaims, *fat.Principal, error) {
	account, err := introspectAccount(ctx, introspector, token)
	if err != nil {
		if errors.Is(err, ErrAccessTokenInactive) {
			return nil, nil, fmt.Errorf("%w: access token is not live", ErrInvalidToken)
		}
		return nil, nil, err
	}
	p := account.Principal
	if p == nil || p.ActingUserID == "" || !holdsAPIScope(p.Scopes) {
		return nil, nil, ErrAccessTokenNotAPI
	}
	return &JWTClaims{Sub: p.ActingUserID, Role: "authenticated", Credential: CredentialAccessToken,
		ServiceAccount: account.ServiceAccount}, p, nil
}

// introspectAccount is introspector's account for token: IntrospectAccount
// when it has one, else Introspect's principal alone, which names no
// service account (a test fake, or an authority with none).
func introspectAccount(ctx context.Context, introspector AccessTokenIntrospector, token string) (AccessTokenAccount, error) {
	if ai, ok := introspector.(AccessTokenAccountIntrospector); ok {
		return ai.IntrospectAccount(ctx, token)
	}
	p, err := introspector.Introspect(ctx, token)
	return AccessTokenAccount{Principal: p}, err
}

// holdsAPIScope reports whether scopes grant reliant:api or a slice of it.
func holdsAPIScope(scopes fat.Set) bool {
	if scopes.Has(fat.ScopeReliantAPI) {
		return true
	}
	for _, s := range fat.RunsAndTriggersScopes {
		if scopes.Has(s) {
			return true
		}
	}
	for _, s := range fat.InboxScopes {
		if scopes.Has(s) {
			return true
		}
	}
	return false
}

// ErrAccessTokenInactive is the sentinel an introspector wraps for a token
// that is unknown, revoked, expired or malformed. accesstokenclient.ErrInactive
// wraps it, so both stores are recognized here without auth importing them.
var ErrAccessTokenInactive = errors.New("access token is not live")
