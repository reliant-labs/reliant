// Copyright (c) 2026 Reliant Labs

package reliantcloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/gtm/analytics"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// The delegated broker behind the reliant_cloud read actions
// (catalog/reliant_cloud/actions/*.yaml): the run owner's own Reliant Cloud
// access, with nothing to set up.
//
//   - Each credential is a control-plane access token minted AS THE RUN'S
//     OWNER, IN THE RUN'S ORG (the owner's default org for a run of none),
//     through control-plane's internal MintForUser: the pattern hosted
//     GitHub's broker follows (internal/integrations/ghdelegated), with the
//     minting and caching of analytics.MintedTokens.
//   - It is short-lived (BrokerTokenTTL) and asks only for read scopes
//     (BrokerScopes). Control-plane checks the owner is a live member of the
//     org and clips the scopes to what they hold there, so the token never
//     carries more than the owner could read themselves; an owner who is not
//     a member, or holds nothing the reads need, is refused.
//   - The token is applied only to an https request for APIHost, the
//     manifest's fixed base_url: whatever a manifest says, it goes nowhere
//     else.
//   - The credential's params carry the org it was minted in
//     (connection.params.org_id), which the actions put in each request.
//   - The broker is preferred over saved connections (connauth
//     PreferredBroker): a reliant_cloud connection saved for the
//     vulnerability trigger holds vuln:read alone. A step that names a saved
//     connection still uses it, and the trigger still polls through its own.

const (
	// BrokerID is the id the reliant_cloud manifest's delegated method names.
	BrokerID = "controlplane-user"
	// APIHost is the only host a minted token is ever sent to: the host of
	// the reliant_cloud manifest's base_url.
	APIHost = "admin.reliantapi.com"
	// BrokerConnectionID is the stable id a minted credential reports in place
	// of a saved connection's: there is no row, but results and audit still
	// need to say which credential authenticated the call.
	BrokerConnectionID = "controlplane:reliant-cloud"
	// BrokerTokenTTL is a minted token's lifetime. It is reused until two
	// thirds of it have passed (analytics.MintedTokens).
	BrokerTokenTTL = 15 * time.Minute
	// OrgParam is the credential param naming the org the token acts in.
	OrgParam = "org_id"

	// defaultOrgTTL is how long the owner's default org is remembered.
	defaultOrgTTL = 5 * time.Minute
)

// BrokerScopes are what a minted token asks for: reads only. obs:read covers
// issues, alerts, traces, service overviews, release health and product
// analytics; deploy:read environments, promotions and deploy attempts;
// tests:read coverage, release tests and flaky tests. No write scope is ever
// asked for, so nothing a reliant_cloud action does through the broker can
// change Reliant Cloud.
var BrokerScopes = []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead, fat.ScopeTestsRead}

// TokenSource is where the broker's tokens come from: analytics.MintedTokens
// over control-plane's MintForUser.
type TokenSource interface {
	Token(ctx context.Context, userID, orgID string) (string, error)
}

// DefaultOrgs answers which org is a user's default (orgID ""):
// accesstokenclient's ResolveOrgMembership.
type DefaultOrgs interface {
	ResolveOrgMembership(ctx context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error)
}

// BrokerDeps are the broker's collaborators.
type BrokerDeps struct {
	// Tokens mints the owner's token in an org.
	Tokens TokenSource
	// Orgs resolves the owner's default org for a run of no org.
	Orgs DefaultOrgs
	// Host overrides APIHost (tests); "" is APIHost.
	Host string
	// Logger receives the causes the returned errors leave out; nil
	// discards them.
	Logger *slog.Logger
}

// NewBrokerMinter is the broker's TokenSource over control-plane's
// MintForUser: tokens of BrokerScopes, living BrokerTokenTTL, named name
// (each process gives its own, so two never rotate each other's).
func NewBrokerMinter(minter analytics.Minter, name string, log *slog.Logger) TokenSource {
	return analytics.NewMintedTokens(analytics.MintedTokensDeps{
		Minter: minter, Name: name, TTL: BrokerTokenTTL, Scopes: BrokerScopes, Purpose: "reliant_cloud broker", Log: log,
	})
}

// Broker is the delegated broker registered under BrokerID. It satisfies
// connauth.DelegatedBroker, connauth.OrgScopedBroker and
// connauth.PreferredBroker.
type Broker struct {
	tokens TokenSource
	orgs   DefaultOrgs
	host   string
	logger *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	defaults map[string]defaultOrg
}

type defaultOrg struct {
	org   string
	until time.Time
}

// NewBroker builds the broker over d.
func NewBroker(d BrokerDeps) *Broker {
	host := strings.ToLower(strings.TrimSpace(d.Host))
	if host == "" {
		host = APIHost
	}
	logger := d.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Broker{tokens: d.Tokens, orgs: d.Orgs, host: host, logger: logger, now: time.Now, defaults: map[string]defaultOrg{}}
}

// PreferredOverSavedConnections implements connauth.PreferredBroker.
func (b *Broker) PreferredOverSavedConnections() bool { return true }

// Credential implements connauth.DelegatedBroker: the owner's credential in
// their default org.
func (b *Broker) Credential(ctx context.Context, ownerUserID string) (httpaction.Credential, error) {
	return b.OrgCredential(ctx, ownerUserID, "")
}

// OrgCredential implements connauth.OrgScopedBroker.
func (b *Broker) OrgCredential(ctx context.Context, ownerUserID, orgID string) (httpaction.Credential, error) {
	ownerUserID, orgID = strings.TrimSpace(ownerUserID), strings.TrimSpace(orgID)
	if ownerUserID == "" {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "the run has no owner to act as"}
	}
	if b.tokens == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "Reliant Cloud reads are not available on this deployment: it cannot mint control-plane tokens"}
	}
	if orgID == "" {
		org, err := b.defaultOrg(ctx, ownerUserID)
		if err != nil {
			return nil, err
		}
		orgID = org
	}
	tok, err := b.tokens.Token(ctx, ownerUserID, orgID)
	if err != nil {
		return nil, b.mintError(ctx, err)
	}
	return &credential{token: tok, host: b.host, orgID: orgID}, nil
}

// defaultOrg is ownerUserID's default org, remembered for defaultOrgTTL.
func (b *Broker) defaultOrg(ctx context.Context, ownerUserID string) (string, error) {
	now := b.now()
	b.mu.Lock()
	d, ok := b.defaults[ownerUserID]
	b.mu.Unlock()
	if ok && now.Before(d.until) {
		return d.org, nil
	}
	if b.orgs == nil {
		return "", &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "this run belongs to no organization, and this deployment cannot tell which is yours"}
	}
	m, err := b.orgs.ResolveOrgMembership(ctx, ownerUserID, "")
	if err != nil {
		b.logger.WarnContext(ctx, "reliant_cloud broker: resolving the owner's default org failed", "user_id", ownerUserID, "error", err)
		return "", &httpaction.CredentialError{Code: httpaction.CodeUnavailable,
			Message: "could not look up your Reliant Cloud organization right now; try again", Err: err}
	}
	if m.OrgID == "" || !m.Member {
		return "", &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "your Reliant account belongs to no Reliant Cloud organization, so there is nothing to read"}
	}
	b.mu.Lock()
	if len(b.defaults) >= maxDefaultOrgs {
		b.defaults = map[string]defaultOrg{}
	}
	b.defaults[ownerUserID] = defaultOrg{org: m.OrgID, until: now.Add(defaultOrgTTL)}
	b.mu.Unlock()
	return m.OrgID, nil
}

// maxDefaultOrgs bounds the remembered default orgs; past it they are
// forgotten all at once.
const maxDefaultOrgs = 4096

// mintError is a failed mint as the CredentialError a step shows: the
// owner's refusal is final and says why; anything else may pass on retry.
// The minter's own errors are fixed text, logged rather than shown.
func (b *Broker) mintError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, analytics.ErrMintRefused()):
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Err: err,
			Message: "your Reliant account has no access to Reliant Cloud in this run's organization: you are not a member of it, or hold no read permission there"}
	case errors.Is(err, analytics.ErrCallerLacksObsRead()):
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Err: err,
			Message: "your Reliant account cannot read observability (obs:read) in this run's organization: ask an org admin for access"}
	case errors.Is(err, analytics.ErrMintUnavailable()), errors.Is(err, analytics.ErrNoOrg()), errors.Is(err, analytics.ErrNoUser()):
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Err: err,
			Message: "Reliant Cloud reads are not available on this deployment"}
	case errors.Is(err, context.Canceled):
		return &httpaction.CredentialError{Code: httpaction.CodeUnavailable, Err: err, Message: "the step was cancelled"}
	default:
		b.logger.WarnContext(ctx, "reliant_cloud broker: minting the owner's token failed", "error", err)
		return &httpaction.CredentialError{Code: httpaction.CodeUnavailable, Err: err,
			Message: "could not get a Reliant Cloud token right now; try again"}
	}
}

// credential applies a minted token to requests for exactly one host.
type credential struct {
	token string
	host  string
	orgID string
}

func (c *credential) ConnectionID() string { return BrokerConnectionID }

// Params carries the org the token acts in, for the request bodies.
func (c *credential) Params() map[string]string { return map[string]string{OrgParam: c.orgID} }

// Apply writes the bearer token, but ONLY to an https request for the pinned
// host. httpaction pins a credential to the host a call STARTED at; this is
// the other half: the host the call may start at.
func (c *credential) Apply(req *http.Request) error {
	if req.URL == nil || req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Host, c.host) {
		host := ""
		if req.URL != nil {
			host = req.URL.Host
		}
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: fmt.Sprintf("a Reliant Cloud token is only ever sent to https://%s, not %q", c.host, host)}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return nil
}

// Scrub removes the token from s.
func (c *credential) Scrub(s string) string {
	if len(c.token) >= 4 {
		s = strings.ReplaceAll(s, c.token, "[redacted]")
	}
	return s
}

// A credential holds plaintext, so it must not print it.
func (c *credential) String() string             { return "reliantcloud.credential{" + c.host + "}" }
func (c *credential) GoString() string           { return c.String() }
func (c *credential) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }
func (c *credential) LogValue() slog.Value       { return slog.StringValue(c.String()) }
