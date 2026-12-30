// Copyright (c) 2026 Reliant Labs

package reliantcloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/observe"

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
//   - It is short-lived (BrokerTokenTTL) and asks only for read scopes, and
//     only the ones the call's action declares call for: BrokerScopes, or
//     VulnScopes for a read of vulnerability findings. The two are separate
//     tokens from separate caches, so a token carrying vuln:read is never
//     sent with any other read. Control-plane checks the owner is a live
//     member of the org and clips the scopes to what they hold there, so a
//     token never carries more than the owner could read themselves; an owner
//     who is not a member, or holds nothing the call needs, is refused.
//   - The token goes to THIS deployment's control plane: the origin of
//     ControlPlaneConfig.url (RELIANT_CONTROL_PLANE_URL), the URL every other
//     control-plane call of reliant uses, so dev's token reaches dev's
//     control plane. That URL is held to analytics.CheckControlPlaneURL
//     (https, or http to loopback or an in-cluster service), and the
//     credential applies itself to that scheme and host alone.
//   - The credential's params carry the org it was minted in (OrgParam),
//     which the read executor puts in each request (reads.go).
//   - The manifest's delegated method declares BrokerScopes and VulnScopes,
//     so connauth asks the broker only for an action whose required_scopes
//     they cover
//     (manifest.DelegatedServes), and before a saved connection for those
//     (connauth.PreferredBroker): a reliant_cloud connection saved for the
//     vulnerability trigger holds vuln:read alone. A step that names a saved
//     connection still uses it, and the trigger, the connect dialog and
//     anything needing another scope resolve and show exactly as without the
//     broker.

const (
	// BrokerID is the id the reliant_cloud manifest's delegated method names.
	BrokerID = "controlplane-user"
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

// BrokerScopes are what a minted token asks for, unless the call's action
// declares VulnScopes: reads only. obs:read covers issues, alerts, traces,
// service overviews, release health and product analytics; deploy:read
// environments, promotions and deploy attempts; tests:read coverage, release
// tests and flaky tests. No write scope is ever asked for, so nothing a
// reliant_cloud action does through the broker can change Reliant Cloud.
var BrokerScopes = []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead, fat.ScopeTestsRead}

// VulnScopes are what the token of a vulnerability read asks for, and all it
// asks for. A list of exploitable vulnerabilities is an attack map with a grant
// of its own, so vuln:read is not in BrokerScopes: only a call whose action
// declares it gets a token carrying it.
var VulnScopes = []fat.Scope{fat.ScopeVulnRead}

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
	// Tokens mints the owner's token of BrokerScopes in an org.
	Tokens TokenSource
	// VulnTokens mints the owner's token of VulnScopes, for a call whose
	// action declares them; nil refuses such a call.
	// forge:optional-dep
	VulnTokens TokenSource
	// Orgs resolves the owner's default org for a run of no org.
	Orgs DefaultOrgs
	// ControlPlaneURL is ControlPlaneConfig.url: where the tokens are minted,
	// and the only origin they are sent to. It must pass
	// analytics.CheckControlPlaneURL.
	ControlPlaneURL string
	// HTTPClient carries the reads; nil is an instrumented client with a 30s
	// timeout. It never follows a redirect.
	// forge:optional-dep
	HTTPClient *http.Client
	// Logger receives the causes the returned errors leave out; nil
	// discards them.
	Logger *slog.Logger
}

// ControlPlaneTarget is a credential that names where its reads go: the
// broker's, whose token is valid at this deployment's control plane only.
// The read executor sends a call authenticated by one to Origin, through
// Client, and a call authenticated by anything else (a saved connection) to
// the manifest's fixed base_url through the guarded runner, as before.
type ControlPlaneTarget interface {
	httpaction.Credential
	// Origin is the control plane's scheme and host.
	Origin() *url.URL
	// Client carries the call; it follows no redirect.
	Client() *http.Client
}

// BrokerAvailable reports whether a deployment can run the broker: a control
// plane is configured, with an internal-service secret, at a URL a token may
// be sent to. The worker registers it, and the api-server reports it, by this
// one rule.
func BrokerAvailable(cpURL, internalSecret string) (bool, string) {
	switch {
	case strings.TrimSpace(cpURL) == "":
		return false, "no control plane is configured (RELIANT_CONTROL_PLANE_URL), so Reliant Cloud reads cannot be delegated to it"
	case internalSecret == "":
		return false, "no internal service secret (INTERNAL_SERVICE_SECRET) to mint Reliant Cloud read tokens with"
	}
	if err := analytics.CheckControlPlaneURL(strings.TrimRight(strings.TrimSpace(cpURL), "/")); err != nil {
		return false, "RELIANT_CONTROL_PLANE_URL must be https, or http to a loopback host or an in-cluster service, for Reliant Cloud read tokens to be sent to it"
	}
	return true, ""
}

// NewBrokerMinter is the broker's TokenSource over control-plane's
// MintForUser: tokens of BrokerScopes, living BrokerTokenTTL, named name
// (each process gives its own, so two never rotate each other's).
func NewBrokerMinter(minter analytics.Minter, name string, log *slog.Logger) TokenSource {
	return newMinter(minter, name, BrokerScopes, log)
}

// NewVulnMinter is NewBrokerMinter for VulnScopes, with a cache of its own.
// name must differ from the NewBrokerMinter's.
func NewVulnMinter(minter analytics.Minter, name string, log *slog.Logger) TokenSource {
	return newMinter(minter, name, VulnScopes, log)
}

func newMinter(minter analytics.Minter, name string, ask []fat.Scope, log *slog.Logger) TokenSource {
	return analytics.NewMintedTokens(analytics.MintedTokensDeps{
		Minter: minter, Name: name, TTL: BrokerTokenTTL, Scopes: ask, Purpose: "reliant_cloud broker", Log: log,
		CheckScopes: func(scopes []string) error {
			// Any granted scope of the ones asked for suffices to obtain a
			// credential; each RPC enforces its own scope at use.
			for _, scope := range ask {
				if slices.Contains(scopes, string(scope)) {
					return nil
				}
			}
			return analytics.ErrMintRefused()
		},
	})
}

// Broker is the delegated broker registered under BrokerID. It satisfies
// connauth.DelegatedBroker, connauth.OrgScopedBroker,
// connauth.CallScopedBroker and connauth.PreferredBroker.
type Broker struct {
	tokens TokenSource
	vuln   TokenSource
	orgs   DefaultOrgs
	origin *url.URL
	client *http.Client
	logger *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	defaults map[string]defaultOrg
}

type defaultOrg struct {
	org   string
	until time.Time
}

// NewBroker builds the broker over d. A control-plane URL a token may not be
// sent to is an error.
func NewBroker(d BrokerDeps) (*Broker, error) {
	base := strings.TrimRight(strings.TrimSpace(d.ControlPlaneURL), "/")
	if err := analytics.CheckControlPlaneURL(base); err != nil {
		return nil, fmt.Errorf("reliantcloud: control-plane URL %q: %w", base, err)
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("reliantcloud: control-plane URL %q: %w", base, err)
	}
	origin := &url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host), Path: u.Path}
	logger := d.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	client := d.HTTPClient
	if client == nil {
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: callTimeout})
	}
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Broker{tokens: d.Tokens, vuln: d.VulnTokens, orgs: d.Orgs, origin: origin, client: &noRedirects, logger: logger, now: time.Now, defaults: map[string]defaultOrg{}}, nil
}

// PreferredOverSavedConnections implements connauth.PreferredBroker.
func (b *Broker) PreferredOverSavedConnections() bool { return true }

// Credential implements connauth.DelegatedBroker: the owner's credential in
// their default org.
func (b *Broker) Credential(ctx context.Context, ownerUserID string) (httpaction.Credential, error) {
	return b.OrgCredential(ctx, ownerUserID, "")
}

// OrgCredential implements connauth.OrgScopedBroker: the owner's token of
// BrokerScopes.
func (b *Broker) OrgCredential(ctx context.Context, ownerUserID, orgID string) (httpaction.Credential, error) {
	return b.CallCredential(ctx, ownerUserID, orgID, nil)
}

// CallCredential implements connauth.CallScopedBroker: the owner's token for a
// call needing required, of VulnScopes when those cover it and BrokerScopes do
// not, else of BrokerScopes.
func (b *Broker) CallCredential(ctx context.Context, ownerUserID, orgID string, required []string) (httpaction.Credential, error) {
	ownerUserID, orgID = strings.TrimSpace(ownerUserID), strings.TrimSpace(orgID)
	if ownerUserID == "" {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "the run has no owner to act as"}
	}
	tokens, refused := b.tokens, b.mintError
	switch {
	case covers(BrokerScopes, required):
	case covers(VulnScopes, required):
		tokens, refused = b.vuln, b.vulnMintError
	default:
		// No action needs both kinds: asking for their union would widen
		// one token, so it is not done.
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal,
			Message: "no Reliant Cloud token carries " + strings.Join(required, " and ") + " together"}
	}
	if tokens == nil {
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
	tok, err := tokens.Token(ctx, ownerUserID, orgID)
	if err != nil {
		return nil, refused(ctx, err)
	}
	return &credential{token: tok, origin: b.origin, client: b.client, orgID: orgID}, nil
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

// vulnMintError is mintError for a token of VulnScopes, whose refusal names
// the grant it takes.
func (b *Broker) vulnMintError(ctx context.Context, err error) error {
	if errors.Is(err, analytics.ErrMintRefused()) {
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Err: err,
			Message: "your Reliant account cannot read vulnerability findings in this run's organization: you are not a member of it, " +
				"or hold no vuln:read there, which no other permission implies. Ask an organization admin for it"}
	}
	return b.mintError(ctx, err)
}

// covers reports whether every scope of required is one of scopes.
func covers(scopes []fat.Scope, required []string) bool {
	for _, r := range required {
		if !slices.Contains(scopes, fat.Scope(r)) {
			return false
		}
	}
	return true
}

// credential applies a minted token to requests for exactly one origin: the
// configured control plane's.
type credential struct {
	token  string
	origin *url.URL
	client *http.Client
	orgID  string
}

var _ ControlPlaneTarget = (*credential)(nil)

func (c *credential) ConnectionID() string { return BrokerConnectionID }

// Params carries the org the token acts in, for the request bodies.
func (c *credential) Params() map[string]string { return map[string]string{OrgParam: c.orgID} }

// Origin implements ControlPlaneTarget: a copy, so a caller cannot move it.
func (c *credential) Origin() *url.URL { u := *c.origin; return &u }

// Client implements ControlPlaneTarget.
func (c *credential) Client() *http.Client { return c.client }

// Apply writes the bearer token, but ONLY to a request for the configured
// control plane's scheme and host: whatever a caller builds, it goes nowhere
// else.
func (c *credential) Apply(req *http.Request) error {
	if req.URL == nil || req.URL.Scheme != c.origin.Scheme || !strings.EqualFold(req.URL.Host, c.origin.Host) {
		where := ""
		if req.URL != nil {
			where = req.URL.Scheme + "://" + req.URL.Host
		}
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: fmt.Sprintf("a Reliant Cloud token is only ever sent to this deployment's control plane, not %q", where)}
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
func (c *credential) String() string             { return "reliantcloud.credential{" + c.origin.Host + "}" }
func (c *credential) GoString() string           { return c.String() }
func (c *credential) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }
func (c *credential) LogValue() slog.Value       { return slog.StringValue(c.String()) }
