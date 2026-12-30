package connauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sync"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
)

var brokerIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Brokers is the registry of delegated brokers, keyed by the id a manifest's
// `delegated: { broker: <id> }` names.
type Brokers struct {
	mu      sync.RWMutex
	brokers map[string]DelegatedBroker
}

// NewBrokers returns an empty registry.
func NewBrokers() *Brokers { return &Brokers{brokers: map[string]DelegatedBroker{}} }

// Register adds a broker. An invalid id, a nil broker, or a second broker
// under one id is an error: it is a wiring defect.
func (b *Brokers) Register(id string, broker DelegatedBroker) error {
	if !brokerIDPattern.MatchString(id) {
		return fmt.Errorf("delegated broker id %q must match %s", id, brokerIDPattern)
	}
	if broker == nil {
		return fmt.Errorf("delegated broker %q is nil", id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, dup := b.brokers[id]; dup {
		return fmt.Errorf("delegated broker %q is already registered", id)
	}
	b.brokers[id] = broker
	return nil
}

// Get returns the broker registered under id.
func (b *Brokers) Get(id string) (DelegatedBroker, bool) {
	if b == nil {
		return nil, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	br, ok := b.brokers[id]
	return br, ok
}

// source is the Service: saved connections through a resolver, then the
// delegated brokers registered for an integration.
type source struct {
	resolver Resolver
	broker   func(id string) (DelegatedBroker, bool)
}

// New builds the credential source over deps.Resolver and deps.Broker.
func New(deps Deps) Service {
	return &source{resolver: deps.Resolver, broker: deps.Broker}
}

// Broker implements Service.
func (s *source) Broker(id string) (DelegatedBroker, bool) {
	if s.broker == nil {
		return nil, false
	}
	return s.broker(id)
}

type credential struct{ r *connections.Resolved }

func (c credential) ConnectionID() string          { return c.r.ConnectionID }
func (c credential) Apply(req *http.Request) error { return c.r.Apply(req) }
func (c credential) Scrub(s string) string         { return c.r.Redactor.Scrub(s) }
func (c credential) Params() map[string]string     { return c.r.Params() }

// Audited reports whether the connection is audited fail-closed (a grants-mode
// connection), so a caller that would copy its plaintext out can refuse it.
func (c credential) Audited() bool { return c.r.Audited() }

// AuditRedirect passes a redirect hop to the connection's audit
// (Resolved.AuditRedirect).
func (c credential) AuditRedirect(next *http.Request) error { return c.r.AuditRedirect(next) }

// Observe passes a response to the connection's audit (Resolved.Observe).
func (c credential) Observe(resp *http.Response, err error) { c.r.Observe(resp, err) }

// AllowsURL implements httpaction.HostPolicy.
func (c credential) AllowsURL(u *url.URL) error { return c.r.AllowsURL(u) }

// HostListBound implements httpaction.HostListBound.
func (c credential) HostListBound() bool { return c.r.HostListBound() }

// Rejected implements httpaction.RejectableCredential.
func (c credential) Rejected(ctx context.Context) (httpaction.Credential, error) {
	next, err := c.r.RefreshAfterRejection(ctx)
	if err != nil {
		return nil, mapError(err)
	}
	return credential{r: next}, nil
}

var (
	_ httpaction.RejectableCredential = credential{}
	_ httpaction.HostPolicy           = credential{}
	_ httpaction.HostListBound        = credential{}
)

// Credential implements Service.
func (s *source) Credential(ctx context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	if s == nil || s.resolver == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "connections are not available in this process"}
	}
	if !req.ServerPlaced {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: connections.ErrDaemonPlacement.Error(), Err: connections.ErrDaemonPlacement}
	}
	// A call that names an org's own identity (its GitHub App installation)
	// speaks as that and nothing else.
	if cred, handled, err := s.orgActingCredential(ctx, req); handled {
		return cred, err
	}
	// A call that names the App's bot as its connection speaks as the bot,
	// reads included, or not at all.
	if cred, handled, err := s.namedBotCredential(ctx, req); handled {
		return cred, err
	}
	// An automation that chose to act as the App's bot writes as the bot or
	// not at all, and is asked before any saved connection: a saved GitHub
	// connection is the OWNER's, and letting it win would put the owner's own
	// name on a write the activation said the bot makes.
	if cred, handled, err := s.actingCredential(ctx, req); handled {
		return cred, err
	}
	// A call that names no connection to an integration whose authority is
	// preferred asks it first: the owner's saved connection may be narrower
	// than what the action needs. The org's integrations policy is applied
	// here, since no saved connection's lookup does it.
	if broker, ok := s.preferredBroker(req); ok {
		if err := s.admitIntegration(ctx, req); err != nil {
			return nil, err
		}
		return s.delegated(ctx, req, broker)
	}
	resolved, err := s.resolver.ForCall(ctx,
		connections.CallSite{RunID: req.RunID, NodeID: req.NodeID, ToolCallID: req.ToolCallID, Placement: connections.PlacementServer},
		refFor(req.ConnectionID, req.IntegrationID, req.Connection))
	if err == nil {
		return credential{r: resolved}, nil
	}
	// No saved connection: an integration with a delegated authority asks it.
	// An explicit connection id that did not resolve is NOT redirected to the
	// broker: the caller named a connection, and it does not exist for them.
	if req.ConnectionID == "" && isNoConnection(err) {
		if broker, ok := s.delegatedBrokerFor(req.Connection, req.RequiredScopes); ok {
			return s.delegated(ctx, req, broker)
		}
	}
	return nil, mapError(err)
}

// actingCredential resolves a call that asked to act as a non-owner identity.
// handled is false only when the call is the owner's: no acting identity, a
// read, which authors nothing and keeps the owner's own access, or a write to
// an integration that has no bot identity at all.
//
// The acting identity names who GitHub writes speak as, and it is the default
// for every automation, so a Slack message or a plain HTTP call from a bot
// automation goes through the owner's connection exactly as it always did:
// there is no other identity it could have meant. An integration has a bot
// when its connection declares a delegated authority (GitHub's App).
//
// Every write to such an integration that asked for the bot is handled, and
// every failure is final. A write the activation said the bot makes is never
// made as the owner (or with a saved connection of the owner's) because the
// bot could not be had: the App key is missing, the broker cannot act, the
// owner cannot push, the App is not installed, minting failed, GitHub is down.
// The caller gets an error that says what to fix.
func (s *source) actingCredential(ctx context.Context, req httpaction.CredentialRequest) (cred httpaction.Credential, handled bool, err error) {
	if req.ActingIdentity == "" || !req.Mutates {
		return nil, false, nil
	}
	if req.ActingIdentity != httpaction.IdentityApp {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeInvalidArgument,
			Message: fmt.Sprintf("unknown acting identity %q: a write is made as the owner or as the Reliant bot", req.ActingIdentity)}
	}
	if _, hasBot := manifest.Method(req.Connection, manifest.AuthDelegated); !hasBot {
		return nil, false, nil
	}
	if err := s.admitIntegration(ctx, req); err != nil {
		return nil, true, err
	}
	if req.ConnectionID != "" {
		// A saved connection is somebody's own credential. Using it would write
		// as that person, and quietly ignoring it would hide a contradictory
		// configuration, so the contradiction is the error. Reads may still
		// name a connection.
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "this automation writes as the Reliant bot, so a write cannot name a saved connection: remove the connection from this step, or set the automation to write as its owner"}
	}
	broker, ok := s.delegatedBroker(req.Connection)
	if !ok {
		return nil, true, noBotIdentity(req)
	}
	acting, ok := broker.(ActingBroker)
	if !ok {
		return nil, true, noBotIdentity(req)
	}
	owner, err := s.resolver.OwnerOf(ctx, req.RunID)
	if err != nil {
		return nil, true, ownerErr(err)
	}
	cred, err = actAsBot(ctx, acting, owner, req)
	return cred, true, err
}

// actAsBot asks broker for the bot's credential on behalf of owner. An
// untyped failure is the delegated authority's, and no credential at all is
// a failure too: the caller returns either as final.
func actAsBot(ctx context.Context, broker ActingBroker, owner string, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	cred, err := broker.ActingCredential(ctx, owner, req)
	if err == nil {
		if cred == nil {
			return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the Reliant bot resolved to no credential"}
		}
		return cred, nil
	}
	var ce *httpaction.CredentialError
	if errors.As(err, &ce) {
		return nil, err
	}
	return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the delegated authority failed", Err: err}
}

// namedBotCredential resolves a call that names the App's bot itself as its
// connection: an id a BotConnectionBroker owns. handled is false when the
// call names none. The bot then speaks for the call whether it reads or
// writes, which is the point of naming it: an agent whose automation acts as
// the bot reads the repository it works on as the bot, not with its owner's
// own access (owner decision, 2026-12-15).
//
// Naming the bot never makes a run act as it. The run's activation must
// already have chosen the bot (req.ActingIdentity, the run's fact, never the
// workflow's); otherwise the call is refused, and it is never made as the
// owner instead. What the bot's token may reach is the broker's (GitHub's:
// the one repository the call names, read-only for a read).
func (s *source) namedBotCredential(ctx context.Context, req httpaction.CredentialRequest) (cred httpaction.Credential, handled bool, err error) {
	bot, ok := s.botBroker(req.Connection, req.ConnectionID)
	if !ok {
		return nil, false, nil
	}
	if req.ActingIdentity != httpaction.IdentityApp {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: fmt.Sprintf("this step names the Reliant bot as its %s connection, but this run acts as its owner: set the automation to act as the Reliant bot, or remove the connection from this step", req.IntegrationID)}
	}
	if err := s.admitIntegration(ctx, req); err != nil {
		return nil, true, err
	}
	owner, err := s.resolver.OwnerOf(ctx, req.RunID)
	if err != nil {
		return nil, true, ownerErr(err)
	}
	cred, err = actAsBot(ctx, bot, owner, req)
	return cred, true, err
}

// botBroker is the delegated broker of conn when it owns connectionID as its
// bot's connection id.
func (s *source) botBroker(conn *reliantv1.ConnectionSpec, connectionID string) (BotConnectionBroker, bool) {
	if connectionID == "" {
		return nil, false
	}
	broker, ok := s.delegatedBroker(conn)
	if !ok {
		return nil, false
	}
	bot, ok := broker.(BotConnectionBroker)
	if !ok || !bot.OwnsBotConnectionID(connectionID) {
		return nil, false
	}
	return bot, true
}

// runOrgs reads the org a run belongs to. *connections.Resolver is one.
type runOrgs interface {
	RunOrgOf(ctx context.Context, runID string) (string, error)
}

// orgActingCredential resolves a call that names an org's own identity: a
// connection id an OrgActingBroker owns. handled is false when the call names
// none. The run must belong to an org, and its owner be a live member of it;
// whether that org may use the named identity is the broker's (control-plane
// checks the installation is linked to the org). Every failure is final: a
// call that named the org's identity is never made as the owner instead.
func (s *source) orgActingCredential(ctx context.Context, req httpaction.CredentialRequest) (cred httpaction.Credential, handled bool, err error) {
	if req.ConnectionID == "" {
		return nil, false, nil
	}
	broker, ok := s.delegatedBroker(req.Connection)
	if !ok {
		return nil, false, nil
	}
	org, ok := broker.(OrgActingBroker)
	if !ok || !org.OwnsConnectionID(req.ConnectionID) {
		return nil, false, nil
	}
	if err := s.admitIntegration(ctx, req); err != nil {
		return nil, true, err
	}
	orgs, ok := s.resolver.(runOrgs)
	if !ok {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "this process cannot tell which organization the run belongs to, so it cannot use an organization's connection"}
	}
	owner, err := s.resolver.OwnerOf(ctx, req.RunID)
	if err != nil {
		return nil, true, ownerErr(err)
	}
	orgID, err := orgs.RunOrgOf(ctx, req.RunID)
	if err != nil {
		return nil, true, ownerErr(err)
	}
	if orgID == "" {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "this step names an organization's GitHub connection, but the run belongs to no organization"}
	}
	switch derr := authz.OrgMemberDenial(ctx, owner, orgID); {
	case derr == nil:
	case errors.Is(derr, authz.ErrMembershipUnavailable):
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeUnavailable,
			Message: "could not check organization membership; try again", Err: derr}
	default:
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
			Message: "the run's owner is not a member of the organization whose GitHub connection this step names", Err: derr}
	}
	cred, err = org.OrgActingCredential(ctx, owner, orgID, req)
	if err == nil && cred == nil {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the organization's connection resolved to no credential"}
	}
	var ce *httpaction.CredentialError
	if err != nil && !errors.As(err, &ce) {
		return nil, true, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the delegated authority failed", Err: err}
	}
	return cred, true, err
}

// integrationPolicy is the run's org's integrations policy, for a use that
// reaches no saved connection through the resolver (whose lookup applies it
// itself): an identity a delegated authority holds, the org's or the bot's.
// *connections.Resolver is one.
type integrationPolicy interface {
	AdmitIntegration(ctx context.Context, runID, integrationID string) (context.Context, error)
}

// RunOrgOf implements Service (and httpaction.RunOrgSource).
func (s *source) RunOrgOf(ctx context.Context, runID string) (string, error) {
	if s == nil || runID == "" {
		return "", nil
	}
	orgs, ok := s.resolver.(runOrgs)
	if !ok {
		return "", nil
	}
	return orgs.RunOrgOf(ctx, runID)
}

// activationRepos reads the repository a run's activation is bound to.
// *connections.Resolver is one.
type activationRepos interface {
	ActivationRepositoryOf(ctx context.Context, runID string) (string, error)
}

// ActivationRepositoryOf implements Service (and
// httpaction.ActivationRepositorySource).
func (s *source) ActivationRepositoryOf(ctx context.Context, runID string) (string, error) {
	if s == nil || runID == "" {
		return "", nil
	}
	repos, ok := s.resolver.(activationRepos)
	if !ok {
		return "", nil
	}
	return repos.ActivationRepositoryOf(ctx, runID)
}

// AdmitIntegration implements Service (and httpaction.IntegrationGate).
func (s *source) AdmitIntegration(ctx context.Context, runID, integrationID string) (context.Context, error) {
	if s == nil {
		return ctx, nil
	}
	gate, ok := s.resolver.(integrationPolicy)
	if !ok || runID == "" {
		return ctx, nil
	}
	ctx, err := gate.AdmitIntegration(ctx, runID, integrationID)
	if err != nil {
		return ctx, mapError(err)
	}
	return ctx, nil
}

// admitIntegration refuses req when the run's org's policy does not allow its
// integration (org-policies §4.3), and lets it through when the resolver
// cannot judge (a fake without the method). A use the action runner already
// judged is refused alike and not counted again.
func (s *source) admitIntegration(ctx context.Context, req httpaction.CredentialRequest) error {
	_, err := s.AdmitIntegration(ctx, req.RunID, req.IntegrationID)
	return err
}

// ownerErr is a failure to read a run's owner or org as a credential error.
func ownerErr(err error) error {
	var ce *connections.Error
	if errors.As(err, &ce) {
		return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: ce.Message, Err: err}
	}
	return &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "could not resolve the run owner", Err: err}
}

func noBotIdentity(req httpaction.CredentialRequest) error {
	return &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition,
		Message: fmt.Sprintf("this automation writes to %s as the Reliant bot, which this deployment cannot provide: configure the GitHub App, or set the automation to write as its owner", req.IntegrationID)}
}

// UsableIntegrations implements Service.
func (s *source) UsableIntegrations(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]bool, error) {
	access, err := s.IntegrationAccess(ctx, runID, integrations)
	usable := map[string]bool{}
	for id, a := range access {
		if a == httpaction.AccessUsable {
			usable[id] = true
		}
	}
	return usable, err
}

// IntegrationAccess implements Service.
func (s *source) IntegrationAccess(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error) {
	if s == nil || s.resolver == nil || len(integrations) == 0 {
		return map[string]httpaction.Access{}, nil
	}
	refs := make([]connections.Ref, 0, len(integrations))
	for id, spec := range integrations {
		refs = append(refs, refFor("", id, spec))
	}
	results, err := s.resolver.Usable(ctx, connections.CallSite{RunID: runID, Placement: connections.PlacementServer}, refs)
	if err != nil {
		return map[string]httpaction.Access{}, mapError(err)
	}
	return s.accessOf(ctx, integrations, results, func() (string, error) { return s.resolver.OwnerOf(ctx, runID) }), nil
}

// IntegrationAccessBy implements Service.
func (s *source) IntegrationAccessBy(ctx context.Context, userID, orgID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error) {
	if s == nil || s.resolver == nil || userID == "" {
		return map[string]httpaction.Access{}, nil
	}
	results := make(map[connections.Ref]error, len(integrations))
	for id, spec := range integrations {
		ref := refFor("", id, spec)
		results[ref] = s.resolver.UsableBy(ctx, userID, orgID, ref)
	}
	return s.accessOf(ctx, integrations, results, func() (string, error) { return userID, nil }), nil
}

// accessOf is whether a call to each of integrations could find a credential,
// given the resolver's answer for its default connection: that connection,
// else, when there is none at all, the delegated authority's for the owner.
func (s *source) accessOf(ctx context.Context, integrations map[string]*reliantv1.ConnectionSpec, results map[connections.Ref]error, ownerOf func() (string, error)) map[string]httpaction.Access {
	access := make(map[string]httpaction.Access, len(results))
	for ref, err := range results {
		id := ref.IntegrationID
		access[id] = accessFor(mapError(err))
		// Only "there is none" asks the authority: a policy's refusal does not.
		if access[id] != httpaction.AccessNotConnected {
			continue
		}
		broker, ok := s.delegatedBroker(integrations[id])
		if !ok {
			continue
		}
		owner, err := ownerOf()
		if err != nil {
			access[id] = httpaction.AccessUnknown
			continue
		}
		cred, err := broker.Credential(ctx, owner)
		if err == nil && cred == nil {
			access[id] = httpaction.AccessUnknown
			continue
		}
		access[id] = accessFor(err)
	}
	return access
}

// accessFor is what a failure to obtain a credential says of the connection.
// One that says nothing of it (a timeout, an authority that did not answer) is
// AccessUnknown.
func accessFor(err error) httpaction.Access {
	if err == nil {
		return httpaction.AccessUsable
	}
	var ce *httpaction.CredentialError
	if !errors.As(err, &ce) {
		return httpaction.AccessUnknown
	}
	switch {
	case ce.Reason == connections.ReasonIntegrationNotAllowed:
		return httpaction.AccessNotAllowed
	case ce.Code == httpaction.CodeNeedsReauth, ce.Reason == connections.ReasonMissingScopes:
		return httpaction.AccessNeedsReconnect
	case ce.Code == httpaction.CodeFailedPrecondition:
		return httpaction.AccessNotConnected
	}
	return httpaction.AccessUnknown
}

// UsableConnections implements Service.
func (s *source) UsableConnections(ctx context.Context, runID string, named map[string]string) (map[string]bool, error) {
	usable := map[string]bool{}
	if s == nil || s.resolver == nil || len(named) == 0 {
		return usable, nil
	}
	var saved []connections.Ref
	var firstErr error
	for integrationID, connectionID := range named {
		if connectionID == "" {
			continue
		}
		ok, handled, err := s.orgActingUsable(ctx, runID, integrationID, connectionID)
		if !handled {
			ok, handled, err = s.namedBotUsable(ctx, runID, integrationID, connectionID)
		}
		if handled {
			usable[integrationID] = ok
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		saved = append(saved, connections.Ref{ConnectionID: connectionID, IntegrationID: integrationID})
	}
	if len(saved) == 0 {
		return usable, firstErr
	}
	results, err := s.resolver.Usable(ctx, connections.CallSite{RunID: runID, Placement: connections.PlacementServer}, saved)
	if err != nil {
		return usable, mapError(err)
	}
	for _, ref := range saved {
		// No fall-back: a named connection that is not usable leaves its
		// integration's tools withheld, never offered on the owner's default
		// or a delegated authority's credential.
		usable[ref.IntegrationID] = results[ref] == nil
	}
	return usable, firstErr
}

// orgActingUsable answers UsableConnections for a connection id an org's
// delegated identity owns (orgActingCredential's case): the run must belong
// to an org its owner is a live member of. handled is false for any other id.
// Whether the org has the identity linked, and its integrations policy, are
// judged when a call is made, as for the delegated fall-back
// UsableIntegrations reports: asking the broker here would mint a token every
// turn.
func (s *source) orgActingUsable(ctx context.Context, runID, integrationID, connectionID string) (usable, handled bool, err error) {
	broker, ok := s.delegatedBroker(namedconn.Spec(integrationID))
	if !ok {
		return false, false, nil
	}
	org, ok := broker.(OrgActingBroker)
	if !ok || !org.OwnsConnectionID(connectionID) {
		return false, false, nil
	}
	orgs, ok := s.resolver.(runOrgs)
	if !ok {
		return false, true, nil
	}
	owner, err := s.resolver.OwnerOf(ctx, runID)
	if err != nil {
		return false, true, ownerErr(err)
	}
	orgID, err := orgs.RunOrgOf(ctx, runID)
	if err != nil {
		return false, true, ownerErr(err)
	}
	if orgID == "" || authz.OrgMemberDenial(ctx, owner, orgID) != nil {
		return false, true, nil
	}
	return true, true, nil
}

// namedBotUsable answers UsableConnections for the App's bot named as a
// connection (namedBotCredential's case): usable when this process has the
// broker that can be it and the run has an owner to act for. handled is
// false for any other id. Whether the run acts as the bot, the integrations
// policy and the mint itself are judged when a call is made, which says what
// to fix; asking the broker here would mint a token every turn.
func (s *source) namedBotUsable(ctx context.Context, runID, integrationID, connectionID string) (usable, handled bool, err error) {
	if _, ok := s.botBroker(namedconn.Spec(integrationID), connectionID); !ok {
		return false, false, nil
	}
	if _, err := s.resolver.OwnerOf(ctx, runID); err != nil {
		return false, true, ownerErr(err)
	}
	return true, true, nil
}

// ForTrigger implements Service.
func (s *source) ForTrigger(ctx context.Context, triggerID string) (httpaction.Credential, error) {
	if s == nil || s.resolver == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "connections are not available in this process"}
	}
	resolved, err := s.resolver.ForTrigger(ctx, connections.TriggerSite{TriggerID: triggerID, Placement: connections.PlacementServer})
	if err != nil {
		return nil, mapError(err)
	}
	return credential{r: resolved}, nil
}

// delegatedBroker returns the registered broker the integration's connection
// spec names, if any, when it stands in for the whole integration: a scoped
// one (manifest.ScopedDelegated) serves only the actions it covers, so it is
// never an identity, a bot, or what makes an integration usable.
func (s *source) delegatedBroker(conn *reliantv1.ConnectionSpec) (DelegatedBroker, bool) {
	m, ok := manifest.Method(conn, manifest.AuthDelegated)
	if !ok || manifest.ScopedDelegated(m) {
		return nil, false
	}
	return s.Broker(m.GetDelegated().GetBroker())
}

// delegatedBrokerFor returns the registered broker the integration's
// connection spec names, if it serves a call needing required
// (manifest.DelegatedServes): an unscoped broker serves every call, a scoped
// one only an action whose required scopes it grants. Anything else resolves
// as though the integration declared no delegated method.
func (s *source) delegatedBrokerFor(conn *reliantv1.ConnectionSpec, required []string) (DelegatedBroker, bool) {
	m, ok := manifest.Method(conn, manifest.AuthDelegated)
	if !ok || !manifest.DelegatedServes(m, required) {
		return nil, false
	}
	return s.Broker(m.GetDelegated().GetBroker())
}

// preferredBroker returns the integration's broker when the call names no
// connection and the broker is a PreferredBroker that asks to go first.
func (s *source) preferredBroker(req httpaction.CredentialRequest) (DelegatedBroker, bool) {
	if req.ConnectionID != "" {
		return nil, false
	}
	broker, ok := s.delegatedBrokerFor(req.Connection, req.RequiredScopes)
	if !ok {
		return nil, false
	}
	p, ok := broker.(PreferredBroker)
	return broker, ok && p.PreferredOverSavedConnections()
}

func (s *source) delegated(ctx context.Context, req httpaction.CredentialRequest, broker DelegatedBroker) (httpaction.Credential, error) {
	owner, err := s.resolver.OwnerOf(ctx, req.RunID)
	if err != nil {
		var ce *connections.Error
		if errors.As(err, &ce) {
			return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: ce.Message, Err: err}
		}
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "could not resolve the run owner", Err: err}
	}
	scoped, ok := broker.(OrgScopedBroker)
	if !ok {
		return brokerCredential(ctx, broker, owner, req.RequiredScopes)
	}
	// The run's org, so the credential reads what the run belongs to and not
	// whatever the owner's default org is. A process that cannot tell asks
	// for the owner's default org, which they are a member of.
	orgID := ""
	if orgs, ok := s.resolver.(runOrgs); ok {
		if orgID, err = orgs.RunOrgOf(ctx, req.RunID); err != nil {
			return nil, ownerErr(err)
		}
	}
	if byCall, ok := broker.(CallScopedBroker); ok {
		return finalBrokerCredential(byCall.CallCredential(ctx, owner, orgID, req.RequiredScopes))
	}
	return finalBrokerCredential(scoped.OrgCredential(ctx, owner, orgID))
}

// brokerCredential is broker's credential for owner where there is no run:
// their default org's, for a call needing required.
func brokerCredential(ctx context.Context, broker DelegatedBroker, owner string, required []string) (httpaction.Credential, error) {
	if byCall, ok := broker.(CallScopedBroker); ok {
		return finalBrokerCredential(byCall.CallCredential(ctx, owner, "", required))
	}
	return finalBrokerCredential(broker.Credential(ctx, owner))
}

// finalBrokerCredential is a broker's answer as the source returns it: any
// error a *httpaction.CredentialError, and never a nil credential.
func finalBrokerCredential(cred httpaction.Credential, err error) (httpaction.Credential, error) {
	if err == nil && cred == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the delegated authority returned no credential"}
	}
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) {
			return nil, err
		}
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "the delegated authority failed", Err: err}
	}
	return cred, nil
}

// refFor is the connections.Ref of a use of integrationID: through the
// integration its connection spec's `use` names, with the scopes it needs on
// that grant, when it declares one.
func refFor(connectionID, integrationID string, spec *reliantv1.ConnectionSpec) connections.Ref {
	ref := connections.Ref{ConnectionID: connectionID, IntegrationID: integrationID}
	if use := spec.GetUse(); use.GetIntegration() != "" {
		ref.Via, ref.RequiredScopes = use.GetIntegration(), connections.NewScopes(use.GetScopes()...)
	}
	return ref
}

// isNoConnection reports whether err means the owner has no usable saved
// connection, so a delegated authority may stand in. A connection that exists
// but lacks a scope the use needs is not that: the fix is allowing access.
func isNoConnection(err error) bool {
	var ce *connections.Error
	return errors.As(err, &ce) && ce.Code == connections.CodeFailedPrecondition &&
		ce.Reason != connections.ReasonMissingScopes && !errors.Is(err, connections.ErrDaemonPlacement)
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	var ce *connections.Error
	if !errors.As(err, &ce) {
		return &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "could not resolve the connection"}
	}
	code := httpaction.CodeInternal
	switch ce.Code {
	case connections.CodeFailedPrecondition:
		code = httpaction.CodeFailedPrecondition
	case connections.CodeNeedsReauth:
		code = httpaction.CodeNeedsReauth
	case connections.CodeUnavailable:
		code = httpaction.CodeUnavailable
	case connections.CodeNotFound:
		code = httpaction.CodeNotFound
	case connections.CodeInvalidArgument:
		code = httpaction.CodeInvalidArgument
	}
	return &httpaction.CredentialError{Code: code, Message: ce.Message, Err: err, Reason: ce.Reason}
}

// ForUser implements Service.
func (s *source) ForUser(userID string) httpaction.CredentialSource {
	return userSource{s: s, userID: userID}
}

// userSource authenticates one user's own reads.
type userSource struct {
	s      *source
	userID string
}

func (u userSource) Credential(ctx context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	if u.s == nil || u.s.resolver == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "connections are not available in this process"}
	}
	if u.userID == "" {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "no user to resolve a connection for"}
	}
	if !req.ServerPlaced {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: connections.ErrDaemonPlacement.Error(), Err: connections.ErrDaemonPlacement}
	}
	// A listing reads. A write through this door would carry the caller's
	// credential with nothing of a run's audit around it, so it is refused
	// here as well as where the manifest is loaded.
	if req.Mutates {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInvalidArgument, Message: fmt.Sprintf("%s/%s changes external state, which a picker never does", req.IntegrationID, req.ActionID)}
	}
	if broker, ok := u.s.preferredBroker(req); ok {
		return brokerCredential(ctx, broker, u.userID, req.RequiredScopes)
	}
	resolved, err := u.s.resolver.ForUser(ctx, u.userID, refFor(req.ConnectionID, req.IntegrationID, req.Connection))
	if err == nil {
		return credential{r: resolved}, nil
	}
	if req.ConnectionID == "" && isNoConnection(err) {
		if broker, ok := u.s.delegatedBrokerFor(req.Connection, req.RequiredScopes); ok {
			return brokerCredential(ctx, broker, u.userID, req.RequiredScopes)
		}
	}
	return nil, mapError(err)
}
