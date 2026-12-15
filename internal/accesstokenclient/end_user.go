package accesstokenclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// END-USER SESSION TOKENS (dev-docs/design/reliant-engine.md §4.2, D3; §4.4,
// D4). An end-user session token is an `rlat_` row in controlplane.access_tokens
// whose acting user is an app's service account and which carries an end-user
// binding: reliant's engine_end_users.id, which control-plane stores as an
// opaque id (it cannot see reliant's table, so reliant checks the end user
// exists in the caller's org before asking). It is minted by an attenuating
// exchange of a live service-account key (ExchangeEndUserSessionToken) and is
// revoked with its end user (RevokeEndUserTokens). The wire is control-plane's
// AccessTokenInternalService, as for every other call here.

// EndUserSessionScopes are the scopes an end-user session token may carry
// (slice 1). approvals:decide and questions:answer are end-user-only: no
// service-account key holds them, and the exchange grants them because the
// decision is the end user's (D4). runs:read is granted only when the
// presenting key holds it. connections:manage joins at the forge pin that
// adds it.
var EndUserSessionScopes = []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide, fat.ScopeQuestionsAnswer}

// MaxEndUserSessionTTL is the longest an end-user session token lives, and
// the lifetime of one whose request names none; MinEndUserSessionTTL the
// shortest.
const (
	MaxEndUserSessionTTL = time.Hour
	MinEndUserSessionTTL = time.Second
)

// MaxEndUserIDLen is the longest end-user id control-plane stores.
const MaxEndUserIDLen = 128

// The refusal reasons control-plane answers ExchangeEndUserSessionToken with
// (svcerr reason, PermissionDenied).
const (
	// ReasonSubjectInactive: the presenting key is unknown, revoked, expired
	// or inactive.
	ReasonSubjectInactive = "subject_inactive"
	// ReasonServiceAccountRequired: the presenting key is not a service
	// account's.
	ReasonServiceAccountRequired = "service_account_required"
	// ReasonSessionTokenCannotMint: the presenting token is itself an
	// end-user session token.
	ReasonSessionTokenCannotMint = "session_token_cannot_mint"
	// ReasonOrgMismatch: the org named is not the presenting key's.
	ReasonOrgMismatch = "org_mismatch"
)

// ErrEndUserTokensUnsupported is a control plane that predates the end-user
// rpcs (Unimplemented, or the 404 of an unknown procedure): FailedPrecondition,
// this deployment's to fix, never a credential rejection.
var ErrEndUserTokensUnsupported = svcerr.FailedPrecondition("this deployment's control plane cannot mint end-user session tokens yet")

// EndUserSessionRequest asks for an end-user session token.
type EndUserSessionRequest struct {
	// SubjectTokenID is the presenting app key's token id (the
	// Principal.TokenID reliant authenticated).
	SubjectTokenID string
	// OrgID is the org reliant resolved the end user in; it must be the
	// subject's.
	OrgID string
	// EndUserID is reliant's engine_end_users.id.
	EndUserID string
	// Scopes is a non-empty subset of EndUserSessionScopes.
	Scopes []fat.Scope
	// TTL is how long the token lives, MinEndUserSessionTTL to
	// MaxEndUserSessionTTL; 0 is MaxEndUserSessionTTL.
	TTL time.Duration
}

// EndUserSession is a freshly minted end-user session token. Plaintext is
// returned exactly once.
type EndUserSession struct {
	TokenID       string
	Plaintext     string
	DisplayPrefix string
	ExpiresAt     time.Time
	Scopes        []string
	EndUserID     string
}

// ExchangeEndUserSessionToken mints an end-user session token from the app
// key req.SubjectTokenID.
func (c *Client) ExchangeEndUserSessionToken(ctx context.Context, req EndUserSessionRequest) (EndUserSession, error) {
	body := map[string]any{
		"subjectTokenId": req.SubjectTokenID,
		"orgId":          req.OrgID,
		"endUserId":      req.EndUserID,
		"scopes":         scopeStrings(req.Scopes),
	}
	if req.TTL > 0 {
		body["ttl"] = durationJSON(req.TTL)
	}
	var out struct {
		TokenID       string     `json:"tokenId"`
		Secret        string     `json:"secret"`
		DisplayPrefix string     `json:"displayPrefix"`
		ExpiresAt     *time.Time `json:"expiresAt"`
		Scopes        []string   `json:"scopes"`
		EndUserID     string     `json:"endUserId"`
	}
	if err := c.call(ctx, "ExchangeEndUserSessionToken", body, &out); err != nil {
		return EndUserSession{}, endUserCallError("ExchangeEndUserSessionToken", err)
	}
	switch {
	case !fat.HasFormat(out.Secret):
		return EndUserSession{}, errors.New("accesstokenclient: ExchangeEndUserSessionToken returned a malformed token")
	case out.EndUserID != req.EndUserID:
		// The binding is the whole point of the token: one bound to anyone
		// else must never reach the caller.
		return EndUserSession{}, fmt.Errorf("accesstokenclient: ExchangeEndUserSessionToken bound the token to %q, not the end user asked for", out.EndUserID)
	case out.ExpiresAt == nil:
		return EndUserSession{}, errors.New("accesstokenclient: ExchangeEndUserSessionToken returned a token with no expiry")
	}
	return EndUserSession{TokenID: out.TokenID, Plaintext: out.Secret, DisplayPrefix: out.DisplayPrefix,
		ExpiresAt: out.ExpiresAt.UTC(), Scopes: out.Scopes, EndUserID: out.EndUserID}, nil
}

// RevokeEndUserTokens revokes every live session token bound to endUserID in
// orgID, and reports how many. Idempotent.
func (c *Client) RevokeEndUserTokens(ctx context.Context, orgID, endUserID string) (int64, error) {
	var out struct {
		RevokedCount json.Number `json:"revokedCount"`
	}
	if err := c.call(ctx, "RevokeEndUserTokens", map[string]any{"orgId": orgID, "endUserId": endUserID}, &out); err != nil {
		return 0, endUserCallError("RevokeEndUserTokens", err)
	}
	return numberOrZero(out.RevokedCount), nil
}

// endUserCallError is a failed end-user rpc as the caller acts on it: an
// older control plane is ErrEndUserTokensUnsupported (FailedPrecondition);
// control-plane's refusals keep their code and reason as svcerr errors, so
// the handler answers them as control-plane did; anything else (an outage)
// is returned as it is.
func endUserCallError(method string, err error) error {
	if isUnsupported(err) {
		return svcerr.WithCause(ErrEndUserTokensUnsupported, fmt.Errorf("%s: %w", method, err))
	}
	var rpc *RPCError
	if !errors.As(err, &rpc) {
		return err
	}
	var refusal error
	switch rpc.Code {
	case "permission_denied":
		refusal = svcerr.PermissionDenied(rpc.Message)
	case "invalid_argument":
		refusal = svcerr.InvalidArgument(rpc.Message)
	case "not_found":
		refusal = svcerr.NotFound("token")
	case "failed_precondition":
		refusal = svcerr.FailedPrecondition(rpc.Message)
	default:
		return err
	}
	if rpc.Reason != "" {
		refusal = svcerr.WithReason(refusal, rpc.Reason)
	}
	return svcerr.WithCause(refusal, err)
}

// durationJSON is d as protojson writes a google.protobuf.Duration:
// seconds with up to nine fractional digits and an "s".
func durationJSON(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}
