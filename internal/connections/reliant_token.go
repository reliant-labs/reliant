// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A connection whose credential is a Reliant access token (an api_key method
// that declares reliant_token: Reliant Cloud's vuln:read token) can be made
// with nothing pasted. Reliant mints the token, acting as the person making
// the connection, with exactly the manifest's scopes; seals it as the
// connection's api_key, exactly as a pasted one, so nothing that reads a
// connection can tell the two apart; and revokes it when the connection is
// deleted.
//
// The token is the person's own, named after the connection, so Settings >
// Access tokens lists it and can revoke it too. Its id is recorded on the
// connection (minted_token_id), never its value, which only the vault holds.

// maxEnvironmentIDLen bounds CreateReliantTokenParams.EnvironmentID: an id,
// never a document.
const maxEnvironmentIDLen = 256

// WithTokenMinter lets the service mint the access tokens of connections
// whose api_key method declares reliant_token, and revoke them when those
// connections are deleted. Wired only where minted tokens are ones the
// manifests' fixed origin (Reliant Cloud) accepts: a deployment with a
// control plane.
func (s *Service) WithTokenMinter(m TokenMinter) *Service {
	s.minter = m
	return s
}

// reliantTokenScopes is the scopes prov's api_key method has Reliant mint,
// or nil when it declares no reliant_token.
func reliantTokenScopes(prov *Provider) []string {
	m, ok := prov.Method(MethodAPIKey)
	if !ok {
		return nil
	}
	return m.GetApiKey().GetReliantToken().GetScopes()
}

// CreateReliantTokenParams is a connection whose credential Reliant mints.
type CreateReliantTokenParams struct {
	// UserID is the person making it, whom the token acts as. The caller
	// has checked that a person, not a credential an agent can hold, asked.
	UserID        string
	IntegrationID string
	Name          string
	// EnvironmentID, when set, binds the token to that one environment.
	EnvironmentID string
}

// CreateReliantToken mints an access token acting as p.UserID, in their
// default organization, with exactly the scopes the integration's manifest
// declares (api_key.reliant_token), and saves it as a new api_key connection
// of theirs. The token is named "<integration> connection: <name>". If the
// connection cannot be saved, the token is revoked again.
func (s *Service) CreateReliantToken(ctx context.Context, p CreateReliantTokenParams) (*core.Connection, error) {
	prov, ok := s.providers.Get(p.IntegrationID)
	if !ok {
		return nil, newError(CodeInvalidArgument, "unknown integration %q", p.IntegrationID)
	}
	declared := reliantTokenScopes(prov)
	if len(declared) == 0 {
		return nil, newError(CodeInvalidArgument, "%s does not take a Reliant access token", prov.DisplayName)
	}
	if s.minter == nil {
		return nil, newError(CodeFailedPrecondition,
			"this deployment cannot create a Reliant access token for %s; create one in Settings > Access tokens and paste it instead", prov.DisplayName)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return nil, newError(CodeInvalidArgument, "name is required and at most %d characters", maxNameLen)
	}
	scopes := make([]fat.Scope, 0, len(declared))
	for _, raw := range declared {
		scope, ok := fat.ParseScope(raw)
		if !ok {
			// Validated at catalog load; a defect, not a request error.
			return nil, &Error{Code: CodeInternal, Message: "the integration declares an unknown access-token scope"}
		}
		scopes = append(scopes, scope)
	}
	req := accesstokenclient.MintRequest{
		UserID: p.UserID,
		Name:   prov.DisplayName + " connection: " + name,
		Scopes: scopes,
	}
	if env := strings.TrimSpace(p.EnvironmentID); env != "" {
		if len(env) > maxEnvironmentIDLen || strings.ContainsAny(env, "\x00\r\n") {
			return nil, newError(CodeInvalidArgument, "environment_id is not an environment id")
		}
		req.Resource = &fat.Resource{Kind: fat.ResourceEnvironment, ID: env}
	}

	minted, err := s.minter.MintForUser(ctx, req)
	if err != nil {
		return nil, mintError(prov.DisplayName, err)
	}
	// The authority clips a mint to what the person holds. A token missing
	// a scope the integration needs would connect and then fail at every
	// use, so it is refused here, naming what is missing.
	if missing := missingScopes(declared, minted.Scopes); len(missing) > 0 {
		s.revokeMinted(ctx, p.UserID, minted.TokenID)
		return nil, newError(CodePermissionDenied,
			"your organization permissions do not include %s, which %s needs; ask an organization admin to grant it",
			strings.Join(missing, ", "), prov.DisplayName)
	}

	tokenID := minted.TokenID
	conn, err := s.createAPIKey(ctx, CreateAPIKeyParams{
		UserID: p.UserID, IntegrationID: p.IntegrationID, Name: name,
		Kind: APIKeyKindAPIKey, Fields: map[string]string{"api_key": minted.Plaintext},
	}, &tokenID)
	if err != nil {
		s.revokeMinted(ctx, p.UserID, tokenID)
		return nil, err
	}
	return conn, nil
}

// missingScopes is every scope of want that got does not carry. A store that
// reports no scopes (an older control plane) is trusted with what it was
// asked for: the refusal it would have made is a mint error.
func missingScopes(want, got []string) []string {
	if len(got) == 0 {
		return nil
	}
	var missing []string
	for _, w := range want {
		if !slices.Contains(got, w) {
			missing = append(missing, w)
		}
	}
	return missing
}

// mintError is a refused or failed mint as the person making the connection
// reads it. The authority's refusals (no such permission, an environment the
// person cannot reach) are theirs to act on; anything else is an outage.
func mintError(integration string, err error) error {
	var rpc *accesstokenclient.RPCError
	if errors.As(err, &rpc) {
		msg := "Reliant could not create an access token for " + integration
		if rpc.Message != "" {
			msg += ": " + rpc.Message
		}
		switch rpc.Code {
		case "permission_denied":
			return &Error{Code: CodePermissionDenied, Message: msg, Err: err}
		case "invalid_argument":
			return &Error{Code: CodeInvalidArgument, Message: msg, Err: err}
		case "failed_precondition", "not_found":
			return &Error{Code: CodeFailedPrecondition, Message: msg, Err: err}
		case "unavailable", "deadline_exceeded":
			return &Error{Code: CodeUnavailable, Message: "could not reach Reliant Cloud to create the access token; try again", Err: err}
		}
	}
	if errors.Is(err, fat.ErrInvalidGrant) || errors.Is(err, fat.ErrEscalation) {
		return &Error{Code: CodeInvalidArgument, Message: "Reliant could not create an access token for " + integration + ": " + err.Error(), Err: err}
	}
	return &Error{Code: CodeInternal, Message: "creating the access token", Err: err}
}

// revokeMintedToken revokes the access token Reliant minted to be conn's
// credential, if it did. Best effort, as a provider revoke is: a failure is
// logged and never blocks the delete, and the token stays listed in the
// person's Settings > Access tokens, where they can revoke it.
func (s *Service) revokeMintedToken(ctx context.Context, conn *core.Connection) {
	if conn.MintedTokenID == nil || *conn.MintedTokenID == "" {
		return
	}
	if s.minter == nil {
		logging.WarnContext(ctx, "connections: this deployment cannot revoke the access token minted for a deleted connection; it stays in its owner's access tokens",
			"connection_id", conn.ID, "token_id", *conn.MintedTokenID)
		return
	}
	s.revokeMinted(ctx, conn.UserID, *conn.MintedTokenID)
}

// revokeMinted revokes one of userID's tokens, best effort. It runs even when
// ctx was cancelled (the person closed the page mid-delete): the token must
// not outlive the connection it was minted for.
func (s *Service) revokeMinted(ctx context.Context, userID, tokenID string) {
	if err := s.minter.RevokeForUser(context.WithoutCancel(ctx), userID, tokenID); err != nil {
		logging.WarnContext(ctx, "connections: revoking a connection's minted access token failed; it stays in its owner's access tokens",
			"token_id", tokenID, "error", err)
	}
}
