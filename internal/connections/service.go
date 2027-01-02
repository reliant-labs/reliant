// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/vault"
)

// APIKeyKind picks the shape of a pasted credential.
type APIKeyKind int

const (
	APIKeyKindAPIKey APIKeyKind = iota + 1
	APIKeyKindBasic
)

const maxNameLen = 100
const maxSecretLen = 8 << 10

// serviceStore is what Service needs from persistence.
type serviceStore interface {
	tokenStore
	auditSink
	brokerStore
	GetConnection(ctx context.Context, userID, id string) (*core.Connection, error)
	ListConnections(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
	ListOwnedConnections(ctx context.Context, owner core.ConnectionOwner, integrationID string) ([]*core.Connection, error)
	RenameOwnedConnection(ctx context.Context, owner core.ConnectionOwner, id, name string, ev core.ConnectionEvent) error
	SetDefaultOwnedConnection(ctx context.Context, owner core.ConnectionOwner, id string, ev core.ConnectionEvent) error
	SoftDeleteOwnedConnection(ctx context.Context, owner core.ConnectionOwner, id string, ev core.ConnectionEvent) error
	RecordOwnedTestResult(ctx context.Context, owner core.ConnectionOwner, id, accountLabel, senderID string) error
	QueryConnectionEvents(ctx context.Context, f core.ConnectionEventFilter) ([]core.ConnectionEvent, error)
	OwnedConnectionExists(ctx context.Context, owner core.ConnectionOwner, id string) (bool, error)
	RenameConnection(ctx context.Context, userID, id, name string, ev core.ConnectionEvent) error
	SetDefaultConnection(ctx context.Context, userID, id string, ev core.ConnectionEvent) error
	DeleteConnection(ctx context.Context, userID, id string, ev core.ConnectionEvent) error
}

// Service is the business logic behind ConnectionService. Every method takes
// the caller's user id explicitly and every store call carries it, so a
// connection that is not the caller's is indistinguishable from a missing one.
type Service struct {
	store     serviceStore
	vault     Sealer
	providers *Registry
	tokens    *TokenSource
	broker    *Broker
	doer      HTTPDoer
	delegated DelegatedAvailable
	// orgConnections lets an org's owners and admins create and reconnect
	// org-owned connections (WithOrgConnections, org.go).
	orgConnections bool
	// minter mints and revokes the Reliant access tokens an api_key method
	// with reliant_token is filled with (WithTokenMinter, reliant_token.go);
	// nil on a deployment that cannot mint at all. mintAuthority is the
	// normalized public origin its tokens are accepted at (mintsFor).
	minter        TokenMinter
	mintAuthority string
	// testGate decides whether Test may read a connection's secret at all.
	// Nil is refuseTest. Only tests in this package set it.
	testGate func(*core.Connection) error
	// now and unpinnedAfter judge a create without allowed hosts by the same
	// deadline the resolver judges a legacy connection's use by.
	now           func() time.Time
	unpinnedAfter string
}

// NewService wires the service.
func NewService(store serviceStore, v Sealer, providers *Registry, tokens *TokenSource, broker *Broker, doer HTTPDoer) *Service {
	if doer == nil {
		doer = NewHTTPClient()
	}
	return &Service{store: store, vault: v, providers: providers, tokens: tokens, broker: broker, doer: doer, now: time.Now, unpinnedAfter: UnpinnedRefuseAfter}
}

// WithDelegated tells the service which delegated brokers this deployment
// wires, so ListIntegrations reports them available. The api-server holds no
// brokers (credentials resolve on the worker); it is told by configuration.
func (s *Service) WithDelegated(fn DelegatedAvailable) *Service {
	s.delegated = fn
	return s
}

// Integration is one entry of the integration catalog.
type Integration struct {
	ID, DisplayName string
	// Methods are the ways to connect, in manifest order (most preferred
	// first), each with whether this deployment can offer it.
	Methods []MethodStatus
	// Params are the non-secret settings a new connection asks for.
	Params []*reliantv1.ConnectionParam
	// ConnectsThrough is the integration whose connection this one uses
	// (connection.use: "google" for google_drive); "" for one with
	// connections of its own. Such an integration has no Methods: it is
	// connected by connecting, or adding scopes to, ConnectsThrough.
	ConnectsThrough string
	// RequiredScopes are the scopes it needs on ConnectsThrough's grant.
	RequiredScopes []string
	// Feature is the gated feature the integration exists for
	// (IntegrationManifest.feature); "" for every org. The caller hides an
	// integration whose feature the viewer is not entitled to.
	Feature string
	// RequiresAllowedHosts is true when a pasted-credential connection must
	// name the hosts its credential may be sent to (CreateAPIKeyParams.AllowedHosts).
	RequiresAllowedHosts bool
	// ActionAuthorities are the delegated methods that declare the scopes
	// they grant (manifest.ScopedDelegated): not ways to connect, so not in
	// Methods, but what authenticates each action whose required scopes they
	// cover (manifest.DelegatedServes), with whether this deployment serves
	// them.
	ActionAuthorities []ActionAuthority
}

// ActionAuthority is a scoped delegated method: its status, and the method,
// for manifest.DelegatedServes.
type ActionAuthority struct {
	Status MethodStatus
	Method *reliantv1.AuthMethod
}

// Serves reports whether the authority serves an action needing required.
func (a ActionAuthority) Serves(required []string) bool {
	return manifest.DelegatedServes(a.Method, required)
}

// ListIntegrations returns every integration that declares auth, with each
// method's availability, then every integration that connects through
// another's grant (connection.use), with the integration it uses and the
// scopes it needs. An unconfigured method is listed, with an operator reason,
// rather than hidden.
func (s *Service) ListIntegrations() []Integration {
	var out []Integration
	for _, p := range s.providers.List() {
		in := Integration{ID: p.ID, DisplayName: p.DisplayName, Params: p.spec.GetConnectionParams(), Feature: p.Feature, RequiresAllowedHosts: p.RequiresAllowedHosts()}
		for _, a := range p.spec.GetAuth() {
			if manifest.ScopedDelegated(a) {
				in.ActionAuthorities = append(in.ActionAuthorities, ActionAuthority{Status: p.methodStatus(manifest.AuthKind(a), s.delegated), Method: a})
				continue
			}
			st := p.methodStatus(manifest.AuthKind(a), s.delegated)
			if st.Kind == MethodAPIKey && s.mintsFor(p) {
				st.ReliantMints = true
			}
			in.Methods = append(in.Methods, st)
		}
		out = append(out, in)
	}
	for _, c := range s.providers.Consumers() {
		if _, ok := s.providers.Get(c.Owner); !ok {
			// Nothing to connect through: listing it would offer a
			// connection that cannot be made.
			continue
		}
		out = append(out, Integration{
			ID: c.ID, DisplayName: c.DisplayName, ConnectsThrough: c.Owner,
			RequiredScopes: append([]string(nil), c.Scopes...), Feature: c.Feature,
		})
	}
	return out
}

// IntegrationPolicy is how an org's policy treats one integration in the
// org's runs (control-plane docs/design/org-policies.md §4.3).
type IntegrationPolicy struct {
	// Allowed is false when the policy does not admit the integration.
	Allowed bool
	// Enforced is true when a use it does not admit is refused; false while
	// the rule, or the platform's switch, only counts it (audit).
	Enforced bool
	// Version is the policy version the answer comes from.
	Version int64
}

// OrgIntegrationPolicies answers, for a live member of orgID, how orgID's
// policy treats each of integrationIDs, so a picker can mark one "not allowed
// in <org>" instead of letting someone build a workflow that cannot run. An
// integration the policy does not govern is absent. The answer is advisory:
// a policy that cannot be read right now answers nothing (and every use is
// still judged where it happens), and the point switched off governs nothing.
func (s *Service) OrgIntegrationPolicies(ctx context.Context, userID, orgID string, integrationIDs []string) (map[string]IntegrationPolicy, error) {
	if err := authz.OrgMemberDenial(ctx, userID, orgID); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, &Error{Code: CodeUnavailable, Message: "could not check organization membership; try again", Err: err}
		}
		return nil, &Error{Code: CodePermissionDenied, Message: "you are not a member of that organization", Err: err}
	}
	out := map[string]IntegrationPolicy{}
	if orgpolicy.EnforcementOf(orgpolicy.PointIntegrations) == orgpolicy.EnforcementOff {
		return out, nil
	}
	pol, err := orgpolicy.For(ctx, orgID)
	if err != nil {
		logging.WarnContext(ctx, "connections: the organization's policy cannot be read; integrations are listed unmarked", "org_id", orgID, "error", err)
		return out, nil
	}
	for _, id := range integrationIDs {
		adm := orgpolicy.IntegrationAdmission(pol.Doc, id)
		if !adm.Governed {
			continue
		}
		out[id] = IntegrationPolicy{Allowed: adm.Admitted, Enforced: orgpolicy.Enforced(orgpolicy.PointIntegrations, adm.Mode), Version: pol.Version}
	}
	return out, nil
}

func (s *Service) List(ctx context.Context, userID, integrationID string) ([]*core.Connection, error) {
	cs, err := s.store.ListConnections(ctx, userID, integrationID)
	return cs, mapStoreErr(err)
}

// ListOrg returns orgID's own connections (owner_kind org), of one
// integration when integrationID is set, to a live member of orgID. They are
// the org's accounts, which any member may name in that org's runs
// (org-sharing.md §7.3); they carry no secret, as no listing does.
func (s *Service) ListOrg(ctx context.Context, userID, orgID, integrationID string) ([]*core.Connection, error) {
	if err := authz.OrgMemberDenial(ctx, userID, orgID); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, &Error{Code: CodeUnavailable, Message: "could not check organization membership; try again", Err: err}
		}
		return nil, &Error{Code: CodePermissionDenied, Message: "you are not a member of that organization", Err: err}
	}
	cs, err := s.store.ListOwnedConnections(ctx, core.OrgConnectionOwner(orgID), integrationID)
	return cs, mapStoreErr(err)
}

func (s *Service) Get(ctx context.Context, userID, id string) (*core.Connection, error) {
	c, err := s.store.GetConnection(ctx, userID, id)
	return c, mapStoreErr(err)
}

// CreateAPIKeyParams is a pasted credential.
type CreateAPIKeyParams struct {
	UserID        string
	IntegrationID string
	Name          string
	Kind          APIKeyKind
	Fields        map[string]string
	// Params are the integration's connection_params (not secret).
	Params map[string]string
	// OrgID, when set, makes it a connection of that organization, which
	// UserID must be an owner or admin of (org.go); "" is UserID's own.
	OrgID string
	// AllowedHosts are the hosts the credential may be sent to, normalized
	// (see hostlist), for an integration that requires them, and refused for
	// any other. Leaving them out for an integration that requires them is
	// the deprecated shape of clients older than allowed_hosts: it creates a
	// legacy unpinned connection (judgeUnpinnedCreate).
	AllowedHosts []string
}

// judgeUnpinnedCreate handles a create without allowed hosts for an
// integration that requires them, the request older clients still send
// (semver v1: it keeps working). The connection is the legacy kind, held to
// the host its call starts at and judged by UnpinnedRefuseAfter on each use;
// once that deadline has passed such a connection could not be used, so the
// create is refused with the same reason.
func (s *Service) judgeUnpinnedCreate(ctx context.Context, prov *Provider) error {
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	refuse, scheduled := unpinnedRefusal(s.unpinnedAfter, now())
	if refuse {
		return &Error{
			Code: CodeInvalidArgument, Reason: ReasonUnpinnedExpired,
			Message: prov.DisplayName + " needs allowed_hosts: the hosts this credential may be sent to",
		}
	}
	when := "no refusal date is set yet"
	if scheduled {
		when = "its uses are refused after " + s.unpinnedAfter
	}
	slog.WarnContext(ctx, "deprecated: connection created without allowed hosts; "+when,
		"integration_id", prov.ID)
	return nil
}

// CreateAPIKey saves an api_key or basic connection for a catalog integration
// that declares that method. The values are sealed and never returned.
func (s *Service) CreateAPIKey(ctx context.Context, p CreateAPIKeyParams) (*core.Connection, error) {
	conn, err := s.insertAPIKey(ctx, p, nil)
	if err != nil {
		return nil, err
	}
	created, err := s.store.GetOwnedConnection(ctx, conn.Owner(), conn.ID)
	return created, mapStoreErr(err)
}

// insertAPIKey validates and saves the connection CreateAPIKey describes,
// recording mintedTokenID as the access token Reliant minted to be the
// credential (CreateReliantToken; nil for a pasted one). It returns the
// connection as inserted: an error means nothing was saved, which is what
// CreateReliantToken's compensation turns on.
func (s *Service) insertAPIKey(ctx context.Context, p CreateAPIKeyParams, mintedTokenID *string) (*core.Connection, error) {
	prov, ok := s.providers.Get(p.IntegrationID)
	if !ok {
		return nil, newError(CodeInvalidArgument, "unknown integration %q", p.IntegrationID)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return nil, newError(CodeInvalidArgument, "name is required and at most %d characters", maxNameLen)
	}
	params, err := prov.checkParams(p.Params)
	if err != nil {
		return nil, err
	}
	hosts, err := prov.checkAllowedHosts(p.AllowedHosts)
	if err != nil {
		return nil, err
	}
	if hosts == nil && prov.RequiresAllowedHosts() {
		if err := s.judgeUnpinnedCreate(ctx, prov); err != nil {
			return nil, err
		}
	}

	id := uuidConnID()
	conn := &core.Connection{
		ID: id, OwnerKind: core.ConnectionOwnerUser, UserID: p.UserID, IntegrationID: p.IntegrationID,
		Name: name, Status: core.ConnectionStatusActive, Scopes: []string{}, Params: params,
		AccessMode: core.ConnectionAccessOwner, MintedTokenID: mintedTokenID,
	}
	if hosts != nil {
		conn.AllowedHosts, conn.AccessMode = hosts, core.ConnectionAccessGrants
	}
	if p.OrgID != "" {
		if !s.orgConnections {
			return nil, errOrgConnectionsDisabled()
		}
		if err := requireOrgAdmin(ctx, p.UserID, p.OrgID); err != nil {
			return nil, err
		}
		// user_id stays the admin who created it: attribution, never
		// ownership (core.Connection.Owner).
		org := p.OrgID
		conn.OwnerKind, conn.OrgID = core.ConnectionOwnerOrg, &org
	}
	var plain []plainField
	switch p.Kind {
	case APIKeyKindAPIKey:
		m, ok := prov.Method(MethodAPIKey)
		if !ok {
			return nil, newError(CodeInvalidArgument, "%s does not accept an API key", prov.DisplayName)
		}
		key := p.Fields["api_key"]
		if key == "" || len(key) > maxSecretLen || strings.ContainsAny(key, "\x00\r\n") {
			return nil, newError(CodeInvalidArgument, "fields.api_key is required")
		}
		if err := onlyFields(p.Fields, "api_key", "header"); err != nil {
			return nil, err
		}
		if openAPIKeyPlacement(m.GetApiKey()) {
			header := p.Fields["header"]
			if header == "" {
				header = DefaultAPIKeyHeader
			}
			if !ValidAPIKeyHeader(header) {
				return nil, newError(CodeInvalidArgument, "fields.header must be one of bearer, x-api-key, api-key, x-auth-token")
			}
			conn.AuthHeader = &header
		} else if p.Fields["header"] != "" {
			return nil, newError(CodeInvalidArgument, "%s decides where its API key goes; fields.header is not accepted", prov.DisplayName)
		}
		conn.AuthKind = core.ConnectionAuthAPIKey
		plain = []plainField{{core.SecretFieldAPIKey, key}}
	case APIKeyKindBasic:
		m, ok := prov.Method(MethodBasic)
		if !ok {
			return nil, newError(CodeInvalidArgument, "%s does not accept a username and password", prov.DisplayName)
		}
		user, pass := p.Fields["username"], p.Fields["password"]
		if up := m.GetBasic().GetUsernameParam(); up != "" {
			if user != "" {
				return nil, newError(CodeInvalidArgument, "%s takes the username from %s; fields.username is not accepted", prov.DisplayName, up)
			}
			user = params[up]
		}
		if err := onlyFields(p.Fields, "username", "password"); err != nil {
			return nil, err
		}
		if user == "" || pass == "" || len(user) > maxSecretLen || len(pass) > maxSecretLen {
			return nil, newError(CodeInvalidArgument, "fields.username and fields.password are required")
		}
		if strings.ContainsRune(user, 0) || strings.ContainsRune(pass, 0) || strings.Contains(user, ":") {
			return nil, newError(CodeInvalidArgument, "username may not contain ':' and neither value may contain NUL")
		}
		conn.AuthKind = core.ConnectionAuthBasic
		plain = []plainField{{core.SecretFieldAPIKey, user}, {core.SecretFieldPassword, pass}}
	default:
		return nil, newError(CodeInvalidArgument, "kind must be api_key or basic")
	}

	// An integration whose events route by account (Twilio) delivers an
	// event only to connections that record its account, so that account
	// must be the one the provider names for this credential — never one the
	// user merely typed. Probe before anything is stored: a credential the
	// provider refuses is a form error, not a connection that silently
	// never receives anything.
	if prov.RoutesByAccount() {
		who, err := s.identifyPasted(ctx, prov, conn, plain)
		if err != nil {
			return nil, err
		}
		conn.ExternalAccountID = &who.ExternalAccountID
		if who.AccountLabel != "" {
			conn.AccountLabel = &who.AccountLabel
		}
		if who.SenderID != "" {
			conn.SenderID = &who.SenderID
		}
	}

	// Only a pasted credential is ever grants-mode: an OAuth connection's
	// refreshes are not audited. CreateAPIKey is the one place that sets it.
	if conn.AccessMode == core.ConnectionAccessGrants && conn.AuthKind != core.ConnectionAuthAPIKey && conn.AuthKind != core.ConnectionAuthBasic {
		return nil, &Error{Code: CodeInternal, Message: "grants access is for api_key and basic connections only"}
	}

	secrets := make([]core.ConnectionSecret, 0, len(plain))
	for _, f := range plain {
		ct, err := s.vault.Seal(ctx, tenantOf(conn), []byte(f.value), PinnedSecretAAD(id, f.field, conn.AllowedHosts))
		if err != nil {
			return nil, &Error{Code: CodeInternal, Message: "sealing credential", Err: err}
		}
		keyID, err := vault.KeyIDOf(ct)
		if err != nil {
			return nil, &Error{Code: CodeInternal, Message: "reading key id", Err: err}
		}
		secrets = append(secrets, core.ConnectionSecret{ConnectionID: id, Field: f.field, VaultKeyID: keyID, Ciphertext: ct})
	}
	if err := s.store.CreateConnection(ctx, conn, secrets, userEvent(core.ConnectionEventCreated, p.UserID)); err != nil {
		return nil, mapStoreErr(err)
	}
	return conn, nil
}

func (s *Service) Rename(ctx context.Context, userID, id, name string) (*core.Connection, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return nil, newError(CodeInvalidArgument, "name is required and at most %d characters", maxNameLen)
	}
	if err := s.store.RenameConnection(ctx, userID, id, name, userEvent(core.ConnectionEventRenamed, userID)); err != nil {
		return nil, mapStoreErr(err)
	}
	return s.Get(ctx, userID, id)
}

func (s *Service) SetDefault(ctx context.Context, userID, id string) (*core.Connection, error) {
	if err := s.store.SetDefaultConnection(ctx, userID, id, userEvent(core.ConnectionEventDefaultChanged, userID)); err != nil {
		return nil, mapStoreErr(err)
	}
	return s.Get(ctx, userID, id)
}

// Delete revokes at the provider where an API exists (best effort: a failure
// never blocks the delete, because a user must always be able to remove a
// credential), then soft-deletes the row and destroys its ciphertext, then
// revokes the access token Reliant minted to be the credential, if it did
// (best effort too).
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	conn, err := s.store.GetConnection(ctx, userID, id)
	if err != nil {
		return mapStoreErr(err)
	}
	if prov, ok := s.providers.Get(conn.IntegrationID); ok && conn.AuthKind == core.ConnectionAuthOAuth2 {
		if tok, err := s.tokens.Token(ctx, conn.UserID, conn.ID); err == nil {
			prov.revokeConnection(ctx, s.doer, conn, tok)
		}
	}
	if err := s.store.DeleteConnection(ctx, userID, id, userEvent(core.ConnectionEventDeleted, userID)); err != nil {
		return mapStoreErr(err)
	}
	s.tokens.Forget(id)
	// After the delete, so a delete that fails leaves a working connection.
	s.revokeMintedToken(ctx, conn)
	return nil
}

// TestResult is the outcome of a probe.
type TestResult struct {
	OK           bool
	Probed       bool
	AccountLabel string
	ErrorClass   string
}

// Test runs the integration's identity probe with the live (refreshed if need
// be) credential and records the account label. An integration that declares
// no probe can only prove that the stored secret opens.
func (s *Service) Test(ctx context.Context, userID, id string) (*TestResult, error) {
	return s.test(ctx, userID, core.UserConnectionOwner(userID), id)
}

// test is Test for owner's connection, run by userID. A connection that is
// audited fail-closed is audited here too: its "used" row is written before
// the secret is read, and its probe request writes a "sent" row before the
// credential is applied, exactly as a run's use of it does.
func (s *Service) test(ctx context.Context, userID string, owner core.ConnectionOwner, id string) (*TestResult, error) {
	conn, err := s.store.GetOwnedConnection(ctx, owner, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	// First, before the audit and before the secret is read: a grants-mode or
	// host-pinned connection is not tested until the grant check exists.
	gate := refuseTest
	if s.testGate != nil {
		gate = s.testGate
	}
	if err := gate(conn); err != nil {
		return nil, err
	}
	if err := auditPreflight(conn); err != nil {
		return nil, err
	}
	probeUse := core.ConnectionEvent{UserID: userID, Actor: ActorUser(userID)}
	if err := auditUseBeforeToken(ctx, s.store, conn, probeUse); err != nil {
		return nil, err
	}
	secret, _, err := s.tokens.token(ctx, owner, id)
	if err != nil {
		switch CodeOf(err) {
		case CodeNeedsReauth:
			return &TestResult{ErrorClass: "needs_reauth"}, nil
		case CodeUnavailable:
			return &TestResult{ErrorClass: "unreachable"}, nil
		}
		return nil, err
	}
	prov, ok := s.providers.Get(conn.IntegrationID)
	if !ok || !prov.HasProbe() {
		return &TestResult{OK: true}, nil
	}
	auth, err := authenticatorFor(prov, conn)
	if err != nil {
		return nil, err
	}
	audit := newResolvedAudit(s.store, conn, probeUse)
	var auditErr error
	who, perr := prov.identify(ctx, statusRecordingDoer{s.doer}, conn.Params, func(r *http.Request) error {
		if auditErr = audit.sent(r); auditErr != nil {
			return auditErr
		}
		if err := auth.Apply(r, secret, NewRedactor()); err != nil {
			audit.sendFailed(r)
			return err
		}
		return nil
	})
	if auditErr != nil {
		return nil, auditErr
	}
	if perr != nil {
		var pe *probeError
		class := "unreachable"
		if errors.As(perr, &pe) {
			class = pe.class
		}
		return &TestResult{Probed: true, ErrorClass: class}, nil
	}
	if err := s.store.RecordOwnedTestResult(ctx, owner, id, who.AccountLabel, who.SenderID); err != nil {
		return nil, mapStoreErr(err)
	}
	return &TestResult{OK: true, Probed: true, AccountLabel: who.AccountLabel}, nil
}

// identifyPasted runs the integration's identity probe with a credential that
// has not been stored yet. The plaintext lives only in a vault.Secret for the
// call; a refusal is InvalidArgument (fix the form), anything else
// Unavailable (retry).
func (s *Service) identifyPasted(ctx context.Context, prov *Provider, conn *core.Connection, plain []plainField) (Identity, error) {
	var secret vault.Secret
	switch conn.AuthKind {
	case core.ConnectionAuthBasic:
		secret = vault.NewSecret([]byte(plain[0].value + "\x00" + plain[1].value))
	default:
		secret = vault.NewSecret([]byte(plain[0].value))
	}
	auth, err := authenticatorFor(prov, conn)
	if err != nil {
		return Identity{}, err
	}
	who, err := prov.identify(ctx, s.doer, conn.Params, func(r *http.Request) error {
		return auth.Apply(r, secret, NewRedactor())
	})
	if err == nil {
		return who, nil
	}
	var pe *probeError
	if errors.As(err, &pe) && pe.class == "unauthorized" {
		return Identity{}, newError(CodeInvalidArgument, "%s refused these credentials: check the account and the secret", prov.DisplayName)
	}
	return Identity{}, newError(CodeUnavailable, "could not reach %s to check these credentials; try again", prov.DisplayName)
}

// onlyFields refuses a pasted-credential field the method does not take, so a
// typo is an error rather than a silently dropped value.
func onlyFields(fields map[string]string, allowed ...string) error {
	for k := range fields {
		ok := false
		for _, a := range allowed {
			ok = ok || k == a
		}
		if !ok {
			return newError(CodeInvalidArgument, "fields.%s is not accepted", k)
		}
	}
	return nil
}

// StartOAuth begins a flow bound to p.UserID and returns the provider URL to
// send the user to.
func (s *Service) StartOAuth(ctx context.Context, p StartParams) (string, error) {
	return s.broker.Start(ctx, p)
}

// CompleteOAuth finishes a flow with the code the callback relayed. Only the
// user who started it can. It does not vouch that the caller is a person, so
// it finishes no org flow; CompleteOAuthFlow does.
func (s *Service) CompleteOAuth(ctx context.Context, userID, state, code string) (*Completion, error) {
	return s.CompleteOAuthFlow(ctx, CompleteParams{State: state, Code: code, UserID: userID})
}

// CompleteOAuthFlow finishes a flow as p says: an org's flow only for a
// caller who is still an owner or admin of it and signed in as a person
// (p.Person).
func (s *Service) CompleteOAuthFlow(ctx context.Context, p CompleteParams) (*Completion, error) {
	return s.broker.Complete(ctx, p)
}
