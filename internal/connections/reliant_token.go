// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/credentials"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A connection whose credential is a Reliant access token (an api_key method
// that declares reliant_token: Reliant Cloud's vuln:read token) can be made
// with nothing pasted. Reliant mints the token, acting as the person making
// the connection, with exactly the manifest's scopes (its optional scopes too,
// when the person holds them and the binding permits them); seals it as the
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
// connections are deleted.
//
// authority is the PUBLIC origin of the control plane that issues m's tokens
// (RELIANT_AUTHORIZATION_SERVER). A token is accepted there and nowhere else,
// so an integration is minted for only when its manifest's fixed base_url is
// that origin (mintsFor). Anywhere else, a dev or staging control plane while
// reliant_cloud names production's admin API, or an authority that is unset,
// nothing is minted and the token is pasted; m still revokes the tokens it
// minted when their connections are deleted.
func (s *Service) WithTokenMinter(m TokenMinter, authority string) *Service {
	s.minter = m
	s.mintAuthority = ""
	if origin, err := credentials.Normalize(authority); err == nil {
		s.mintAuthority = origin
	}
	return s
}

// mintsFor reports whether prov's api_key can be minted on this deployment:
// it declares reliant_token, a minter is wired, and the minter's authority
// is prov's fixed origin, the only one its credential is ever sent to
// (manifest validation requires a literal base_url for reliant_token).
func (s *Service) mintsFor(prov *Provider) bool {
	if s.minter == nil || s.mintAuthority == "" || len(reliantTokenScopes(prov)) == 0 {
		return false
	}
	origin, err := credentials.Normalize(prov.spec.GetBaseUrl())
	return err == nil && origin == s.mintAuthority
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

// reliantTokenOptionalScopes is the scopes prov's reliant_token asks for
// beyond the required ones: minted when the person holds them, never a
// reason to refuse the connection.
func reliantTokenOptionalScopes(prov *Provider) []string {
	m, ok := prov.Method(MethodAPIKey)
	if !ok {
		return nil
	}
	return m.GetApiKey().GetReliantToken().GetOptionalScopes()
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
// declares (api_key.reliant_token: its scopes, and its optional_scopes the
// person holds), and saves it as a new api_key connection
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
	if !s.mintsFor(prov) {
		return nil, newError(CodeFailedPrecondition,
			"this deployment cannot create a Reliant access token %s accepts; create one in Settings > Access tokens and paste it instead", prov.DisplayName)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return nil, newError(CodeInvalidArgument, "name is required and at most %d characters", maxNameLen)
	}
	req := accesstokenclient.MintRequest{
		UserID: p.UserID,
		Name:   prov.DisplayName + " connection: " + name,
	}
	if env := strings.TrimSpace(p.EnvironmentID); env != "" {
		if len(env) > maxEnvironmentIDLen || strings.ContainsAny(env, "\x00\r\n") {
			return nil, newError(CodeInvalidArgument, "environment_id is not an environment id")
		}
		req.Resource = &fat.Resource{Kind: fat.ResourceEnvironment, ID: env}
	}
	optional := reliantTokenOptionalScopes(prov)
	req.Scopes = make([]fat.Scope, 0, len(declared)+len(optional))
	for i, raw := range append(slices.Clone(declared), optional...) {
		scope, ok := fat.ParseScope(raw)
		if !ok {
			// Validated at catalog load; a defect, not a request error.
			return nil, &Error{Code: CodeInternal, Message: "the integration declares an unknown access-token scope"}
		}
		if i >= len(declared) {
			// Optional authority must fit the requested binding even when
			// the person holds it. Use forge's rules, not a second allow-list.
			grant := fat.Grant{
				OrgID: "connection", Name: req.Name, ActingUserID: p.UserID,
				Scopes: fat.SetOf(append(slices.Clone(req.Scopes), scope)...), Resource: req.Resource,
			}
			if grant.Validate(time.Now()) != nil {
				continue
			}
		}
		req.Scopes = append(req.Scopes, scope)
	}

	minted, err := s.minter.MintForUser(ctx, req)
	if err != nil {
		return nil, mintError(prov.DisplayName, err)
	}
	// The authority clips a mint to what the person holds. A token missing
	// a scope the integration needs would connect and then fail at every
	// use, so it is refused here, naming what is missing. An optional scope
	// the clip dropped is not missing: what needs it is left out.
	if missing := missingScopes(declared, minted.Scopes); len(missing) > 0 {
		s.revokeMinted(ctx, p.UserID, minted.TokenID)
		return nil, newError(CodePermissionDenied,
			"your organization permissions do not include %s, which %s needs; ask an organization admin to grant it",
			strings.Join(missing, ", "), prov.DisplayName)
	}

	tokenID := minted.TokenID
	conn, err := s.insertAPIKey(ctx, CreateAPIKeyParams{
		UserID: p.UserID, IntegrationID: p.IntegrationID, Name: name,
		Kind: APIKeyKindAPIKey, Fields: map[string]string{"api_key": minted.Plaintext},
	}, &tokenID)
	if err != nil {
		// Nothing was saved: the token would belong to no connection.
		s.revokeMinted(ctx, p.UserID, tokenID)
		return nil, err
	}
	// Saved: the token is now the credential of a connection that exists,
	// and deleting that connection is what revokes it. A read-back that
	// fails after the commit (the request cancelled) is reported, never
	// compensated: revoking here would break the saved connection.
	created, err := s.store.GetOwnedConnection(ctx, conn.Owner(), conn.ID)
	if err != nil {
		logging.WarnContext(ctx, "connections: a connection with a minted access token was saved but could not be read back",
			"connection_id", conn.ID, "token_id", tokenID, "error", err)
		return nil, mapStoreErr(err)
	}
	return created, nil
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
			refused := &Error{Code: CodeFailedPrecondition, Message: msg, Err: err}
			if accesstokenclient.AccountRequired(err) != nil {
				refused.Reason = errreason.AccountRequired
			}
			return refused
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
