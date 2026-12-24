// Copyright (c) 2025 Reliant Labs

// Package linearaccess keeps each Linear trigger owner's access snapshot
// fresh: which teams, in which Linear workspaces, the owner's OWN Linear
// connections can see. Linear's app webhook delivers a whole workspace's
// events, so access-gated routing (internal/integrations/webhook) sends an
// event about a team only to triggers whose owner holds a fresh grant for
// (workspace, team) AND whose own connection is to that workspace. This
// snapshot is what keeps one member from receiving another member's
// private-team issues.
//
// forge:outbound-io
//
// A refresh asks Linear, once per active connection, with that connection's
// OAuth token:
//
//	POST /graphql  { organization { id } teams(first: 250, after: $cursor) { ... } }
//
// Linear's `teams` is "all teams whose issues the user can access: public
// teams and private teams the user is a member of" — exactly the routing
// predicate. Each grant is (organization id, team id); the organization id is
// what a Linear connection records as its external account and what the
// webhook reports as an event's account.
//
// The grants replace the owner's whole Linear set, so a refresh covers EVERY
// active Linear connection the owner has, and a listing that cannot be
// completed is an error, never a smaller set. A connection that is dead (it
// needs reconnecting, or Linear rejects its token) contributes nothing while
// the others still count; only when every connection is dead, or there is
// none, is the failure permanent and the grants cleared. A person's Linear id
// differs per workspace, so no subject id is recorded: Linear's uninstall
// names the workspace, and that revokes by account.
//
// The provider-neutral half of a refresh is internal/integrations/accessrefresh;
// this package is its Linear Source. Built by internal/app's NewLinearAccess
// provider (providers_api.go) when the deployment has a Linear OAuth client.
//
//forge:provided
package linearaccess

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

// IntegrationID is the integration whose access this package tracks.
const IntegrationID = "linear"

// Connections lists a user's live personal connections of one integration.
// connectionvault.Service satisfies it.
type Connections interface {
	ListConnections(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
}

// Tokens opens one of the user's connections' current access token,
// renewing it when due. *connections.TokenSource satisfies it.
type Tokens interface {
	Token(ctx context.Context, userID, connectionID string) (vault.Secret, error)
}

// Permanent outcomes: the user has to act (connect, reconnect) before any
// refresh can succeed, so their grants are cleared rather than kept. Each is a
// user error (svcerr.ClassUser): logged at INFO, never an issue.
var (
	// ErrNotConnected is a user with no active Linear connection.
	ErrNotConnected = svcerr.WithClass(errors.New("linearaccess: Linear is not connected"), svcerr.ClassUser)
	// ErrNeedsReconnect is a user every one of whose Linear connections is
	// dead: it needs reconnecting, or Linear rejected its token.
	ErrNeedsReconnect = svcerr.WithClass(errors.New("linearaccess: Linear needs to be reconnected"), svcerr.ClassUser)
)

// IsPermanent reports whether a refresh error means the user must act.
func IsPermanent(err error) bool {
	return errors.Is(err, ErrNotConnected) || errors.Is(err, ErrNeedsReconnect)
}
