// Copyright (c) 2025 Reliant Labs

package mcpauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/vault"
)

// Client registration methods, in ClientRequest.Order and Registration.Method.
const (
	// MethodPreregistered is a client the deployment was given by the vendor
	// (RELIANT_OAUTH_<ID>_*). It is never stored.
	MethodPreregistered = "preregistered"
	// MethodCIMD is a client ID metadata document: the client_id is the URL
	// of a document Reliant serves.
	MethodCIMD = "cimd"
	// MethodDCR is RFC 7591 dynamic client registration.
	MethodDCR = "dcr"
)

// Token endpoint client authentication methods (RFC 7591 §2).
const (
	AuthNone              = "none"
	AuthClientSecretPost  = "client_secret_post"
	AuthClientSecretBasic = "client_secret_basic"
)

// DefaultOrder is the registration order a manifest gets when it names none.
var DefaultOrder = []string{MethodPreregistered, MethodCIMD, MethodDCR}

var (
	// ErrNotFound is what a Store returns when no registration matches.
	ErrNotFound = errors.New("mcpauth: no client registration")
	// ErrNoClientMethod reports that none of the requested registration
	// methods is available for the authorization server.
	ErrNoClientMethod = errors.New("mcpauth: no client registration method is available")
	// ErrRegistration reports a failed or invalid dynamic registration.
	ErrRegistration = errors.New("mcpauth: client registration failed")
)

// Registration is an OAuth client Reliant holds at one authorization server,
// for one integration and redirect URI, with the endpoints it was registered
// against, so refresh and revoke never depend on discovery.
type Registration struct {
	ID            string
	IntegrationID string
	Issuer        string
	RedirectURI   string
	// Method is MethodDCR or MethodCIMD for a stored registration;
	// MethodPreregistered only for the unstored env client.
	Method       string
	ClientID     string
	ClientSecret vault.Secret
	// TokenAuthMethod is AuthNone, AuthClientSecretPost or
	// AuthClientSecretBasic.
	TokenAuthMethod       string
	AuthorizationEndpoint string
	TokenEndpoint         string
	RevocationEndpoint    string
	SecretExpiresAt       *time.Time

	// RegistrationAccessToken and RegistrationClientURI are RFC 7592's
	// handle on a DCR client, when the server returns one.
	RegistrationAccessToken vault.Secret
	RegistrationClientURI   string
}

// Store persists registrations. The Connections broker implements it over
// the oauth_client_registrations table, sealing secrets with the vault.
type Store interface {
	// Active returns the registration of (integrationID, issuer,
	// redirectURI) that is not invalidated, or ErrNotFound.
	Active(ctx context.Context, integrationID, issuer, redirectURI string) (*Registration, error)
	// ByClientID returns the integration's registration of a client_id,
	// invalidated or not, or ErrNotFound.
	ByClientID(ctx context.Context, integrationID, clientID string) (*Registration, error)
	// Create stores a registration whose ID is already set. A CIMD client
	// replaces its previous generation atomically (including its row ID),
	// retiring old flows and requiring existing connections to reconnect.
	// It is called inside Locked's transaction.
	Create(ctx context.Context, r *Registration) error
	// Invalidate marks a registration invalidated, so the next Active
	// misses it.
	Invalidate(ctx context.Context, id string) error
	// Locked runs fn holding an exclusive lock on key across every process,
	// in one transaction that the Store calls made with fn's context join.
	Locked(ctx context.Context, key string, fn func(context.Context) error) error
}

// Registrar obtains the OAuth client to use at an authorization server:
// exactly one registration per (integration, issuer, redirect URI), however
// many Starts race for it.
type Registrar struct {
	store  Store
	client *http.Client
	now    func() time.Time
	newID  func() string
}

// NewRegistrar returns a Registrar storing in s and registering with c,
// which should be netguard-guarded (nil builds one that is).
func NewRegistrar(s Store, c *http.Client) *Registrar {
	return &Registrar{
		store:  s,
		client: noRedirects(c),
		now:    time.Now,
		newID:  func() string { return "ocr_" + strings.ReplaceAll(uuid.NewString(), "-", "") },
	}
}

// PreregisteredClient is a client the deployment configured for the
// integration, from RELIANT_OAUTH_<ID>_CLIENT_ID / _CLIENT_SECRET.
type PreregisteredClient struct {
	ClientID string
	// ClientSecret is empty for a public client.
	ClientSecret vault.Secret
}

// ClientRequest is what Client needs to pick or register a client.
type ClientRequest struct {
	IntegrationID string
	// RedirectURI is the integration's callback; registrations are keyed by
	// it, so a changed PUBLIC_URL gets a fresh one.
	RedirectURI string
	Meta        *Metadata
	// Order is the manifest's client_registration; empty is DefaultOrder.
	Order []string
	// CIMDURL is the absolute URL of Reliant's client ID metadata document;
	// empty disables CIMD.
	CIMDURL    string
	ClientName string
	ClientURI  string
	LogoURI    string
	Scopes     []string
	// Preregistered is the deployment's own client; a zero value means the
	// deployment configured none.
	Preregistered PreregisteredClient
}

// Client returns the client to use, the first available method of the order
// winning: a preregistered client when the deployment has one; CIMD when the
// server advertises client_id_metadata_document_supported and a document
// URL is set; DCR when the server has a registration_endpoint.
//
// A stored registration that is still usable is reused, even when a method
// earlier in the order has since become available: refresh tokens are bound
// to the client that obtained them. One whose method is no longer available,
// or whose secret expired, is invalidated and replaced.
func (r *Registrar) Client(ctx context.Context, req ClientRequest) (*Registration, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}
	order := req.Order
	if len(order) == 0 {
		order = DefaultOrder
	}
	var chosen string
	stored := map[string]bool{}
	for _, m := range order {
		switch m {
		case MethodPreregistered:
			if req.Preregistered.ClientID != "" && chosen == "" {
				return r.preregistered(req)
			}
		case MethodCIMD:
			if req.Meta.CIMDSupported && req.CIMDURL != "" {
				stored[m] = true
			}
		case MethodDCR:
			if req.Meta.RegistrationEndpoint != "" {
				stored[m] = true
			}
		default:
			return nil, fmt.Errorf("mcpauth: unknown client registration method %q", m)
		}
		if stored[m] && chosen == "" {
			chosen = m
		}
	}
	if chosen == "" {
		return nil, fmt.Errorf("%w: %s offers none of %q", ErrNoClientMethod, req.Meta.Issuer, order)
	}

	usable := func(a *Registration) bool {
		if a == nil || !stored[a.Method] {
			return false
		}
		if a.Method == MethodCIMD && a.ClientID != req.CIMDURL {
			return false
		}
		return a.SecretExpiresAt == nil || r.now().Before(*a.SecretExpiresAt)
	}
	if a, err := r.active(ctx, req); err != nil {
		return nil, err
	} else if usable(a) {
		return a, nil
	}

	var out *Registration
	// CIMD identities are shared across issuer/redirect changes, so serialize
	// replacement across those keys too.
	key := req.IntegrationID
	err := r.store.Locked(ctx, key, func(ctx context.Context) error {
		a, err := r.active(ctx, req)
		if err != nil {
			return err
		}
		if usable(a) {
			out = a
			return nil
		}
		if a != nil {
			if err := r.store.Invalidate(ctx, a.ID); err != nil {
				return fmt.Errorf("mcpauth: invalidate registration %s: %w", a.ID, err)
			}
		}
		reg := r.base(req, chosen)
		if chosen == MethodCIMD {
			reg.ClientID = req.CIMDURL
			reg.TokenAuthMethod = AuthNone
		} else if err := r.register(ctx, req, reg); err != nil {
			return err
		}
		if err := r.store.Create(ctx, reg); err != nil {
			return fmt.Errorf("mcpauth: store registration: %w", err)
		}
		out = reg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ByClientID returns the integration's registration of a client_id, for
// refresh and revoke, or ErrNotFound.
func (r *Registrar) ByClientID(ctx context.Context, integrationID, clientID string) (*Registration, error) {
	return r.store.ByClientID(ctx, integrationID, clientID)
}

// Invalidate retires a registration, after the authorization server answered
// invalid_client or its secret expired; the next Client registers anew.
func (r *Registrar) Invalidate(ctx context.Context, id string) error {
	return r.store.Invalidate(ctx, id)
}

func (r *Registrar) active(ctx context.Context, req ClientRequest) (*Registration, error) {
	a, err := r.store.Active(ctx, req.IntegrationID, req.Meta.Issuer, req.RedirectURI)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mcpauth: look up registration: %w", err)
	}
	return a, nil
}

func (r *Registrar) base(req ClientRequest, method string) *Registration {
	reg := &Registration{
		IntegrationID:         req.IntegrationID,
		Issuer:                req.Meta.Issuer,
		RedirectURI:           req.RedirectURI,
		Method:                method,
		AuthorizationEndpoint: req.Meta.AuthorizationEndpoint,
		TokenEndpoint:         req.Meta.TokenEndpoint,
		RevocationEndpoint:    req.Meta.RevocationEndpoint,
	}
	if method != MethodPreregistered {
		reg.ID = r.newID()
	}
	return reg
}

func (r *Registrar) preregistered(req ClientRequest) (*Registration, error) {
	reg := r.base(req, MethodPreregistered)
	reg.ClientID = req.Preregistered.ClientID
	reg.ClientSecret = req.Preregistered.ClientSecret
	reg.TokenAuthMethod = AuthNone
	if reg.ClientSecret.Len() > 0 {
		m, err := confidentialAuthMethod(req.Meta.TokenAuthMethods)
		if err != nil {
			return nil, err
		}
		reg.TokenAuthMethod = m
	}
	return reg, nil
}

// confidentialAuthMethod picks how a client with a secret authenticates.
func confidentialAuthMethod(supported []string) (string, error) {
	switch {
	case slices.Contains(supported, AuthClientSecretPost):
		return AuthClientSecretPost, nil
	case len(supported) == 0 || slices.Contains(supported, AuthClientSecretBasic):
		// RFC 8414 §2: an omitted list means client_secret_basic.
		return AuthClientSecretBasic, nil
	}
	return "", fmt.Errorf("%w: the server supports none of client_secret_post, client_secret_basic (%q)", ErrNoClientMethod, supported)
}

// registrationAuthMethod picks what to ask DCR for: a public client when the
// server allows one, else a client_secret_post or _basic confidential one.
func registrationAuthMethod(supported []string) (string, error) {
	if len(supported) == 0 || slices.Contains(supported, AuthNone) {
		return AuthNone, nil
	}
	return confidentialAuthMethod(supported)
}

type dcrRequest struct {
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope,omitempty"`
	ClientURI               string   `json:"client_uri,omitempty"`
	LogoURI                 string   `json:"logo_uri,omitempty"`
}

type dcrResponse struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret"`
	ClientSecretExpiresAt   int64    `json:"client_secret_expires_at"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	RegistrationAccessToken string   `json:"registration_access_token"`
	RegistrationClientURI   string   `json:"registration_client_uri"`

	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// register performs RFC 7591 registration and fills reg's client fields.
func (r *Registrar) register(ctx context.Context, req ClientRequest, reg *Registration) error {
	method, err := registrationAuthMethod(req.Meta.TokenAuthMethods)
	if err != nil {
		return err
	}
	if _, err := httpsURL(req.Meta.RegistrationEndpoint); err != nil {
		return fmt.Errorf("%w: registration_endpoint: %w", ErrRegistration, err)
	}
	body, err := json.Marshal(dcrRequest{
		ClientName:              req.ClientName,
		RedirectURIs:            []string{req.RedirectURI},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: method,
		Scope:                   strings.Join(req.Scopes, " "),
		ClientURI:               req.ClientURI,
		LogoURI:                 req.LogoURI,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, req.Meta.RegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(hreq)
	if err != nil {
		return fmt.Errorf("%w: POST %s: %w", ErrRegistration, req.Meta.RegistrationEndpoint, err)
	}
	defer resp.Body.Close()
	raw, err := readCapped(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRegistration, err)
	}
	var out dcrResponse
	decodeErr := json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		if decodeErr == nil && out.Error != "" {
			return fmt.Errorf("%w: HTTP %d: %s: %s", ErrRegistration, resp.StatusCode, out.Error, out.ErrorDescription)
		}
		return fmt.Errorf("%w: HTTP %d", ErrRegistration, resp.StatusCode)
	}
	if decodeErr != nil {
		return fmt.Errorf("%w: decode response: %w", ErrRegistration, decodeErr)
	}
	if out.ClientID == "" {
		return fmt.Errorf("%w: the response has no client_id", ErrRegistration)
	}
	if len(out.RedirectURIs) > 0 && !slices.Contains(out.RedirectURIs, req.RedirectURI) {
		return fmt.Errorf("%w: the registered redirect_uris %q omit %q", ErrRegistration, out.RedirectURIs, req.RedirectURI)
	}
	if out.TokenEndpointAuthMethod != "" {
		method = out.TokenEndpointAuthMethod
	}
	switch method {
	case AuthNone:
	case AuthClientSecretPost, AuthClientSecretBasic:
		if out.ClientSecret == "" {
			return fmt.Errorf("%w: registered as %s with no client_secret", ErrRegistration, method)
		}
	default:
		return fmt.Errorf("%w: the server assigned unsupported token_endpoint_auth_method %q", ErrRegistration, method)
	}
	reg.ClientID = out.ClientID
	reg.TokenAuthMethod = method
	if out.ClientSecret != "" {
		reg.ClientSecret = vault.NewSecret([]byte(out.ClientSecret))
	}
	if out.ClientSecretExpiresAt > 0 {
		t := time.Unix(out.ClientSecretExpiresAt, 0).UTC()
		reg.SecretExpiresAt = &t
	}
	if out.RegistrationAccessToken != "" {
		reg.RegistrationAccessToken = vault.NewSecret([]byte(out.RegistrationAccessToken))
	}
	reg.RegistrationClientURI = out.RegistrationClientURI
	return nil
}

func (req ClientRequest) validate() error {
	if req.IntegrationID == "" {
		return errors.New("mcpauth: ClientRequest needs an IntegrationID")
	}
	if req.Meta == nil || req.Meta.Issuer == "" || req.Meta.TokenEndpoint == "" {
		return errors.New("mcpauth: ClientRequest needs discovered Metadata")
	}
	if err := checkRedirectURI(req.RedirectURI); err != nil {
		return err
	}
	if req.CIMDURL != "" {
		if _, err := httpsURL(req.CIMDURL); err != nil {
			return fmt.Errorf("mcpauth: CIMD URL: %w", err)
		}
	}
	return nil
}

// checkRedirectURI accepts an https callback, or an http one on a loopback
// address (a developer's own sign-in, RFC 8252 §7.3).
func checkRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Fragment != "" {
		return fmt.Errorf("mcpauth: redirect URI %q is not an absolute URL without a fragment", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%w: redirect URI %q (http is allowed only on a loopback address)", ErrInsecureURL, raw)
}
