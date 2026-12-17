// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/oauth2"
	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// registrationTenant is the vault tenant registration secrets are sealed
// under. A client Reliant registers belongs to the deployment, not to a
// person or an org, and the vault's tenants are only those two kinds
// (vault_keys_tenant_kind_check), so it is a user tenant whose id no account
// can have: no account purge ever shreds it.
var registrationTenant = vault.UserTenant("system:oauth_client_registrations")

// Sealed registration fields, each bound to its row by registrationAAD.
const (
	registrationFieldClientSecret            = "client_secret"
	registrationFieldRegistrationAccessToken = "registration_access_token"
)

// registrationAAD binds a sealed registration field to its row: the row id
// followed by the field name (core.OAuthClientRegistration).
func registrationAAD(id, field string) []byte { return []byte(id + field) }

// RegistrationDB is what Registrations needs from the database: the ORM
// context the oauth_client_registrations queries run on, and a transaction
// opener whose transaction those queries join through the context.
// *orm.Client (db.Repo.ORM()) is one.
type RegistrationDB interface {
	orm.Context
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Registrations is the mcpauth.Store over the oauth_client_registrations
// table: the OAuth clients Reliant registered at MCP servers' authorization
// servers (design §7.4), with their secrets sealed by the vault.
type Registrations struct {
	db    RegistrationDB
	vault Sealer
}

var _ mcpauth.Store = (*Registrations)(nil)

// NewRegistrations returns the registration store over db, sealing secrets
// with v.
func NewRegistrations(db RegistrationDB, v Sealer) *Registrations {
	return &Registrations{db: db, vault: v}
}

// Active implements mcpauth.Store.
func (s *Registrations) Active(ctx context.Context, integrationID, issuer, redirectURI string) (*mcpauth.Registration, error) {
	row, err := store.ActiveOAuthClientRegistration(ctx, s.db, integrationID, issuer, redirectURI)
	if err != nil {
		return nil, registrationErr(err)
	}
	return s.open(ctx, row)
}

// ByClientID implements mcpauth.Store. It finds invalidated registrations
// too; byClient says which.
func (s *Registrations) ByClientID(ctx context.Context, integrationID, clientID string) (*mcpauth.Registration, error) {
	reg, _, err := s.byClient(ctx, integrationID, clientID)
	return reg, err
}

// byClient is ByClientID plus whether the registration was invalidated: a
// connection whose refresh token is bound to an invalidated client must be
// reconnected.
func (s *Registrations) byClient(ctx context.Context, integrationID, clientID string) (*mcpauth.Registration, bool, error) {
	row, err := store.OAuthClientRegistrationByClient(ctx, s.db, integrationID, clientID)
	if err != nil {
		return nil, false, registrationErr(err)
	}
	reg, err := s.open(ctx, row)
	return reg, row.InvalidatedAt != nil, err
}

// byID returns a registration by its id, and whether it was invalidated:
// what a flow recorded at Start is finished with.
func (s *Registrations) byID(ctx context.Context, id string) (*mcpauth.Registration, bool, error) {
	row, err := store.GetOauthClientRegistrationByID(ctx, s.db, id)
	if err != nil {
		return nil, false, registrationErr(err)
	}
	reg, err := s.open(ctx, &core.OAuthClientRegistration{
		ID: row.ID, IntegrationID: row.IntegrationID, Issuer: row.Issuer, RedirectURI: row.RedirectURI,
		Method: row.Method, ClientID: row.ClientID, ClientSecretSealed: row.ClientSecretSealed,
		TokenEndpointAuthMethod: row.TokenEndpointAuthMethod, RegistrationAccessTokenSealed: row.RegistrationAccessTokenSealed,
		RegistrationClientURI: derefString(row.RegistrationClientURI), AuthorizationEndpoint: row.AuthorizationEndpoint,
		TokenEndpoint: row.TokenEndpoint, RevocationEndpoint: derefString(row.RevocationEndpoint),
		ClientSecretExpiresAt: row.ClientSecretExpiresAt,
	})
	return reg, row.InvalidatedAt != nil, err
}

// Create implements mcpauth.Store: it seals the client secret and the
// registration access token, and inserts the row whose id the Registrar set.
func (s *Registrations) Create(ctx context.Context, r *mcpauth.Registration) error {
	if r.ID == "" {
		return errors.New("connections: a client registration needs an id")
	}
	row := &core.OAuthClientRegistration{
		ID: r.ID, IntegrationID: r.IntegrationID, Issuer: r.Issuer, RedirectURI: r.RedirectURI,
		Method: r.Method, ClientID: r.ClientID, TokenEndpointAuthMethod: r.TokenAuthMethod,
		RegistrationClientURI: r.RegistrationClientURI, AuthorizationEndpoint: r.AuthorizationEndpoint,
		TokenEndpoint: r.TokenEndpoint, RevocationEndpoint: r.RevocationEndpoint, ClientSecretExpiresAt: r.SecretExpiresAt,
	}
	var err error
	if row.ClientSecretSealed, err = s.seal(r.ID, registrationFieldClientSecret, r.ClientSecret); err != nil {
		return err
	}
	if row.RegistrationAccessTokenSealed, err = s.seal(r.ID, registrationFieldRegistrationAccessToken, r.RegistrationAccessToken); err != nil {
		return err
	}
	return store.InsertOAuthClientRegistration(ctx, s.db, row)
}

// Invalidate implements mcpauth.Store.
func (s *Registrations) Invalidate(ctx context.Context, id string) error {
	return registrationErr(store.InvalidateOAuthClientRegistration(ctx, s.db, id))
}

// Locked implements mcpauth.Store: fn runs in one READ COMMITTED
// transaction that first takes the key's advisory lock. READ COMMITTED, not
// SERIALIZABLE, because the Registrar re-reads the active registration after
// the lock is granted, and that read must see a registration another holder
// committed while this one waited; a serializable snapshot, taken at the
// lock statement, would miss it.
//
// The key reaches Postgres as its SHA-256 in hex: the Registrar joins its
// parts with NUL, which a text parameter cannot carry.
func (s *Registrations) Locked(ctx context.Context, key string, fn func(context.Context) error) error {
	sum := sha256.Sum256([]byte(key))
	return s.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if err := store.LockOAuthClientRegistration(ctx, s.db, hex.EncodeToString(sum[:])); err != nil {
			return err
		}
		return fn(ctx)
	})
}

// seal seals one secret field; an empty secret stores nothing.
//
// The vault is called on a context detached from the caller's: Create runs
// inside Locked's transaction, and a vault that creates the tenant's key
// would otherwise create (and cache) it inside a transaction that may still
// roll back.
func (s *Registrations) seal(id, field string, secret vault.Secret) ([]byte, error) {
	if secret.Len() == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out []byte
	err := secret.Use(func(b []byte) error {
		ct, err := s.vault.Seal(ctx, registrationTenant, b, registrationAAD(id, field))
		out = ct
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("connections: sealing the registration's %s: %w", field, err)
	}
	return out, nil
}

func (s *Registrations) open(ctx context.Context, row *core.OAuthClientRegistration) (*mcpauth.Registration, error) {
	reg := &mcpauth.Registration{
		ID: row.ID, IntegrationID: row.IntegrationID, Issuer: row.Issuer, RedirectURI: row.RedirectURI,
		Method: row.Method, ClientID: row.ClientID, TokenAuthMethod: row.TokenEndpointAuthMethod,
		AuthorizationEndpoint: row.AuthorizationEndpoint, TokenEndpoint: row.TokenEndpoint,
		RevocationEndpoint: row.RevocationEndpoint, SecretExpiresAt: row.ClientSecretExpiresAt,
		RegistrationClientURI: row.RegistrationClientURI,
	}
	for _, f := range []struct {
		field  string
		sealed []byte
		dst    *vault.Secret
	}{
		{registrationFieldClientSecret, row.ClientSecretSealed, &reg.ClientSecret},
		{registrationFieldRegistrationAccessToken, row.RegistrationAccessTokenSealed, &reg.RegistrationAccessToken},
	} {
		if len(f.sealed) == 0 {
			continue
		}
		secret, err := s.vault.OpenSecret(ctx, registrationTenant, f.sealed, registrationAAD(row.ID, f.field))
		if err != nil {
			return nil, fmt.Errorf("connections: opening the registration's %s: %w", f.field, err)
		}
		*f.dst = secret
	}
	return reg, nil
}

// registrationErr maps the store's not-found to mcpauth's.
func registrationErr(err error) error {
	if errors.Is(err, core.ErrOAuthClientRegistrationNotFound) || errors.Is(err, orm.ErrNoRows) {
		return fmt.Errorf("%w: %w", mcpauth.ErrNotFound, err)
	}
	return err
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// MCPAuthConfig wires the mcp_oauth method (design §7) into a Registry.
type MCPAuthConfig struct {
	// Registrations stores the clients Reliant registers. Required.
	Registrations *Registrations
	// HTTPClient makes every call the method makes: discovery,
	// registration, the token exchange and refresh, revocation and the
	// identity probe. It must refuse private addresses; nil is a
	// netguard-guarded default. Redirects are never followed.
	HTTPClient *http.Client
}

// mcpAuth is a Registry's mcp_oauth runtime, shared by every holder of the
// registry: the broker (Start, Complete), the token source (refresh) and the
// service (revoke).
type mcpAuth struct {
	regs       *Registrations
	discoverer *mcpauth.Discoverer
	registrar  *mcpauth.Registrar
	client     *http.Client
	mcp        *serverclient.Client
}

// WithMCPAuth makes the registry's mcp_oauth integrations connectable. A
// registry without it lists them unavailable.
func (r *Registry) WithMCPAuth(cfg MCPAuthConfig) *Registry {
	if r == nil || cfg.Registrations == nil {
		return r
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Transport: netguard.New().Transport(), Timeout: 30 * time.Second}
	}
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	m := &mcpAuth{
		regs:       cfg.Registrations,
		discoverer: mcpauth.NewDiscoverer(&cp, mcpauth.DefaultTTL),
		registrar:  mcpauth.NewRegistrar(cfg.Registrations, &cp),
		client:     &cp,
		mcp:        serverclient.New(cp.Transport),
	}
	for _, p := range r.providers {
		if p.mcpOAuth() != nil {
			p.mcp = m
		}
	}
	return r
}

// mcpURL is the MCP endpoint of a connection with these params: mcp.url
// with its {{ connection.params.<name> }} filled in.
func (p *Provider) mcpURL(params map[string]string) (string, error) {
	u, err := manifest.McpURL(p.mcpBackend, params)
	if err != nil {
		return "", newError(CodeFailedPrecondition, "%s: %s", p.DisplayName, err.Error())
	}
	return u, nil
}

// mcpResource is the RFC 8707 resource indicator sent on authorize, token
// and refresh requests: the connection's MCP URL, unless the manifest says
// `resource: omit` for an authorization server that refuses it.
func (p *Provider) mcpResource(params map[string]string) (url.Values, error) {
	if p.mcpOAuth().GetResource() == "omit" {
		return nil, nil
	}
	u, err := p.mcpURL(params)
	if err != nil {
		return nil, err
	}
	return url.Values{"resource": {u}}, nil
}

// mcpRevokeEnabled is the manifest's revoke, which defaults to true.
func (p *Provider) mcpRevokeEnabled() bool {
	spec := p.mcpOAuth()
	return spec != nil && (spec.Revoke == nil || spec.GetRevoke())
}

// mcpScopes is what a Start requests: the manifest's scopes, else the
// server's WWW-Authenticate scope hint, else what its metadata lists.
func mcpScopes(spec *reliantv1.McpOAuthAuth, meta *mcpauth.Metadata) []string {
	if s := spec.GetScopes(); len(s) > 0 {
		return s
	}
	if s := strings.Fields(meta.ScopeHint); len(s) > 0 {
		return s
	}
	return meta.ScopesSupported
}

// preregistered is the deployment's own client for the integration
// (RELIANT_OAUTH_<ID>_*), zero when it configured none.
func (p *Provider) preregistered() mcpauth.PreregisteredClient {
	return mcpauth.PreregisteredClient{ClientID: p.ClientID, ClientSecret: p.ClientSecret}
}

// mcpClientFor finds the client a connection's tokens are bound to (its
// oauth_client): a stored registration, invalidated or not, or the
// deployment's preregistered client, whose endpoints come from discovery
// because it has no row. invalidated is true when the client can no longer
// be used: its registration was invalidated, or the client is unknown.
func (p *Provider) mcpClientFor(ctx context.Context, clientID string, params map[string]string) (*mcpauth.Registration, bool, error) {
	reg, invalidated, err := p.mcp.regs.byClient(ctx, p.ID, clientID)
	if err == nil {
		return reg, invalidated, nil
	}
	if !errors.Is(err, mcpauth.ErrNotFound) {
		return nil, false, err
	}
	if clientID == "" || clientID != p.ClientID {
		return nil, true, nil
	}
	resource, err := p.mcpURL(params)
	if err != nil {
		return nil, false, err
	}
	meta, err := p.mcp.discoverer.Discover(ctx, resource, p.mcpOAuth().GetAuthorizationServer())
	if err != nil {
		return nil, false, err
	}
	return preregisteredRegistration(p.ID, p.preregistered(), meta), false, nil
}

// preregisteredRegistration is the deployment's client at meta's server, as
// mcpauth.Registrar.Client describes it: a public client without a secret,
// else client_secret_post when the server lists it, else
// client_secret_basic (RFC 8414 §2's default).
func preregisteredRegistration(integrationID string, c mcpauth.PreregisteredClient, meta *mcpauth.Metadata) *mcpauth.Registration {
	method := mcpauth.AuthNone
	switch {
	case c.ClientSecret.Len() == 0:
	case slices.Contains(meta.TokenAuthMethods, mcpauth.AuthClientSecretPost):
		method = mcpauth.AuthClientSecretPost
	default:
		method = mcpauth.AuthClientSecretBasic
	}
	return &mcpauth.Registration{
		IntegrationID: integrationID, Issuer: meta.Issuer, Method: mcpauth.MethodPreregistered,
		ClientID: c.ClientID, ClientSecret: c.ClientSecret, TokenAuthMethod: method,
		AuthorizationEndpoint: meta.AuthorizationEndpoint, TokenEndpoint: meta.TokenEndpoint,
		RevocationEndpoint: meta.RevocationEndpoint,
	}
}

// clientAuth is how a request to reg's token or revocation endpoint
// authenticates the client: the secret to send in the body
// (client_secret_post), or a doer that sends it as HTTP Basic
// (client_secret_basic), or neither for a public client.
func clientAuth(reg *mcpauth.Registration, base HTTPDoer) (string, HTTPDoer) {
	var secret string
	_ = reg.ClientSecret.Use(func(b []byte) error { secret = string(b); return nil })
	switch reg.TokenAuthMethod {
	case mcpauth.AuthClientSecretPost:
		return secret, base
	case mcpauth.AuthClientSecretBasic:
		return "", basicAuthDoer{base: base, id: reg.ClientID, secret: secret}
	}
	return "", base
}

// basicAuthDoer sends the client's credentials as HTTP Basic (RFC 6749
// §2.3.1: each form-urlencoded first).
type basicAuthDoer struct {
	base       HTTPDoer
	id, secret string
}

func (d basicAuthDoer) Do(req *http.Request) (*http.Response, error) {
	req.SetBasicAuth(url.QueryEscape(d.id), url.QueryEscape(d.secret))
	return d.base.Do(req)
}

// invalidateRegistration retires a stored registration after its
// authorization server answered invalid_client, so the next Start registers
// a new client. The preregistered client has no row and is left alone: it
// is deployment config.
func (p *Provider) invalidateRegistration(ctx context.Context, reg *mcpauth.Registration) {
	if reg == nil || reg.ID == "" || p.mcp == nil {
		return
	}
	if err := p.mcp.registrar.Invalidate(ctx, reg.ID); err != nil {
		slog.WarnContext(ctx, "invalidating oauth client registration failed", "integration", p.ID, "registration", reg.ID, "err", err)
		return
	}
	slog.InfoContext(ctx, "oauth client registration invalidated", "integration", p.ID, "registration", reg.ID)
}

// revokeMCP revokes an mcp_oauth connection's token (RFC 7009) at the
// revocation endpoint of the client it was issued to, best effort: a
// failure never blocks a delete. An invalid_client answer invalidates the
// registration.
func (p *Provider) revokeMCP(ctx context.Context, conn *core.Connection, token vault.Secret) {
	if p.mcp == nil || !p.mcpRevokeEnabled() || conn.OAuthClient == nil {
		return
	}
	reg, invalidated, err := p.mcpClientFor(ctx, *conn.OAuthClient, conn.Params)
	if err != nil || invalidated || reg.RevocationEndpoint == "" {
		return
	}
	secret, doer := clientAuth(reg, p.mcp.client)
	_ = token.Use(func(tok []byte) error {
		form := url.Values{"token": {string(tok)}, "token_type_hint": {"access_token"}}
		if reg.TokenAuthMethod != mcpauth.AuthClientSecretBasic {
			form.Set("client_id", reg.ClientID)
		}
		if secret != "" {
			form.Set("client_secret", secret)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reg.RevocationEndpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return nil
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "reliant-connections")
		resp, err := doer.Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
			var body struct {
				Error string `json:"error"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, maxProviderResponse)).Decode(&body) == nil && body.Error == oauth2.ErrCodeInvalidClient {
				p.invalidateRegistration(ctx, reg)
			}
		}
		return nil
	})
}
