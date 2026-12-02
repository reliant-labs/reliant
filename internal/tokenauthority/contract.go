// Package tokenauthority is reliant's view of the ONE machine-credential
// system (`rlat_`, forge/pkg/accesstoken). Reliant's handlers, interceptors
// and gateway never mint, hash or store a token themselves; they ask the
// deployment's Authority.
//
// ONE SYSTEM, TWO STORES, EXACTLY ONE CHOSEN:
//
//   - HOSTED — a control-plane is configured (RELIANT_CONTROL_PLANE_URL and
//     INTERNAL_SERVICE_SECRET). The Authority is control-plane's
//     AccessTokenInternalService (the accesstokenclient adapter);
//     controlplane.access_tokens is the one table.
//   - SELF-HOSTED — no control-plane. The Authority is LocalStore over
//     reliant's own access_tokens table, built on the same forge primitive.
//
// The choice is made once, at construction (New), from Deps. There is NO
// runtime fallback: a configured control-plane that is unreachable fails
// every token operation loudly. Falling back to the local store would split
// one user's tokens across two tables and silently authenticate against the
// wrong one — the two-families failure this system exists to end.
//
// Authority is a strategy contract with three implementations — the
// control-plane adapter, LocalStore, and Memory (the in-process store the
// rest of reliant's tests use in its place; TestAuthorityConformance keeps it
// honest against LocalStore). Consumers depend on Authority, never on a store.
//
// Reliant's retired credential families (per-daemon/API PATs in daemon_pats,
// hashed connector credentials in connector_grants) are gone. The only token
// shape anything here accepts is forge/pkg/accesstoken's.
//
// Built by hand, by internal/app's NewTokenAuthority provider (providers.go):
// never a node compose.go constructs from Deps.
//
//forge:provided
package tokenauthority

import (
	"context"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
)

// Shared request/response shapes, identical for every store.
type (
	MintRequest           = accesstokenclient.MintRequest
	Minted                = accesstokenclient.Minted
	TokenInfo             = accesstokenclient.TokenInfo
	EndUserSessionRequest = accesstokenclient.EndUserSessionRequest
	EndUserSession        = accesstokenclient.EndUserSession
)

// Authority mints, lists, revokes and validates access tokens. user ids are
// reliant's user id (the IdP subject) in both modes.
//
// forge:contract
type Authority interface {
	Introspect(ctx context.Context, token string) (*fat.Principal, error)
	// IntrospectAccount is Introspect plus the email of the account the token
	// acts as, when the store knows one: control-plane does; the self-hosted
	// stores keep no user records and name none.
	IntrospectAccount(ctx context.Context, token string) (auth.AccessTokenAccount, error)
	MintForUser(ctx context.Context, req MintRequest) (Minted, error)
	ListForUser(ctx context.Context, userID string, scope fat.Scope) ([]TokenInfo, error)
	RevokeForUser(ctx context.Context, userID, tokenID string) error
	// UpdateForUser changes one of the user's tokens' name and/or scopes
	// WITHOUT reissuing the secret, so a live daemon keeps working with its
	// new authority instead of having to re-register through a browser login
	// it may have no way to perform. A nil name or nil scopes leaves that
	// half alone.
	UpdateForUser(ctx context.Context, userID, tokenID string, name *string, scopes fat.Set) (TokenInfo, error)
	RevokeResource(ctx context.Context, resource fat.Resource) (int64, error)
	RevokeEphemeral(ctx context.Context, userID string) (int64, error)
	// ExchangeEndUserSessionToken mints a Reliant Engine end-user session
	// token (dev-docs/design/reliant-engine.md §4.2, D3) from the live
	// service-account key req.SubjectTokenID: bound to req.EndUserID, in the
	// key's org, for at most an hour, with a subset of
	// accesstokenclient.EndUserSessionScopes. Only an unbound
	// service-account key may mint; a session token never mints. Revoking
	// or expiring the key ends its session tokens. The caller has already
	// checked the end user exists in req.OrgID. The self-hosted store has no
	// service accounts and refuses it (FailedPrecondition), as does a control
	// plane that predates it.
	ExchangeEndUserSessionToken(ctx context.Context, req EndUserSessionRequest) (EndUserSession, error)
	// RevokeEndUserTokens revokes every live session token bound to
	// endUserID in orgID, and reports how many. Idempotent.
	RevokeEndUserTokens(ctx context.Context, orgID, endUserID string) (int64, error)
}

// Deps selects and builds the deployment's Authority.
type Deps struct {
	// ControlPlane is the deployment's control plane. A url
	// (RELIANT_CONTROL_PLANE_URL) selects the hosted Authority, and then its
	// internal_service_secret (INTERNAL_SERVICE_SECRET), which signs the
	// internal-service bearer, is required: a URL without it is a
	// misconfiguration, never a reason to fall back to the local store. Nil
	// is self-hosted.
	ControlPlane *configv1.ControlPlaneConfig
	// DB is the ORM client over reliant's database, for the self-hosted
	// store (its statements are internal/store's).
	DB orm.Context
}

// Mode names which store an Authority is.
type Mode string

const (
	ModeControlPlane Mode = "control-plane"
	ModeLocal        Mode = "local"
)

var (
	_ Authority = (accesstokenclient.Service)(nil)
	_ Authority = (*accesstokenclient.Client)(nil)
	_ Authority = (*LocalStore)(nil)
	_ Authority = (*Memory)(nil)
)
