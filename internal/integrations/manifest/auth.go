package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	gojsonschema "github.com/google/jsonschema-go/jsonschema"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/tmpl"
)

// Auth kinds a ConnectionSpec can declare. They are also the auth_kind a
// connection row records, with two exceptions: delegated never has a row, and
// an mcp_oauth connection is recorded (and listed) as oauth2, the grant it is.
const (
	AuthOAuth2    = "oauth2"
	AuthAPIKey    = "api_key"
	AuthBasic     = "basic"
	AuthDelegated = "delegated"
	AuthMcpOAuth  = "mcp_oauth"
)

// The values each enum-like field of the manifest may take. The validators
// below and the published JSON Schema (package schema) both read these.
var (
	AuthLocations       = []string{"header", "query"}
	ScopeSeparators     = []string{" ", ","}
	PKCEMethods         = []string{"S256", "plain"}
	RevokeMethods       = []string{"POST", "DELETE", "GET"}
	RevokeClientAuths   = []string{"none", "basic"}
	RevokeTokenLocation = []string{"form", "json", "query", "bearer"}
	ProbeMethods        = []string{"GET", "POST"}
	// McpOAuthResources are the values of mcp_oauth.resource: send RFC 8707
	// resource=<mcp.url> (the default), or omit it.
	McpOAuthResources = []string{"send", "omit"}
	// McpOAuthClientRegistrations are the client identity sources of
	// mcp_oauth.client_registration; this order is the default.
	McpOAuthClientRegistrations = []string{"preregistered", "cimd", "dcr"}
)

// ExecutorPrefix marks an action implemented by a registered Go function.
const ExecutorPrefix = "go:"

// ParamVar is how a URL template names a connection param:
// {{ connection.params.<name> }}.
const ParamVar = "connection.params."

var (
	ParamNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	BrokerPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	ExecutorPattern   = regexp.MustCompile(`^go:([a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*)$`)
	KeywordPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9 _.+-]*$`)
	HeaderNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	QueryNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	urlParamPattern   = regexp.MustCompile(`^\{\{\s*connection\.params\.([a-z][a-z0-9_]*)\s*\}\}$`)
	// hostLabel is one DNS label: what a param may expand to inside a host.
	hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

	// forbiddenCredentialHeaders are headers a declared credential may never be
	// written into: they route, frame or identify the request, not authorize it.
	forbiddenCredentialHeaders = map[string]bool{
		"host": true, "cookie": true, "content-length": true, "content-type": true, "transfer-encoding": true,
		"connection": true, "upgrade": true, "te": true, "trailer": true, "proxy-authorization": true,
		"x-forwarded-for": true, "x-forwarded-host": true, "x-forwarded-proto": true, "forwarded": true,
	}
	// reservedAuthorizeParams are set by the flow itself.
	reservedAuthorizeParams = map[string]bool{
		"response_type": true, "client_id": true, "redirect_uri": true, "scope": true, "state": true,
		"code_challenge": true, "code_challenge_method": true,
	}
)

// AuthKind names the arm an AuthMethod sets ("" for none).
func AuthKind(a *reliantv1.AuthMethod) string {
	switch a.GetMethod().(type) {
	case *reliantv1.AuthMethod_Oauth2:
		return AuthOAuth2
	case *reliantv1.AuthMethod_ApiKey:
		return AuthAPIKey
	case *reliantv1.AuthMethod_Basic:
		return AuthBasic
	case *reliantv1.AuthMethod_Delegated:
		return AuthDelegated
	case *reliantv1.AuthMethod_McpOauth:
		return AuthMcpOAuth
	}
	return ""
}

// AccessScopePattern is one access scope a delegated method grants or an
// action requires: "obs:read", "deploy:config:read".
var AccessScopePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*(:[a-z][a-z0-9-]*)+$`)

func validateAccessScopes(where string, scopes []string) error {
	seen := map[string]bool{}
	for _, s := range scopes {
		if !AccessScopePattern.MatchString(s) {
			return fmt.Errorf("%s: %q must match %s", where, s, AccessScopePattern)
		}
		if seen[s] {
			return fmt.Errorf("%s: %q is listed twice", where, s)
		}
		seen[s] = true
	}
	return nil
}

// ScopedDelegated reports whether a is a delegated method that declares the
// scopes it grants: an authority for the actions it covers (DelegatedServes),
// not a way to connect.
func ScopedDelegated(a *reliantv1.AuthMethod) bool {
	return AuthKind(a) == AuthDelegated && len(a.GetDelegated().GetScopes()) > 0
}

// DelegatedServes reports whether the delegated method a may stand in for a
// call that needs required: an unscoped method serves every call of its
// integration; a scoped one only a call that names its required scopes and
// all of them are among the method's. A call that names none (a trigger, a
// picker, an action that declares none) is never served by a scoped method.
func DelegatedServes(a *reliantv1.AuthMethod, required []string) bool {
	if AuthKind(a) != AuthDelegated {
		return false
	}
	grants := a.GetDelegated().GetScopes()
	if len(grants) == 0 {
		return true
	}
	if len(required) == 0 {
		return false
	}
	for _, r := range required {
		if !slices.Contains(grants, r) {
			return false
		}
	}
	return true
}

// ConnectMethods are the connection's ways to connect: every declared method
// but a scoped delegated one, which serves only the actions it covers.
func ConnectMethods(conn *reliantv1.ConnectionSpec) []*reliantv1.AuthMethod {
	out := make([]*reliantv1.AuthMethod, 0, len(conn.GetAuth()))
	for _, a := range conn.GetAuth() {
		if !ScopedDelegated(a) {
			out = append(out, a)
		}
	}
	return out
}

// Method returns the connection's method of the given kind.
func Method(conn *reliantv1.ConnectionSpec, kind string) (*reliantv1.AuthMethod, bool) {
	for _, a := range conn.GetAuth() {
		if AuthKind(a) == kind {
			return a, true
		}
	}
	return nil, false
}

// ExecutorName returns <name> for an action whose executor is "go:<name>".
func ExecutorName(a *reliantv1.ActionSpec) (string, bool) {
	m := ExecutorPattern.FindStringSubmatch(a.GetExecutor())
	if m == nil {
		return "", false
	}
	return m[1], true
}

// ActionSchemas returns an action's params and output as JSON Schema
// documents: what the builder renders forms from and what a catalog entry
// serves. An action that declares neither gets an empty object schema, so a
// caller never has to special-case nil.
func ActionSchemas(a *reliantv1.ActionSpec) (params, output map[string]any) {
	params = map[string]any{"type": "object"}
	if a.GetParams() != nil {
		params = a.GetParams().AsMap()
	}
	output = map[string]any{"type": "object"}
	if a.GetOutput().GetSchema() != nil {
		output = a.GetOutput().GetSchema().AsMap()
	}
	return params, output
}

// ExpandURL fills a catalog URL template's connection params. values maps a
// variable ("connection.params.shop") to its value. A host label must expand
// to exactly one lower-cased DNS label, so a value can pick a tenant but never
// add a label, a port, a path or a userinfo; path segments are
// percent-escaped. Anything but a connection param is refused: the template
// was validated at load, so a CEL expression here is a defect.
func ExpandURL(raw string, values map[string]string) (*url.URL, error) {
	if !tmpl.HasExpr(raw) {
		return url.Parse(raw)
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, fmt.Errorf("url template %q is not absolute", raw)
	}
	hostEnd := strings.IndexAny(rest, "/?#")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	labels := hostLabels(rest[:hostEnd])
	for i, label := range labels {
		if !tmpl.HasExpr(label) {
			continue
		}
		name, ok := urlParamName(label)
		if !ok {
			return nil, fmt.Errorf("url template %q: a host label must be exactly {{ connection.params.<name> }}", raw)
		}
		v, ok := values[ParamVar+name]
		v = strings.ToLower(v)
		if !ok || !hostLabel.MatchString(v) {
			return nil, fmt.Errorf("connection param %q must be a single DNS label (letters, digits and inner hyphens)", name)
		}
		labels[i] = v
	}
	tail, err := expandPath(rest[hostEnd:], values)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(scheme + "://" + strings.Join(labels, ".") + tail)
	if err != nil {
		return nil, err
	}
	if u.User != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("url template %q expanded to an invalid host", raw)
	}
	return u, nil
}

func expandPath(s string, values map[string]string) (string, error) {
	var b strings.Builder
	for {
		open := strings.Index(s, "{{")
		if open < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		closeIdx := strings.Index(s[open:], "}}")
		if closeIdx < 0 {
			return "", fmt.Errorf("unterminated {{ in %q", s)
		}
		name, ok := urlParamName(s[open : open+closeIdx+2])
		if !ok {
			return "", fmt.Errorf("only {{ connection.params.<name> }} may appear in a catalog URL")
		}
		v, ok := values[ParamVar+name]
		if !ok || v == "" {
			return "", fmt.Errorf("connection param %q has no value", name)
		}
		b.WriteString(s[:open])
		b.WriteString(url.PathEscape(v))
		s = s[open+closeIdx+2:]
	}
}

func urlParamName(segment string) (string, bool) {
	m := urlParamPattern.FindStringSubmatch(segment)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// checkCatalogURL validates a catalog-fixed URL template (base_url, OAuth
// endpoints, probe and revoke URLs): https, no userinfo, and only declared
// connection params interpolated. A templated host label is the leftmost one
// and is followed by at least two literal labels, so the domain is always
// the catalog's. It returns the literal host for an untemplated URL, or "".
func checkCatalogURL(raw string, params map[string]bool, extraVars ...string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("is required")
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || scheme != "https" {
		return "", fmt.Errorf("%q must be an https URL", raw)
	}
	hostEnd := strings.IndexAny(rest, "/?#")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	host := rest[:hostEnd]
	if strings.ContainsAny(host, "@") {
		return "", fmt.Errorf("%q must have no userinfo", raw)
	}
	labels := hostLabels(host)
	templated := false
	for i, label := range labels {
		if !tmpl.HasExpr(label) {
			continue
		}
		name, ok := urlParamName(label)
		if !ok {
			return "", fmt.Errorf("a templated host label must be exactly {{ connection.params.<name> }}, not %q", label)
		}
		if !params[name] {
			return "", fmt.Errorf("unknown connection param %q", name)
		}
		if i != 0 || len(labels) < 3 {
			return "", fmt.Errorf("a templated host label must be the leftmost, followed by at least two literal labels, so the domain stays fixed")
		}
		templated = true
	}
	for _, seg := range templateSegments(rest[hostEnd:]) {
		if name, ok := urlParamName(seg); ok {
			if !params[name] {
				return "", fmt.Errorf("unknown connection param %q", name)
			}
			continue
		}
		allowed := false
		for _, v := range extraVars {
			if regexp.MustCompile(`^\{\{\s*` + regexp.QuoteMeta(v) + `\s*\}\}$`).MatchString(seg) {
				allowed = true
			}
		}
		if !allowed {
			return "", fmt.Errorf("only {{ connection.params.<name> }} may be interpolated, not %s", seg)
		}
	}
	if templated {
		return "", nil
	}
	u, err := url.Parse(strings.NewReplacer("{{", "x", "}}", "x").Replace(raw))
	if err != nil {
		return "", fmt.Errorf("%q: %w", raw, err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("%q must have a host", raw)
	}
	return strings.ToLower(u.Host), nil
}

// hostLabels splits a host template on dots that are outside {{ }}, so
// "{{ connection.params.shop }}.myshopify.com" is three labels, not five.
func hostLabels(host string) []string {
	var labels []string
	depth, start := 0, 0
	for i := 0; i < len(host); i++ {
		switch {
		case strings.HasPrefix(host[i:], "{{"):
			depth++
			i++
		case strings.HasPrefix(host[i:], "}}") && depth > 0:
			depth--
			i++
		case host[i] == '.' && depth == 0:
			labels = append(labels, host[start:i])
			start = i + 1
		}
	}
	return append(labels, host[start:])
}

// templateSegments returns every {{ ... }} in s, braces included.
func templateSegments(s string) []string {
	var out []string
	for {
		open := strings.Index(s, "{{")
		if open < 0 {
			return out
		}
		closeIdx := strings.Index(s[open:], "}}")
		if closeIdx < 0 {
			return append(out, s[open:])
		}
		out = append(out, s[open:open+closeIdx+2])
		s = s[open+closeIdx+2:]
	}
}

// validateConnection checks the auth declaration. It returns the set of hosts
// the connection's requests may reach (the literal base_url host, if any, plus
// allowed_hosts) and whether base_url is templated.
func validateConnection(conn *reliantv1.ConnectionSpec, trust Trust) (allowed map[string]bool, templatedBase bool, err error) {
	params := map[string]bool{}
	for i, p := range conn.GetConnectionParams() {
		where := fmt.Sprintf("connection.connection_params[%d]", i)
		if !ParamNamePattern.MatchString(p.GetName()) {
			return nil, false, fmt.Errorf("%s.name %q must match %s", where, p.GetName(), ParamNamePattern)
		}
		if params[p.GetName()] {
			return nil, false, fmt.Errorf("%s: %q is declared twice", where, p.GetName())
		}
		for _, bad := range []string{"secret", "password", "token", "key", "credential"} {
			if strings.Contains(p.GetName(), bad) {
				return nil, false, fmt.Errorf("%s: %q reads like a credential; connection params are stored and returned in the clear, so a secret belongs to an auth method", where, p.GetName())
			}
		}
		params[p.GetName()] = true
		if p.GetPattern() != "" {
			re, err := regexp.Compile("^(?:" + p.GetPattern() + ")$")
			if err != nil {
				return nil, false, fmt.Errorf("%s.pattern: %w", where, err)
			}
			if p.GetDefaultValue() != "" && !re.MatchString(p.GetDefaultValue()) {
				return nil, false, fmt.Errorf("%s.default_value does not match its pattern", where)
			}
		}
	}

	allowed = map[string]bool{}
	if conn.GetBaseUrl() != "" {
		host, err := checkCatalogURL(conn.GetBaseUrl(), params)
		if err != nil {
			return nil, false, fmt.Errorf("connection.base_url: %w", err)
		}
		if host != "" {
			allowed[host] = true
		} else {
			templatedBase = true
		}
	}
	for _, h := range conn.GetAllowedHosts() {
		if h == "" || strings.ContainsAny(h, "/:@ {}") {
			return nil, false, fmt.Errorf("connection.allowed_hosts: %q must be a bare hostname", h)
		}
		allowed[strings.ToLower(h)] = true
	}

	if conn.GetAllowAnyPublicHost() {
		if trust != TrustCurated {
			return nil, false, fmt.Errorf("allow_any_public_host is only valid in curated manifests")
		}
		if len(conn.GetAuth()) > 0 && !conn.GetAuthOptional() {
			return nil, false, fmt.Errorf("allow_any_public_host requires auth_optional: a credential is only ever attached when the caller names one")
		}
		if conn.GetBaseUrl() != "" || len(conn.GetConnectionParams()) > 0 || conn.GetProbe() != nil {
			return nil, false, fmt.Errorf("allow_any_public_host takes no base_url, connection_params or probe")
		}
	}
	if conn.GetRequiresAllowedHosts() {
		if !conn.GetAllowAnyPublicHost() {
			return nil, false, fmt.Errorf("requires_allowed_hosts is only valid with allow_any_public_host: other integrations are held to their manifest's hosts")
		}
		if !hasPastedCredential(conn) {
			return nil, false, fmt.Errorf("requires_allowed_hosts needs an api_key or basic connection.auth method")
		}
	}
	if u := conn.GetUse(); u != nil {
		if err := validateConnectionUse(u, conn); err != nil {
			return nil, false, err
		}
	}
	if conn.GetAuthOptional() && len(conn.GetAuth()) == 0 {
		return nil, false, fmt.Errorf("connection.auth_optional needs at least one connection.auth method")
	}

	seen := map[string]bool{}
	hasOAuth := false
	for i, a := range conn.GetAuth() {
		where := fmt.Sprintf("connection.auth[%d]", i)
		kind := AuthKind(a)
		if kind == "" {
			return nil, false, fmt.Errorf("%s: exactly one of oauth2, api_key, basic, delegated or mcp_oauth is required", where)
		}
		if seen[kind] {
			return nil, false, fmt.Errorf("%s: %s is declared twice", where, kind)
		}
		seen[kind] = true
		switch kind {
		case AuthOAuth2:
			hasOAuth = true
			if conn.GetAllowAnyPublicHost() {
				return nil, false, fmt.Errorf("%s: oauth2 cannot be combined with allow_any_public_host", where)
			}
			if err := validateOAuth2(a.GetOauth2(), params); err != nil {
				return nil, false, fmt.Errorf("%s.oauth2.%w", where, err)
			}
		case AuthAPIKey:
			if err := validateAPIKey(a.GetApiKey(), conn); err != nil {
				return nil, false, fmt.Errorf("%s.api_key%w", where, err)
			}
		case AuthBasic:
			if up := a.GetBasic().GetUsernameParam(); up != "" && !params[up] {
				return nil, false, fmt.Errorf("%s.basic.username_param %q is not a connection param", where, up)
			}
		case AuthDelegated:
			if conn.GetAllowAnyPublicHost() {
				return nil, false, fmt.Errorf("%s: delegated cannot be combined with allow_any_public_host", where)
			}
			if !BrokerPattern.MatchString(a.GetDelegated().GetBroker()) {
				return nil, false, fmt.Errorf("%s.delegated.broker %q must match %s", where, a.GetDelegated().GetBroker(), BrokerPattern)
			}
			if err := validateAccessScopes(where+".delegated.scopes", a.GetDelegated().GetScopes()); err != nil {
				return nil, false, err
			}
		case AuthMcpOAuth:
			hasOAuth = true
			if conn.GetAllowAnyPublicHost() {
				return nil, false, fmt.Errorf("%s: mcp_oauth cannot be combined with allow_any_public_host", where)
			}
			if err := validateMcpOAuthMethod(a.GetMcpOauth()); err != nil {
				return nil, false, fmt.Errorf("%s.mcp_oauth.%w", where, err)
			}
		}
	}
	if conn.GetProbe().GetMcpTool() != "" && !seen[AuthMcpOAuth] {
		return nil, false, fmt.Errorf("connection.probe.mcp_tool needs an mcp_oauth auth method")
	}
	if conn.GetProbe() != nil {
		if err := validateProbe(conn.GetProbe(), conn, params, allowed); err != nil {
			return nil, false, err
		}
	} else if hasOAuth {
		return nil, false, fmt.Errorf("connection.probe is required with oauth2 and mcp_oauth: it names the account a new connection acts as")
	}
	return allowed, templatedBase, nil
}

func validateOAuth2(o *reliantv1.OAuth2Auth, params map[string]bool) error {
	if _, err := checkCatalogURL(o.GetAuthorizeUrl(), params); err != nil {
		return fmt.Errorf("authorize_url: %w", err)
	}
	if _, err := checkCatalogURL(o.GetTokenUrl(), params); err != nil {
		return fmt.Errorf("token_url: %w", err)
	}
	if err := validateScopes(o.GetScopes()); err != nil {
		return err
	}
	if err := checkOneOf("scope_separator", o.GetScopeSeparator(), ScopeSeparators); err != nil {
		return err
	}
	if err := checkOneOf("pkce", o.GetPkce(), PKCEMethods); err != nil {
		return err
	}
	if expr := o.GetSenderId(); expr != "" {
		if err := tmpl.ValidateExpr(expr); err != nil {
			return fmt.Errorf("sender_id: %w", err)
		}
	}
	if err := checkAuthorizeParams(o.GetAuthorizeParams()); err != nil {
		return err
	}
	if r := o.GetRevoke(); r != nil {
		if _, err := checkCatalogURL(r.GetUrl(), params, "client_id"); err != nil {
			return fmt.Errorf("revoke.url: %w", err)
		}
		for _, c := range []struct {
			name, value string
			allowed     []string
		}{
			{"revoke.method", r.GetMethod(), RevokeMethods},
			{"revoke.client_auth", r.GetClientAuth(), RevokeClientAuths},
			{"revoke.token_in", r.GetTokenIn(), RevokeTokenLocation},
		} {
			if err := checkOneOf(c.name, c.value, c.allowed); err != nil {
				return err
			}
		}
		if r.GetTokenParam() != "" && !QueryNamePattern.MatchString(r.GetTokenParam()) {
			return fmt.Errorf("revoke.token_param %q is not a valid parameter name", r.GetTokenParam())
		}
	}
	return nil
}

// checkAuthorizeParams applies the refusals every OAuth method's
// authorize_params share.
func checkAuthorizeParams(params map[string]string) error {
	for k, v := range params {
		if reservedAuthorizeParams[k] {
			return fmt.Errorf("authorize_params: %q is set by the flow itself", k)
		}
		if k == "" || strings.ContainsAny(k+v, "\r\n") {
			return fmt.Errorf("authorize_params: %q is not a valid parameter", k)
		}
	}
	return nil
}

// validateScopes refuses a scope list entry that is not exactly one scope.
func validateScopes(scopes []string) error {
	for i, s := range scopes {
		if s == "" || strings.ContainsAny(s, " ,\t\r\n") {
			return fmt.Errorf("scopes[%d] %q must be one non-empty scope", i, s)
		}
	}
	return nil
}

// validateConnectionUse checks a shared connection's own fields; LoadFS
// checks that use.integration names a loaded oauth2 manifest
// (CheckConnectionUses).
func validateConnectionUse(u *reliantv1.ConnectionUse, conn *reliantv1.ConnectionSpec) error {
	if len(conn.GetAuth()) > 0 {
		return fmt.Errorf("connection.use and connection.auth are mutually exclusive: an integration connects through another's grant or declares its own")
	}
	if conn.GetAllowAnyPublicHost() {
		return fmt.Errorf("connection.use cannot be combined with allow_any_public_host")
	}
	if !IDPattern.MatchString(u.GetIntegration()) {
		return fmt.Errorf("connection.use.integration %q must be an integration id (%s)", u.GetIntegration(), IDPattern)
	}
	if len(u.GetScopes()) == 0 {
		return fmt.Errorf("connection.use.scopes is required: what this integration needs on the %s grant", u.GetIntegration())
	}
	if err := validateScopes(u.GetScopes()); err != nil {
		return fmt.Errorf("connection.use.%w", err)
	}
	return nil
}

// validateMcpOAuthMethod checks an mcp_oauth method's own fields; its errors
// start with the field name, for the caller to prefix the path.
// validateMcpOAuth checks what the method needs from the rest of the
// manifest.
func validateMcpOAuthMethod(o *reliantv1.McpOAuthAuth) error {
	if err := validateScopes(o.GetScopes()); err != nil {
		return err
	}
	if as := o.GetAuthorizationServer(); as != "" {
		if tmpl.HasExpr(as) {
			return fmt.Errorf("authorization_server must be a literal URL, not templated")
		}
		if _, err := parseHTTPS(as); err != nil {
			return fmt.Errorf("authorization_server: %w", err)
		}
	}
	if err := checkOneOf("resource", o.GetResource(), McpOAuthResources); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, c := range o.GetClientRegistration() {
		if err := checkOneOf(fmt.Sprintf("client_registration[%d]", i), c, McpOAuthClientRegistrations); err != nil {
			return err
		}
		if c == "" || seen[c] {
			return fmt.Errorf("client_registration[%d] %q must name a source, each once", i, c)
		}
		seen[c] = true
	}
	if _, ok := o.GetAuthorizeParams()["resource"]; ok {
		return fmt.Errorf(`authorize_params: "resource" is set by the flow itself (see mcp_oauth.resource)`)
	}
	return checkAuthorizeParams(o.GetAuthorizeParams())
}

// validateMcpOAuth applies the mcp_oauth rules that reach outside the
// connection: the method needs a curated manifest with an mcp block, and a
// probe's mcp_tool must be in its snapshot.
func validateMcpOAuth(m *reliantv1.IntegrationManifest, trust Trust) error {
	conn := m.GetConnection()
	if _, ok := Method(conn, AuthMcpOAuth); ok {
		if trust != TrustCurated {
			return fmt.Errorf("connection.auth: mcp_oauth may only be declared by curated integrations")
		}
		if m.GetMcp() == nil {
			return fmt.Errorf("connection.auth: mcp_oauth needs an mcp block, whose url is the server it signs in to")
		}
	}
	if tool := conn.GetProbe().GetMcpTool(); tool != "" {
		if _, ok := McpSnapshotTool(m, tool); !ok {
			return fmt.Errorf("connection.probe.mcp_tool %q is not a tool in mcp.snapshot", tool)
		}
	}
	return nil
}

// validateReliantToken applies the rules of an api_key method's
// reliant_token: Reliant mints that key itself, acting as the signed-in
// person, so the manifest that asks for one must be curated (reviewed in this
// repository) and must send it to exactly one fixed origin: a literal
// base_url, no connection params that could pick a host, no extra allowed
// hosts. Its scopes must be ones forge's access tokens know, each once.
func validateReliantToken(conn *reliantv1.ConnectionSpec, trust Trust) error {
	m, ok := Method(conn, AuthAPIKey)
	if !ok || m.GetApiKey().GetReliantToken() == nil {
		return nil
	}
	const where = "connection.auth.api_key.reliant_token"
	if trust != TrustCurated {
		return fmt.Errorf("%s may only be declared by curated integrations", where)
	}
	if conn.GetBaseUrl() == "" || tmpl.HasExpr(conn.GetBaseUrl()) {
		return fmt.Errorf("%s needs a literal connection.base_url: a token Reliant mints is only ever sent to one fixed origin", where)
	}
	if len(conn.GetConnectionParams()) > 0 || len(conn.GetAllowedHosts()) > 0 || conn.GetAllowAnyPublicHost() || conn.GetUse() != nil {
		return fmt.Errorf("%s cannot be combined with connection_params, allowed_hosts, allow_any_public_host or use", where)
	}
	scopes := m.GetApiKey().GetReliantToken().GetScopes()
	if len(scopes) == 0 {
		return fmt.Errorf("%s.scopes: at least one scope is required", where)
	}
	seen := map[string]bool{}
	for _, list := range []struct {
		field  string
		scopes []string
	}{{"scopes", scopes}, {"optional_scopes", m.GetApiKey().GetReliantToken().GetOptionalScopes()}} {
		for _, raw := range list.scopes {
			if _, ok := fat.ParseScope(raw); !ok {
				return fmt.Errorf("%s.%s: %q is not an access-token scope", where, list.field, raw)
			}
			if seen[raw] {
				return fmt.Errorf("%s.%s: %q is listed twice (a scope is required or optional, once)", where, list.field, raw)
			}
			seen[raw] = true
		}
	}
	return nil
}

// validateAPIKey returns errors that begin with "." or ":" so the caller can
// prefix the field path.
func validateAPIKey(k *reliantv1.ApiKeyAuth, conn *reliantv1.ConnectionSpec) error {
	if strings.ContainsAny(k.GetPrefix(), "\r\n") {
		return fmt.Errorf(".prefix must be one line")
	}
	if k.GetIn() == "" && k.GetName() == "" {
		if !conn.GetAllowAnyPublicHost() {
			return fmt.Errorf(": in and name are required; only an allow_any_public_host integration may leave the header to each connection")
		}
		if k.GetPrefix() != "" {
			return fmt.Errorf(": prefix needs in and name")
		}
		return nil
	}
	if k.GetIn() == "" || k.GetName() == "" {
		return fmt.Errorf(": in and name are set together")
	}
	if err := checkOneOf(".in", k.GetIn(), AuthLocations); err != nil {
		return err
	}
	switch k.GetIn() {
	case "header":
		if !HeaderNamePattern.MatchString(k.GetName()) {
			return fmt.Errorf(".name %q is not a valid header name", k.GetName())
		}
		if forbiddenCredentialHeaders[strings.ToLower(k.GetName())] {
			return fmt.Errorf(".name: header %q cannot carry a credential", k.GetName())
		}
	case "query":
		if !QueryNamePattern.MatchString(k.GetName()) {
			return fmt.Errorf(".name %q is not a valid query parameter name", k.GetName())
		}
	}
	return nil
}

func validateProbe(p *reliantv1.IdentityProbe, conn *reliantv1.ConnectionSpec, params, allowed map[string]bool) error {
	if err := checkOneOf("connection.probe.method", p.GetMethod(), ProbeMethods); err != nil {
		return err
	}
	if p.GetMcpTool() != "" {
		// The probe calls the tool with no arguments; ok, external_id and
		// label read its result.
		if p.GetUrl() != "" || p.GetPath() != "" || p.GetMethod() != "" || len(p.GetHeaders()) > 0 || p.GetBody() != nil {
			return fmt.Errorf("connection.probe.mcp_tool takes no url, path, method, headers or body")
		}
	} else if (p.GetUrl() == "") == (p.GetPath() == "") {
		return fmt.Errorf("connection.probe needs exactly one of url or path (or mcp_tool)")
	}
	if p.GetPath() != "" {
		if conn.GetBaseUrl() == "" {
			return fmt.Errorf("connection.probe.path needs connection.base_url")
		}
		if err := checkPath(p.GetPath()); err != nil {
			return fmt.Errorf("connection.probe.path: %w", err)
		}
		for _, seg := range templateSegments(p.GetPath()) {
			if name, ok := urlParamName(seg); !ok || !params[name] {
				return fmt.Errorf("connection.probe.path: only declared {{ connection.params.<name> }} may be interpolated, not %s", seg)
			}
		}
	} else if p.GetUrl() != "" {
		host, err := checkCatalogURL(p.GetUrl(), params)
		if err != nil {
			return fmt.Errorf("connection.probe.url: %w", err)
		}
		if host != "" && !allowed[host] {
			return fmt.Errorf("connection.probe.url host %q is outside base_url and allowed_hosts", host)
		}
	}
	for k, v := range p.GetHeaders() {
		if !HeaderNamePattern.MatchString(k) || strings.ContainsAny(v, "\r\n") || tmpl.HasExpr(v) {
			return fmt.Errorf("connection.probe.headers: %q must be a literal header", k)
		}
	}
	if err := validateProbeBody(p); err != nil {
		return err
	}
	if p.GetExternalId() == "" {
		return fmt.Errorf("connection.probe.external_id is required")
	}
	for name, expr := range map[string]string{"ok": p.GetOk(), "external_id": p.GetExternalId(), "label": p.GetLabel(), "sender_id": p.GetSenderId()} {
		if expr == "" {
			continue
		}
		if err := tmpl.ValidateExpr(expr); err != nil {
			return fmt.Errorf("connection.probe.%s: %w", name, err)
		}
	}
	return nil
}

// MaxProbeBodyBytes bounds connection.probe.body, encoded: a probe asks one
// "who am I" question, never carries a payload.
const MaxProbeBodyBytes = 8 << 10

// ProbeBody is the request body a probe sends: its literal body encoded as
// JSON, or nil when it declares none. Load-time validation and the runtime
// both encode it here, so the bytes checked are the bytes sent.
func ProbeBody(p *reliantv1.IdentityProbe) ([]byte, error) {
	if p.GetBody() == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p.GetBody().AsInterface()); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// validateProbeBody checks a probe's body: an object, sent only by POST, with
// nothing in it a template could fill. A probe runs before the connection is
// trusted, so it never interpolates anything into what it sends.
func validateProbeBody(p *reliantv1.IdentityProbe) error {
	if p.GetBody() == nil {
		return nil
	}
	if p.GetMethod() != "POST" {
		return fmt.Errorf("connection.probe.body needs method POST")
	}
	obj, ok := p.GetBody().AsInterface().(map[string]any)
	if !ok {
		return fmt.Errorf("connection.probe.body must be a JSON object")
	}
	if where := templatedString(obj, "connection.probe.body"); where != "" {
		return fmt.Errorf("%s: a probe body is a literal; {{ }} is not allowed", where)
	}
	for k := range p.GetHeaders() {
		if strings.EqualFold(k, "Content-Type") {
			return fmt.Errorf("connection.probe.headers: a probe with a body is sent as application/json; Content-Type is not declared")
		}
	}
	raw, err := ProbeBody(p)
	if err != nil {
		return fmt.Errorf("connection.probe.body: %w", err)
	}
	if len(raw) > MaxProbeBodyBytes {
		return fmt.Errorf("connection.probe.body is %d bytes encoded, more than %d", len(raw), MaxProbeBodyBytes)
	}
	return nil
}

// templatedString is the path of the first key or string in v that holds a
// template opening ({{), or "" when none does. Keys are walked in sorted
// order so the error names the same place every load.
func templatedString(v any, where string) string {
	switch t := v.(type) {
	case string:
		if tmpl.HasExpr(t) {
			return where
		}
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if tmpl.HasExpr(k) {
				return fmt.Sprintf("%s key %q", where, k)
			}
			if got := templatedString(t[k], where+"."+k); got != "" {
				return got
			}
		}
	case []any:
		for i, e := range t {
			if got := templatedString(e, fmt.Sprintf("%s[%d]", where, i)); got != "" {
				return got
			}
		}
	}
	return ""
}

func checkPath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(p, "://") || strings.Contains(p, `\`) {
		return fmt.Errorf("%q must be a path starting with a single /", p)
	}
	return nil
}

// validateKeywords checks what the catalog search index reads.
func validateKeywords(where string, kws []string) error {
	for i, k := range kws {
		if !KeywordPattern.MatchString(k) || len(k) > 40 {
			return fmt.Errorf("%skeywords[%d] %q must be lower-case words (%s), at most 40 characters", where, i, k, KeywordPattern)
		}
	}
	return nil
}

// validateSchema checks that a params or output schema is a JSON Schema the
// runtime and the form generator can both read.
func validateSchema(name string, s map[string]any) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	var schema gojsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := schema.Resolve(nil); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// checkOneOf refuses a value outside allowed; empty means the field's default.
// The message lists the values the way the docs do: "a, b or c".
func checkOneOf(name, value string, allowed []string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}
	quoted := make([]string, len(allowed))
	for i, a := range allowed {
		switch a {
		case " ":
			quoted[i] = "a space"
		case ",":
			quoted[i] = "a comma"
		default:
			quoted[i] = a
		}
	}
	list := quoted[0]
	if n := len(quoted); n > 1 {
		list = strings.Join(quoted[:n-1], ", ") + " or " + quoted[n-1]
	}
	return fmt.Errorf("%s %q must be %s", name, value, list)
}

// hasPastedCredential reports whether conn declares an api_key or basic
// method, the kinds whose connection carries a pinned host list.
func hasPastedCredential(conn *reliantv1.ConnectionSpec) bool {
	for _, a := range conn.GetAuth() {
		if k := AuthKind(a); k == AuthAPIKey || k == AuthBasic {
			return true
		}
	}
	return false
}
