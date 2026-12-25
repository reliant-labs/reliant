// Package ghdelegated authenticates the `github` integration with a token
// DELEGATED by control-plane, the GitHub token authority, instead of one
// reliant stores.
//
// There is ONE GitHub App, control-plane's. In hosted mode (a control plane is
// configured) each user's GitHub App user token lives in control-plane's
// git_credentials, and control-plane renews it. reliant never stores it: at
// call time the worker resolves the RUN OWNER (from the run record, never from
// anything the workflow supplies), asks control-plane for that user's current
// token, applies it as a bearer to exactly one host, and scrubs it from
// everything the call returns.
//
// The `github` manifest declares `delegated: { broker: controlplane-github }`
// first among its auth methods. The worker registers the broker (New) under
// BrokerID with connauth.Brokers when a control plane is configured (hosted);
// the credential source asks it whenever the run owner has no saved GitHub
// connection. Self-hosted registers nothing, and the manifest's oauth2 method
// (RELIANT_OAUTH_GITHUB_CLIENT_ID/SECRET) or a pasted token is used instead.
//
//forge:not-a-component: a plug-in, not a Deps value: internal/integrations/credwire registers it as a delegated broker in connauth's registry, only on hosted deployments
package ghdelegated

import (
	"context"
	"log/slog"

	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Service is the delegated broker: it turns a run owner into a GitHub
// credential pinned to APIHost. It satisfies connauth.DelegatedBroker, and
// connauth.ActingBroker and connauth.BotConnectionBroker for the App's bot.
type Service interface {
	// ActingCredential returns the credential req.ActingIdentity speaks as.
	// For the App's bot it mints an installation token scoped to the ONE
	// repository req.Params names, after control-plane has checked that the
	// owner can push there. Anything else is refused: the broker has exactly
	// two identities, and an unknown one never falls through to the owner's.
	ActingCredential(ctx context.Context, ownerUserID string, req httpaction.CredentialRequest) (httpaction.Credential, error)

	// Credential fetches the owner's token from control-plane, every call.
	// The token is not cached here: control-plane renews it under a lock and
	// is the one place that knows whether it was revoked, and a GitHub call
	// is already a network round trip.
	Credential(ctx context.Context, ownerUserID string) (httpaction.Credential, error)

	// OwnsBotConnectionID reports whether id is BotConnectionID: the
	// connection an agent node names ({github: controlplane:github-app}) to
	// read and write as the App's bot in a run whose activation acts as it
	// (connauth.BotConnectionBroker). A read through it mints read-only
	// permissions for the one repository the call names.
	OwnsBotConnectionID(id string) bool

	// OwnsConnectionID reports whether id names an org's GitHub App
	// installation (OrgAppConnectionID): the connection a call names to
	// write as the org's bot.
	OwnsConnectionID(id string) bool

	// OrgActingCredential mints the org's bot token for the ONE repository
	// req.Params names, through the installation linked to orgID: control-plane
	// checks the installation is the org's (ErrAppNotLinked otherwise), the
	// owner a live member, and the owner's own push access, exactly as for
	// ActingCredential. The caller has checked the owner is a live member of
	// orgID and that req.ConnectionID is one OwnsConnectionID accepts.
	OrgActingCredential(ctx context.Context, ownerUserID, orgID string, req httpaction.CredentialRequest) (httpaction.Credential, error)
}

// TokenSource is what the broker needs from control-plane.
// gitcredentialclient's client satisfies it.
type TokenSource interface {
	UserAccessToken(ctx context.Context, externalUserID, provider string) (gitcredentialclient.Token, error)
}

// InstallationSource is what the broker needs from control-plane to act as the
// App's bot. gitcredentialclient's client satisfies it.
type InstallationSource interface {
	MintInstallationToken(ctx context.Context, req gitcredentialclient.InstallationRequest) (gitcredentialclient.InstallationToken, error)
}

// Deps are the broker's collaborators.
type Deps struct {
	// Tokens fetches the owner's current GitHub App user token.
	Tokens TokenSource
	// Installations mints the App's installation tokens. nil makes the broker
	// owner-only: asked to act as the bot, it fails the write with a
	// precondition error rather than answer with the owner's credential.
	Installations InstallationSource
	// Logger receives transient control-plane failures. nil discards them.
	Logger *slog.Logger
}
