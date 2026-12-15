// Copyright (c) 2025 Reliant Labs

// Package connections holds a user's saved logins to external services: the
// service behind ConnectionService, the OAuth broker, the refresh-capable
// token source, and the worker-side resolver that turns a run plus a
// connection reference into an authenticated request.
//
// Design: research/CONNECTIONS_VAULT.md. Secrets are sealed by internal/vault
// and live only in connection_secrets; nothing here returns a plaintext value
// except as a vault.Secret, which cannot be printed or serialized.
//
// This file declares the package's interfaces: Sealer, the slice of the vault
// it consumes, and Authenticator, the strategy that places a credential on a
// request (one implementation per auth placement). `forge generate` writes a
// mock of each into mock_gen.go.
//
// No Deps/New: four interdependent positional constructors (TokenSource,
// Broker, Service, OAuthHTTP) that internal/app's NewAPIConnections
// (providers_api.go) bundles into *APIConnections, and a TokenSource each of
// the worker, gitHubTokenSource and the api builds separately: distinct
// instances per root and use, never one node.
//
//forge:provided
package connections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/vault"
)

// ErrorCode classifies a failure for the layer that maps it onto a wire code.
type ErrorCode int

const (
	// CodeNotFound: the connection does not exist for this caller. It is also
	// what another user's connection looks like.
	CodeNotFound ErrorCode = iota + 1
	// CodeInvalidArgument: the request is malformed.
	CodeInvalidArgument
	// CodeAlreadyExists: a name collision.
	CodeAlreadyExists
	// CodeFailedPrecondition: the request is well-formed but cannot proceed
	// in the current state (no such connection for this run, integration not
	// configured, daemon-placed caller).
	CodeFailedPrecondition
	// CodeNeedsReauth: the provider refused the refresh grant. Permanent until
	// the user reconnects, so a workflow must not retry it.
	CodeNeedsReauth
	// CodeUnavailable: transient; the caller may retry.
	CodeUnavailable
	// CodeInternal: anything else.
	CodeInternal
	// CodePermissionDenied: the caller is signed in but may not do this (not
	// a live member of the organization a request names).
	CodePermissionDenied
	// CodeHumanOnly: only a person signed in to the app may do this, and the
	// request came with a credential an agent or a script can hold. It is
	// PermissionDenied with reason ReasonHumanOnly.
	CodeHumanOnly
)

// ReasonHumanOnly is the error reason of an org connection's administration
// refused to a credential that is not a person's (the members rpcs' reason in
// control-plane, orgs-and-members.md §2.3).
const ReasonHumanOnly = orgs.ReasonHumanOnly

// ReasonOrgConnectionsDisabled is the error reason of creating or
// reconnecting an org-owned connection on a deployment that has not enabled
// org connections (ApiServerConfig orgs.connections_enabled): the client
// shows the org's connections read-only and says why it cannot add one.
const ReasonOrgConnectionsDisabled = "org_connections_disabled"

// ReasonIntegrationNotAllowed is the error reason of a use of an integration
// the run's org's policy does not allow (IntegrationNotAllowed;
// control-plane docs/design/org-policies.md §4.3).
const ReasonIntegrationNotAllowed = orgpolicy.ReasonIntegrationNotAllowed

// HumanOnly is the refusal of an org connection's administration to a
// credential an agent can hold: a CLI login, an access token, a daemon's.
func HumanOnly() error {
	return newError(CodeHumanOnly, "only a person signed in to the Reliant app can manage an organization's connections; "+
		"this request was made with a credential an agent or a script can hold (such as the CLI login)")
}

// Error is a typed failure. Message is safe to show a user; it never contains a
// provider response body, a token, or an authorization code.
type Error struct {
	Code    ErrorCode
	Message string
	Err     error
	// Reason, when set, is the x-forge-error-reason the caller branches on
	// (ReasonOrgConnectionsDisabled), so a client never reads Message to
	// decide. It does not change Code, or what errors.Is matches.
	Reason string
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

// Unwrap is the svcerr kind of Code, so a handler's svcerr.Wrap sends the
// matching Connect code with Message as the text the caller reads. Err stays
// server-side: it is the kind's cause, reachable through errors.Is/As and
// svcerr.Cause (the log), and never published. CodeInternal has no kind, so
// the handler's own fallback names it and Message is withheld too.
func (e *Error) Unwrap() error {
	var kind error
	switch e.Code {
	case CodeNotFound:
		kind = svcerr.ErrNotFound
	case CodeInvalidArgument:
		kind = svcerr.ErrInvalidArgument
	case CodeAlreadyExists:
		kind = svcerr.ErrAlreadyExists
	case CodeFailedPrecondition, CodeNeedsReauth:
		kind = svcerr.ErrFailedPrecondition
	case CodeUnavailable:
		kind = svcerr.ErrUnavailable
	case CodePermissionDenied:
		kind = svcerr.ErrPermissionDenied
	case CodeHumanOnly:
		return svcerr.WithCause(svcerr.WithReason(svcerr.WithMessage(svcerr.ErrPermissionDenied, e.Message), ReasonHumanOnly), e.Err)
	default:
		return e.Err
	}
	out := svcerr.WithMessage(kind, e.Message)
	if e.Reason != "" {
		out = svcerr.WithReason(out, e.Reason)
	}
	return svcerr.WithCause(out, e.Err)
}

// Is matches by code, so errors.Is(err, connections.ErrNeedsReauth) works
// regardless of the message.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code && t.Message == ""
}

func newError(code ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Sentinels for errors.Is.
var (
	ErrNotFound           = &Error{Code: CodeNotFound}
	ErrInvalidArgument    = &Error{Code: CodeInvalidArgument}
	ErrAlreadyExists      = &Error{Code: CodeAlreadyExists}
	ErrFailedPrecondition = &Error{Code: CodeFailedPrecondition}
	ErrNeedsReauth        = &Error{Code: CodeNeedsReauth}
	ErrUnavailable        = &Error{Code: CodeUnavailable}

	// ErrDaemonPlacement is returned when a daemon-placed action asks for a
	// connection (CONNECTIONS_VAULT.md decision 6). It is also a
	// FailedPrecondition.
	ErrDaemonPlacement = errors.New("connections are not available to daemon-placed actions")
)

// CodeOf returns the code of err, or CodeInternal for an untyped error.
func CodeOf(err error) ErrorCode {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInternal
}

// Sealer is the slice of the vault this package needs.
type Sealer interface {
	Seal(ctx context.Context, tenant vault.Tenant, plaintext, aad []byte) ([]byte, error)
	Open(ctx context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error)
	OpenSecret(ctx context.Context, tenant vault.Tenant, ciphertext, aad []byte) (vault.Secret, error)
}

// TokenMinter mints and revokes the Reliant access tokens a connection's
// credential can be: an api_key method that declares reliant_token (Reliant
// Cloud's vuln:read token). The deployment's token authority
// (tokenauthority.Authority, control-plane's AccessTokenInternalService)
// satisfies it.
type TokenMinter interface {
	MintForUser(ctx context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error)
	RevokeForUser(ctx context.Context, userID, tokenID string) error
}

// Authenticator applies a connection's credential to an outbound request.
// authenticatorFor picks the implementation from the integration's manifest:
// a bearer token, an API key in a header or a query parameter, or basic auth.
type Authenticator interface {
	// Apply writes the credential into req and registers its plaintext with
	// redact. The plaintext is visible only inside Secret.Use.
	Apply(req *http.Request, secret vault.Secret, redact *Redactor) error
}

// SecretAAD is the associated data bound to a connection_secrets ciphertext:
// connection id and field (the vault adds the tenant). A blob copied onto
// another connection's row, or into another field, does not open.
func SecretAAD(connectionID, field string) []byte {
	return []byte("connection_secrets\x00" + connectionID + "\x00" + field)
}

// PinnedSecretAAD is SecretAAD for a connection saved with allowed hosts: it
// also binds the host list, so the ciphertext opens only while the row still
// names the hosts it was sealed for. A release that does not know the list
// opens it with SecretAAD alone and is refused, and so is one that reads a row
// whose allowed_hosts was changed or cleared by hand. access_mode is NOT bound:
// moving a row back to owner mode by hand must keep working.
//
// hosts is the stored (normalized, sorted) list. A nil list is not pinned and
// gets SecretAAD as it always did.
func PinnedSecretAAD(connectionID, field string, hosts []string) []byte {
	if hosts == nil {
		return SecretAAD(connectionID, field)
	}
	return append(SecretAAD(connectionID, field), []byte("\x00hosts="+strings.Join(hosts, ","))...)
}

// flowAAD binds a sealed PKCE verifier to its oauth_flows row.
func flowAAD(stateHash []byte) []byte {
	return append([]byte("oauth_flows\x00"), stateHash...)
}
