// Copyright (c) 2025 Reliant Labs

// Package mcpauth implements the client side of the MCP authorization spec
// for curated hosted MCP servers (the `mcp_oauth` auth method,
// dev-docs/design/integration-mcp-backend.md §7): discovering a server's
// authorization server from its protected-resource metadata (RFC 9728, RFC
// 8414, OIDC Discovery), and obtaining an OAuth client for it, preregistered,
// by a client ID metadata document (CIMD) or by dynamic client registration
// (RFC 7591).
//
// The Connections broker drives it; this package never stores a token and
// never runs the authorization-code flow itself. Registrations are persisted
// through Store, which the broker implements over the database and the vault.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: the pinned API (integration-mcp-backend.md §7) is two concrete helpers, Discoverer and Registrar, that the Connections broker composes behind its own consumer-declared seams; their HTTP is exercised against mcpauthtest's fake server, so a generated mock would stand in for nothing a test substitutes
//forge:exclude-contract: a library of discovery and registration helpers the Connections broker composes; its HTTP boundaries are tested against mcpauthtest's fake authorization server
package mcpauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/reliant-labs/reliant/internal/netguard"
)

const (
	// DefaultTTL is how long a successful discovery is cached in process.
	DefaultTTL = time.Hour
	// negativeTTL is how long a failed discovery is cached, so a broken
	// vendor is not hammered by every Start.
	negativeTTL = time.Minute
	// fetchTimeout bounds every single request this package makes.
	fetchTimeout = 10 * time.Second
	// maxDocument caps every metadata and registration response.
	maxDocument = 64 << 10

	protectedResourcePath = "/.well-known/oauth-protected-resource"
	authServerPath        = "/.well-known/oauth-authorization-server"
	oidcPath              = "/.well-known/openid-configuration"
)

// Errors a caller may want to tell apart. Every error Discover returns wraps
// ErrDiscovery.
var (
	ErrDiscovery           = errors.New("mcpauth: discovery failed")
	ErrInsecureURL         = errors.New("mcpauth: URL is not https")
	ErrResourceMismatch    = errors.New("mcpauth: protected-resource metadata names another resource")
	ErrPinnedIssuerAbsent  = errors.New("mcpauth: pinned authorization server is not listed by the resource")
	ErrIssuerMismatch      = errors.New("mcpauth: authorization-server metadata declares another issuer")
	ErrEndpointOffOrigin   = errors.New("mcpauth: endpoint is not on the issuer's origin")
	ErrUnsupportedServer   = errors.New("mcpauth: authorization server lacks a required capability")
	ErrDocumentTooLarge    = errors.New("mcpauth: response exceeds the size cap")
	ErrNoAuthorizationInfo = errors.New("mcpauth: no protected-resource metadata found")
)

// Metadata is what discovery yields: the resource and the authorization
// server that protects it. Every URL in it is https and every endpoint is on
// Issuer's origin.
type Metadata struct {
	// Resource is the resource identifier the protected-resource metadata
	// declares, which equals the MCP URL after normalisation.
	Resource string
	// Issuer is the authorization server's issuer, equal to the URL its
	// metadata was fetched for.
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	RevocationEndpoint    string
	RegistrationEndpoint  string
	// CIMDSupported is the AS's client_id_metadata_document_supported.
	CIMDSupported bool
	// TokenAuthMethods is the AS's token_endpoint_auth_methods_supported.
	TokenAuthMethods []string
	// ScopesSupported is the AS's scopes_supported, else the resource's.
	ScopesSupported []string
	// ScopeHint is the `scope` the server's 401 WWW-Authenticate named.
	ScopeHint string
}

// CheckScopes reports whether the authorization server can grant what a
// manifest requests. Only offline_access is checked: without it there is no
// refresh token, and every connection would expire with its first access
// token. A server that lists no scopes at all is not refused for it.
func (m *Metadata) CheckScopes(scopes []string) error {
	if slices.Contains(scopes, "offline_access") && len(m.ScopesSupported) > 0 && !slices.Contains(m.ScopesSupported, "offline_access") {
		return fmt.Errorf("%w: %s does not list the offline_access scope", ErrUnsupportedServer, m.Issuer)
	}
	return nil
}

func (m *Metadata) clone() *Metadata {
	c := *m
	c.TokenAuthMethods = slices.Clone(m.TokenAuthMethods)
	c.ScopesSupported = slices.Clone(m.ScopesSupported)
	return &c
}

// Discoverer finds and validates the authorization server of an MCP resource,
// caching the answer in process: per resource, for its TTL, with concurrent
// lookups of one resource collapsed into one, and failures cached for a
// minute.
type Discoverer struct {
	client *http.Client
	ttl    time.Duration
	now    func() time.Time

	group singleflight.Group
	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	meta    *Metadata
	err     error
	expires time.Time
}

// NewDiscoverer returns a Discoverer fetching with c, which should be
// netguard-guarded (nil builds one that is). A ttl of zero or less is
// DefaultTTL. Redirects are never followed, whatever c's policy.
func NewDiscoverer(c *http.Client, ttl time.Duration) *Discoverer {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Discoverer{client: noRedirects(c), ttl: ttl, now: time.Now, cache: map[string]cached{}}
}

// Discover returns the authorization metadata of the MCP server at
// resourceURL, by the MCP authorization spec:
//
//  1. an unauthenticated initialize POST, whose 401 names the
//     protected-resource metadata (and a scope hint) in WWW-Authenticate;
//     else the path-suffixed, then the root, well-known location;
//  2. the metadata's resource must equal resourceURL;
//  3. the authorization server is pinnedIssuer, which must be listed, or
//     else the first one listed. It is never derived from the MCP host;
//  4. its RFC 8414 metadata, with an OIDC Discovery fallback, must declare
//     exactly that issuer, https endpoints on the issuer's origin, S256 and
//     the authorization_code grant.
func (d *Discoverer) Discover(ctx context.Context, resourceURL, pinnedIssuer string) (*Metadata, error) {
	key := resourceURL + "\x00" + pinnedIssuer
	if c, ok := d.lookup(key); ok {
		if c.err != nil {
			return nil, c.err
		}
		return c.meta.clone(), nil
	}
	ch := d.group.DoChan(key, func() (any, error) {
		// Detached from the first caller: its cancellation must not fail, or
		// be negatively cached for, every caller waiting on the same lookup.
		meta, err := discover(context.WithoutCancel(ctx), d.client, resourceURL, pinnedIssuer)
		if err != nil {
			err = fmt.Errorf("%w for %s: %w", ErrDiscovery, resourceURL, err)
		}
		d.store(key, meta, err)
		return meta, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*Metadata).clone(), nil
	}
}

func (d *Discoverer) lookup(key string) (cached, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.cache[key]
	if !ok || !d.now().Before(c.expires) {
		delete(d.cache, key)
		return cached{}, false
	}
	return c, true
}

func (d *Discoverer) store(key string, meta *Metadata, err error) {
	ttl := d.ttl
	if err != nil {
		ttl = negativeTTL
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cache[key] = cached{meta: meta, err: err, expires: d.now().Add(ttl)}
}

// protectedResource is RFC 9728 metadata, the fields used here.
type protectedResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// authServer is RFC 8414 / OIDC Discovery metadata, the fields used here.
type authServer struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ScopesSupported                   []string `json:"scopes_supported"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CIMDSupported                     bool     `json:"client_id_metadata_document_supported"`
}

func discover(ctx context.Context, c *http.Client, resourceURL, pinnedIssuer string) (*Metadata, error) {
	resource, err := httpsURL(resourceURL)
	if err != nil {
		return nil, err
	}
	prm, scopeHint, err := fetchProtectedResource(ctx, c, resource)
	if err != nil {
		return nil, err
	}
	if normalize(prm.Resource) != normalize(resourceURL) {
		return nil, fmt.Errorf("%w: asked for %q, metadata declares %q", ErrResourceMismatch, resourceURL, prm.Resource)
	}
	if len(prm.AuthorizationServers) == 0 {
		return nil, fmt.Errorf("%w: protected-resource metadata lists no authorization_servers", ErrUnsupportedServer)
	}
	issuer := prm.AuthorizationServers[0]
	if pinnedIssuer != "" {
		i := slices.IndexFunc(prm.AuthorizationServers, func(s string) bool { return sameIssuer(s, pinnedIssuer) })
		if i < 0 {
			return nil, fmt.Errorf("%w: %q not in %q", ErrPinnedIssuerAbsent, pinnedIssuer, prm.AuthorizationServers)
		}
		issuer = prm.AuthorizationServers[i]
	}
	as, err := fetchAuthServer(ctx, c, issuer)
	if err != nil {
		return nil, err
	}
	meta := &Metadata{
		Resource:              prm.Resource,
		Issuer:                as.Issuer,
		AuthorizationEndpoint: as.AuthorizationEndpoint,
		TokenEndpoint:         as.TokenEndpoint,
		RevocationEndpoint:    as.RevocationEndpoint,
		RegistrationEndpoint:  as.RegistrationEndpoint,
		CIMDSupported:         as.CIMDSupported,
		TokenAuthMethods:      as.TokenEndpointAuthMethodsSupported,
		ScopesSupported:       as.ScopesSupported,
		ScopeHint:             scopeHint,
	}
	if len(meta.ScopesSupported) == 0 {
		meta.ScopesSupported = prm.ScopesSupported
	}
	return meta, nil
}

// fetchProtectedResource finds and reads the resource's RFC 9728 metadata.
func fetchProtectedResource(ctx context.Context, c *http.Client, resource *url.URL) (*protectedResource, string, error) {
	metadataURL, scopeHint, err := probeChallenge(ctx, c, resource.String())
	if err != nil {
		return nil, "", err
	}
	var candidates []string
	if metadataURL != "" {
		// The server named its metadata; that is authoritative, so a failure
		// to read it is not papered over by guessing well-known paths.
		candidates = []string{metadataURL}
	} else {
		origin := resource.Scheme + "://" + resource.Host
		if p := strings.TrimSuffix(resource.EscapedPath(), "/"); p != "" {
			candidates = append(candidates, origin+protectedResourcePath+p)
		}
		candidates = append(candidates, origin+protectedResourcePath)
	}
	var errs []error
	for _, u := range candidates {
		var prm protectedResource
		err := getJSON(ctx, c, u, &prm)
		if err != nil {
			if metadataURL != "" {
				return nil, "", err
			}
			errs = append(errs, err)
			continue // a guessed location; try the next
		}
		return &prm, scopeHint, nil
	}
	return nil, "", fmt.Errorf("%w: %w", ErrNoAuthorizationInfo, errors.Join(errs...))
}

// probeChallenge sends the unauthenticated initialize POST and reads the
// Bearer challenge of its 401: the resource_metadata URL ("" when the server
// names none) and the scope hint.
func probeChallenge(ctx context.Context, c *http.Client, mcpURL string) (string, string, error) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"reliant","version":"1"}}}`)
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := c.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("mcpauth: POST %s: %w", mcpURL, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDocument))
	if resp.StatusCode != http.StatusUnauthorized {
		return "", "", nil
	}
	for _, h := range resp.Header.Values("WWW-Authenticate") {
		params, ok := bearerParams(h)
		if !ok {
			continue
		}
		metadataURL := params["resource_metadata"]
		if metadataURL != "" {
			if _, err := httpsURL(metadataURL); err != nil {
				return "", "", err
			}
		}
		return metadataURL, params["scope"], nil
	}
	return "", "", nil
}

// fetchAuthServer reads the issuer's metadata (RFC 8414, then OIDC
// Discovery) and validates it.
func fetchAuthServer(ctx context.Context, c *http.Client, issuer string) (*authServer, error) {
	iu, err := httpsURL(issuer)
	if err != nil {
		return nil, err
	}
	origin := iu.Scheme + "://" + iu.Host
	var candidates []string
	if p := strings.TrimSuffix(iu.EscapedPath(), "/"); p == "" {
		candidates = []string{origin + authServerPath, origin + oidcPath}
	} else {
		// RFC 8414 §3.1 inserts the well-known segment before the path; OIDC
		// Discovery appends it. The MCP spec tries all three.
		candidates = []string{origin + authServerPath + p, origin + oidcPath + p, origin + p + oidcPath}
	}
	var errs []error
	for _, u := range candidates {
		var as authServer
		if err := getJSON(ctx, c, u, &as); err != nil {
			errs = append(errs, err)
			continue // not served here; try the next location
		}
		// A document at the right place declaring another issuer is a
		// lookalike, never a reason to try the next location.
		if !sameIssuer(as.Issuer, issuer) {
			return nil, fmt.Errorf("%w: fetched %s for %q, it declares %q", ErrIssuerMismatch, u, issuer, as.Issuer)
		}
		if err := validateAuthServer(&as); err != nil {
			return nil, fmt.Errorf("%s: %w", u, err)
		}
		return &as, nil
	}
	return nil, fmt.Errorf("%w: no authorization-server metadata for %s: %w", ErrUnsupportedServer, issuer, errors.Join(errs...))
}

func validateAuthServer(as *authServer) error {
	iu, err := httpsURL(as.Issuer)
	if err != nil {
		return err
	}
	for _, ep := range []struct {
		name, value string
		required    bool
	}{
		{"authorization_endpoint", as.AuthorizationEndpoint, true},
		{"token_endpoint", as.TokenEndpoint, true},
		{"revocation_endpoint", as.RevocationEndpoint, false},
		{"registration_endpoint", as.RegistrationEndpoint, false},
	} {
		if ep.value == "" {
			if ep.required {
				return fmt.Errorf("%w: no %s", ErrUnsupportedServer, ep.name)
			}
			continue
		}
		u, err := httpsURL(ep.value)
		if err != nil {
			return fmt.Errorf("%s: %w", ep.name, err)
		}
		if !strings.EqualFold(u.Host, iu.Host) {
			return fmt.Errorf("%w: %s %q, issuer %q", ErrEndpointOffOrigin, ep.name, ep.value, as.Issuer)
		}
	}
	if !slices.Contains(as.CodeChallengeMethodsSupported, "S256") {
		return fmt.Errorf("%w: S256 PKCE is not advertised", ErrUnsupportedServer)
	}
	// RFC 8414 §2: an omitted grant_types_supported means
	// ["authorization_code", "implicit"]; omitted response types are not
	// defaulted, so only a list that is present is checked.
	if len(as.GrantTypesSupported) > 0 && !slices.Contains(as.GrantTypesSupported, "authorization_code") {
		return fmt.Errorf("%w: the authorization_code grant is not advertised", ErrUnsupportedServer)
	}
	if len(as.ResponseTypesSupported) > 0 && !slices.Contains(as.ResponseTypesSupported, "code") {
		return fmt.Errorf("%w: the code response type is not advertised", ErrUnsupportedServer)
	}
	return nil
}

// getJSON GETs an https URL and decodes a 2xx JSON body into v.
func getJSON(ctx context.Context, c *http.Client, rawURL string, v any) error {
	if _, err := httpsURL(rawURL); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("mcpauth: GET %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	body, err := readCapped(resp.Body)
	if err != nil {
		return fmt.Errorf("mcpauth: GET %s: %w", rawURL, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("mcpauth: GET %s: HTTP %d", rawURL, resp.StatusCode)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("mcpauth: decode %s: %w", rawURL, err)
	}
	return nil
}

func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxDocument+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxDocument {
		return nil, ErrDocumentTooLarge
	}
	return b, nil
}

// httpsURL parses an absolute https URL with a host.
func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return nil, fmt.Errorf("mcpauth: %q is not an absolute URL", raw)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("%w: %q", ErrInsecureURL, raw)
	}
	return u, nil
}

// normalize canonicalises a resource URL for comparison: lower-case scheme
// and host, no default port, no fragment, no trailing slash.
func normalize(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		u.Host = u.Hostname()
	}
	u.Fragment, u.RawFragment = "", ""
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = strings.TrimSuffix(u.RawPath, "/")
	return u.String()
}

// sameIssuer compares issuers exactly, modulo the trailing slash providers
// are inconsistent about.
func sameIssuer(a, b string) bool {
	return a != "" && strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

// bearerParams parses the auth-params of a Bearer challenge in a
// WWW-Authenticate value (RFC 9110 §11.6.1), which may hold several
// challenges. It reports false when no Bearer challenge is present.
func bearerParams(header string) (map[string]string, bool) {
	s := header
	var params map[string]string
	for s = strings.TrimLeft(s, " ,"); s != ""; s = strings.TrimLeft(s, " ,") {
		// A token followed by '=' is an auth-param of the current challenge;
		// any other token starts a new challenge.
		tok, rest := splitToken(s)
		if tok == "" {
			return params, params != nil
		}
		rest = strings.TrimLeft(rest, " ")
		if strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") {
			val, after := splitValue(strings.TrimLeft(rest[1:], " "))
			if params != nil {
				params[strings.ToLower(tok)] = val
			}
			s = after
			continue
		}
		if params != nil {
			return params, true // the Bearer challenge ended
		}
		if strings.EqualFold(tok, "Bearer") {
			params = map[string]string{}
		}
		s = rest
	}
	return params, params != nil
}

func splitToken(s string) (string, string) {
	i := strings.IndexAny(s, " =,\t")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

// splitValue reads a token or a quoted-string with backslash escapes.
func splitValue(s string) (string, string) {
	if !strings.HasPrefix(s, `"`) {
		i := strings.IndexAny(s, " ,")
		if i < 0 {
			return s, ""
		}
		return s[:i], s[i:]
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), s[i+1:]
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), ""
}

// defaultClient is the netguard-guarded client used when a caller passes nil.
func defaultClient() *http.Client {
	return &http.Client{Transport: netguard.New().Transport(), Timeout: 30 * time.Second}
}

// noRedirects returns a shallow copy of c (or the default client) that never
// follows a redirect: a metadata document or a registration must come from
// the URL that was asked, never from wherever it points.
func noRedirects(c *http.Client) *http.Client {
	if c == nil {
		c = defaultClient()
	}
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}
