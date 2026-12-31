// Copyright (c) 2025 Reliant Labs

// Package cliconn is how a command reaches a Reliant server: which server and
// credential it uses, the HTTP and SDK clients that carry them, and what a
// failed call says. Commands in cmd/reliant/cmd and cmd/reliant/usercmd share
// it, so it must not link the server graph
// (internal/architecture TestUserCommandsDoNotLinkTheServerGraph).
//
//forge:exclude-contract: the CLI's connection helpers; there is no collaborator to fake
package cliconn

import (
	"context"
	crypto_tls "crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	forgeconfig "github.com/reliant-labs/forge/pkg/config"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/internal/cliauth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/toolexec/transport"
	"github.com/reliant-labs/reliant/sdk/go/reliant"
)

// ============================================================================
// Where the CLI talks to, and with what credential.
//
// Every server-facing command resolves its target here. There is NO stored
// "current" server: the server is always explicit or defaulted, never left
// behind by a previous command. That stateful model (`reliant context`) is
// deleted. It silently repointed a prod-baked binary at a dev stack because
// a context once auto-created against localhost stayed "current".
//
//	server:  --server > RELIANT_SERVER_URL > the build's default
//	token:   RELIANT_TOKEN > the shared credentials file entry for that server
//
// All three are CLIConfig (proto/reliant/config/v1/cli_config.proto), a subtree config
// every end-user command loads; the build's default is the proto default, or
// what a release stamped into internal/config.BuildDefaults.
//
// The credentials file is forge's (forge/pkg/credentials), shared with
// `forge cloud login` and keyed by (server, client). A login to one server is never
// presented to another.
//
// The persistent --server/--gateway flags are deliberately NOT bound to
// package variables: a global that command code can read is a global that
// command code will read. With no variable to reach for, the only way to get a
// server URL is ResolveServer/ResolveConnection.
// ============================================================================

const (
	flagServer  = "server"
	flagGateway = "gateway"

	// The variables behind the flags and the token, named in messages.
	EnvServerURL  = "RELIANT_SERVER_URL"
	EnvGatewayURL = "RELIANT_GATEWAY_URL"
	// EnvToken supplies a bearer for one invocation (CI, scripts), ahead of the
	// stored login. There is no --token flag: `daemon start --token` already
	// means "read a daemon token from stdin", and a second meaning of one flag
	// name is how a secret ends up on a command line and in shell history.
	EnvToken = "RELIANT_TOKEN"
)

// valueSource records where a resolved URL came from, so an error can tell the
// user which value the CLI used and why it picked it.
type valueSource int

const (
	// SourceDefault is the build's default (the proto default, or the
	// release's stamped one).
	SourceDefault valueSource = iota
	// SourceFlag means the user passed the flag explicitly on this invocation.
	SourceFlag
	// SourceEnv means an environment variable (or the config file) supplied
	// the value directly.
	SourceEnv
	// SourceDerived means the value was computed from the resolved server URL.
	SourceDerived
)

// connection is the resolved server + credential pair a cloud-facing command
// should use.
type Connection struct {
	ServerURL    string
	ServerSource valueSource
	// GatewayURL is the daemon gateway endpoint; it tracks the resolved server
	// rather than the default one.
	GatewayURL    string
	GatewaySource valueSource
	// Token is the rlat_ bearer for Authorization headers. Empty until
	// ResolveConnection fills it in.
	Token string
	// TokenFrom names where Token came from (RELIANT_TOKEN or the file path),
	// for diagnostics. Never the token.
	TokenFrom string
	// EnvToken is RELIANT_TOKEN as loaded, trimmed; "" when unset.
	EnvToken string
	// SkipTLSVerify is RELIANT_SKIP_TLS_VERIFY.
	SkipTLSVerify bool
}

// flagChanged reports whether the user passed the named flag on this
// invocation. Precedence keys on "did the user pass it", never on emptiness:
// `--server ""` is an explicit (if odd) choice and must stay distinguishable
// from an unset flag.
func flagChanged(cmd *cobra.Command, name string) bool {
	f := cmd.Flags().Lookup(name)
	return f != nil && f.Changed
}

// BuildConnectionDefaults is the server and gateway this build targets when
// nothing selects one: CLIConfig's proto defaults, overlaid by what a release
// stamped into internal/config.BuildDefaults. A value equal to it is the default
// for provenance; a loaded value that differs came from the environment or
// the config file.
func BuildConnectionDefaults() (server, gateway string) {
	defaults, err := forgeconfig.DefaultsTyped[*config.CLIConfig]()
	if err == nil {
		server, gateway = defaults.GetConnection().GetServerUrl(), defaults.GetConnection().GetGatewayUrl()
	}
	// A stamp the loader refused fails every Load, so only a valid one
	// reaches a command; its keys are env_var names.
	if stamp, err := url.ParseQuery(strings.TrimSpace(config.BuildDefaults)); err == nil {
		if v, ok := stamp[EnvServerURL]; ok && len(v) > 0 {
			server = v[0]
		}
		if v, ok := stamp[EnvGatewayURL]; ok && len(v) > 0 {
			gateway = v[0]
		}
	}
	return server, gateway
}

// ResolveServer resolves WHERE a command talks, without requiring credentials:
//
//	server:   --server > RELIANT_SERVER_URL > the build's default
//	gateway:  --gateway > RELIANT_GATEWAY_URL > the build's default when the
//	          server is the default one, else derived from the resolved server
//
// Commands that need a bearer call ResolveConnection instead. Login is the
// reason this half stands alone: "where do I log in" must not depend on
// already being logged in. The daemon commands use it too: a daemon credential
// lives in the daemon store keyed by this same server, so one machine can run
// daemons against prod and a dev stack, chosen by --server.
func ResolveServer(cmd *cobra.Command) (*Connection, error) {
	cfg, err := config.LoadCLIConfig(cmd)
	if err != nil {
		return nil, err
	}
	c := cfg.GetConnection()
	defaultServer, defaultGateway := BuildConnectionDefaults()
	conn := &Connection{
		ServerURL:     c.GetServerUrl(),
		ServerSource:  SourceDefault,
		EnvToken:      strings.TrimSpace(c.GetToken()),
		SkipTLSVerify: c.GetSkipTlsVerify(),
	}
	switch {
	case flagChanged(cmd, flagServer):
		conn.ServerSource = SourceFlag
	case conn.ServerURL != defaultServer:
		conn.ServerSource = SourceEnv
	}
	conn.GatewayURL, conn.GatewaySource = resolveGateway(cmd, conn, c.GetGatewayUrl(), defaultGateway)
	return conn, nil
}

// ResolveConnection resolves the server (see ResolveServer) plus the bearer:
// RELIANT_TOKEN, else the stored login for THAT server.
func ResolveConnection(cmd *cobra.Command) (*Connection, error) {
	conn, err := ResolveServer(cmd)
	if err != nil {
		return nil, err
	}
	if use, _ := cmd.Flags().GetBool("daemon-session"); use {
		if conn.EnvToken != "" {
			return nil, errors.New("--daemon-session cannot be combined with RELIANT_TOKEN")
		}
		creds, err := auth.ReadDaemonCredentials(conn.ServerURL, "")
		if err != nil {
			return nil, errors.New("reading the server-bound daemon session failed")
		}
		if creds == nil || strings.TrimSpace(creds.PAT) == "" {
			return nil, errors.New("no unambiguous signed-in daemon session exists for this server")
		}
		// Legacy single-account entries may have no Sub hint. The selected
		// opaque credential is still server-bound; the API authenticates its
		// acting user. Never derive or override identity from this local hint.
		normalize := func(s string) string {
			u, e := url.Parse(s)
			if e != nil || u.User != nil || u.Scheme == "" || u.Host == "" {
				return ""
			}
			return strings.ToLower(u.Scheme + "://" + u.Host)
		}
		if normalize(creds.ServerURL) == "" || normalize(creds.ServerURL) != normalize(conn.ServerURL) {
			return nil, errors.New("daemon session belongs to a different server")
		}
		if creds.ExpiresAt != nil && !creds.ExpiresAt.After(time.Now()) {
			return nil, errors.New("daemon session has expired; reconnect the signed-in daemon")
		}
		conn.Token, conn.TokenFrom = creds.PAT, "daemon-session (server-bound signed-in account)"
		return conn, nil
	}
	if conn.EnvToken != "" {
		conn.Token, conn.TokenFrom = conn.EnvToken, EnvToken
		return conn, nil
	}
	cred, path, err := cliauth.Lookup(conn.ServerURL)
	if errors.Is(err, cliauth.ErrNotLoggedIn) {
		return nil, fmt.Errorf("not logged in to %s%s — run 'reliant auth login%s', or set %s",
			conn.DescribeServer(), NotLoggedInReason(err), conn.ServerFlagHint(), EnvToken)
	}
	if err != nil {
		return nil, fmt.Errorf("reading credentials: %w", err)
	}
	conn.Token, conn.TokenFrom = cred.Token, path
	return conn, nil
}

// NotLoggedInReason is " (<why>)" when err says more than cliauth's bare "not
// logged in", else "" — so no message reads "not logged in (not logged in)".
func NotLoggedInReason(err error) string {
	reason := strings.TrimPrefix(err.Error(), cliauth.ErrNotLoggedIn.Error())
	reason = strings.TrimPrefix(reason, ": ")
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}

// ServerFlagHint repeats --server in a suggested command when the user chose
// the server with it, so the suggestion targets the same server.
func (c *Connection) ServerFlagHint() string {
	if c.ServerSource == SourceFlag {
		return " --server " + c.ServerURL
	}
	return ""
}

// resolveGateway applies the gateway precedence to the loaded gateway URL.
// The key rule: a server chosen by --server or RELIANT_SERVER_URL derives its
// own gateway, so switching servers can never leave the gateway pointed at the
// default one.
func resolveGateway(cmd *cobra.Command, conn *Connection, gateway, defaultGateway string) (string, valueSource) {
	if flagChanged(cmd, flagGateway) {
		// An explicitly empty --gateway is not a target (unlike --server,
		// where the empty string is the value asked for): empty is this
		// flag's documented "work it out from the server" setting.
		if gateway != "" {
			return gateway, SourceFlag
		}
		return deriveGatewayURL(conn.ServerURL), SourceDerived
	}
	if gateway != "" && gateway != defaultGateway {
		return gateway, SourceEnv
	}
	if conn.ServerSource == SourceDefault && defaultGateway != "" {
		return defaultGateway, SourceDefault
	}
	return deriveGatewayURL(conn.ServerURL), SourceDerived
}

// deriveGatewayURL computes the gateway endpoint for a server URL by prefixing
// the host, e.g.
//
//	https://api.reliantapi.com -> https://gateway.reliantapi.com
//	https://eu.reliantapi.com  -> https://gateway-eu.reliantapi.com
//	https://reliantapi.com     -> https://gateway.reliantapi.com
//	http://localhost:3110      -> http://localhost:3110 (kept as-is)
func deriveGatewayURL(server string) string {
	parsed, err := url.Parse(server)
	if err != nil {
		return server
	}

	host := parsed.Hostname()
	port := parsed.Port()

	// For localhost/loopback addresses, don't transform the hostname. In local
	// dev the gateway runs on a different port on the same host; without
	// RELIANT_GATEWAY_URL, fall back to the server URL itself — the caller's
	// connect logic reaches the daemon-gateway via the port the user is running.
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return server
	}

	// Count dots to determine whether there is a subdomain:
	// "eu.reliantapi.com" (2 dots) -> gateway-eu.reliantapi.com
	// "reliantapi.com" (1 dot) -> gateway.reliantapi.com
	if strings.Count(host, ".") >= 2 {
		parts := strings.SplitN(host, ".", 2)
		// A leading label that NAMES A DEPLOYMENT rather than a service gets a
		// gateway in the same deployment: gateway-<label>.<domain>.
		// But when the leading label is the SERVICE name `api`, the gateway is
		// its SIBLING service — gateway.<domain> — not a prefixed form of the
		// api host. Prefixing there invents gateway-api.<domain>, which does
		// not exist; that shipped, and the packaged daemon could never reach a
		// gateway. prod is the only env whose host is named for the service
		// rather than the environment, which is why it is the exception.
		if parts[0] == "api" {
			host = "gateway." + parts[1]
		} else {
			host = "gateway-" + parts[0] + "." + parts[1]
		}
	} else {
		host = "gateway." + host
	}

	if port != "" {
		host = host + ":" + port
	}

	parsed.Host = host
	return parsed.String()
}

// DescribeServer renders the target server and where that value came from —
// the two facts a failed request needs to be actionable.
func (c *Connection) DescribeServer() string {
	return c.ServerURL + " (" + c.describeSource(c.ServerSource, flagServer, EnvServerURL) + ")"
}

// DescribeGateway renders the daemon gateway endpoint and its provenance.
func (c *Connection) DescribeGateway() string {
	if c.GatewaySource == SourceDerived {
		return c.GatewayURL + " (derived from server " + c.ServerURL + ")"
	}
	return c.GatewayURL + " (" + c.describeSource(c.GatewaySource, flagGateway, EnvGatewayURL) + ")"
}

func (c *Connection) describeSource(src valueSource, flagName, envName string) string {
	switch src {
	case SourceFlag:
		return "from the --" + flagName + " flag"
	case SourceEnv:
		return "from " + envName
	case SourceDerived:
		return "derived from server " + c.ServerURL
	default:
		return "default — no --" + flagName + " flag and no " + envName
	}
}

// DescribeCredential names which credential is in play, so a rejection can be
// traced to the thing that has to be replaced.
func (c *Connection) DescribeCredential() string {
	switch {
	case c.Token == "":
		return "no credential"
	case c.TokenFrom == EnvToken:
		return "the token in " + EnvToken
	default:
		return "the login stored in " + c.TokenFrom
	}
}

// annotate makes a failed request legible. Transport failures are already
// annotated with the target by the round tripper; what the caller cannot see
// from the raw error is that a *rejected credential* was rejected by a specific
// server — the failure that reads as "my credentials expired" when the real
// cause is talking to the wrong server, or holding a token minted elsewhere.
func (c *Connection) Annotate(err error) error {
	if err == nil {
		return nil
	}
	if hint := scopeMissingHint(err); hint != "" {
		return fmt.Errorf("%w\n  server:     %s\n  credential: %s\n  hint: %s",
			err, c.DescribeServer(), c.DescribeCredential(), hint)
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return fmt.Errorf("%w\n  server:     %s\n  credential: %s\n  hint: the credential must belong to that server — re-authenticate with 'reliant auth login%s'",
			err, c.DescribeServer(), c.DescribeCredential(), c.ServerFlagHint())
	default:
		return err
	}
}

// scopeMissingHint is the fix for a refusal of a credential that is valid
// but narrower than the call (PermissionDenied, reason scope_missing, the
// scope it needs named in the error metadata), or "" for any other error.
// "Re-authenticate" is wrong advice there: the token is fine, and signing in
// again changes nothing. The token needs the scope, or the command needs a
// broader credential.
func scopeMissingHint(err error) string {
	var cerr *connect.Error
	if !errors.As(err, &cerr) || cerr.Code() != connect.CodePermissionDenied ||
		cerr.Meta().Get(svcerr.ReasonHeader) != fat.ReasonScopeMissing {
		return ""
	}
	scopes := strings.TrimSpace(cerr.Meta().Get(fat.ScopesHeader))
	if scopes == "" {
		return "this credential is valid but narrower than this command needs; use your own login ('reliant auth login') or a token with the scope it names"
	}
	if strings.Contains(scopes, string(fat.ScopeReliantAPI)) {
		return fmt.Sprintf("this credential is valid but scoped, and this command needs %s, the whole API. "+
			"Unset %s to use your own login, or mint a whole-API token: 'reliant auth token create --name <name>' "+
			"(narrow scopes such as runs:start cover the RunService the SDK calls, not this command)", scopes, EnvToken)
	}
	return fmt.Sprintf("this credential is valid but lacks %s; mint a token that carries it: 'reliant auth token create --name <name> --scope %s'",
		scopes, scopes)
}

// HTTPClient builds the Connect HTTP client for this connection, authenticated
// with the resolved bearer.
func (c *Connection) HTTPClient() *http.Client {
	return c.HTTPClientWithBearer(c.Token)
}

// HTTPClientWithBearer is HTTPClient with an explicit bearer.
func (c *Connection) HTTPClientWithBearer(bearer string) *http.Client {
	tr := &http.Transport{
		// Resolve *.localhost → 127.0.0.1 for dev multi-worktree setups where
		// macOS can't resolve subdomain.localhost via DNS.
		DialContext: transport.LocalhostDialContext,
	}
	if c.SkipTLSVerify || shouldSkipTLSVerify(c.ServerURL) {
		tr.TLSClientConfig = &crypto_tls.Config{InsecureSkipVerify: true} //nolint:gosec // dev only
	}
	return &http.Client{
		Transport: &bearerAuthTransport{token: bearer, target: c.DescribeServer(), base: tr},
	}
}

// SDKClient builds the SDK client for this connection. The SDK rides the CLI's
// own transport (dial, TLS and unreachable-server naming) and bearer, so every
// credential kind and the session and expiry checks in ResolveConnection reach
// the server exactly as before. A plain http:// server is the user's explicit
// choice (--server / RELIANT_SERVER_URL), so it opts in to that.
func (c *Connection) SDKClient() (*reliant.Client, error) {
	opts := []reliant.Option{
		reliant.WithBaseURL(c.ServerURL),
		reliant.WithToken(c.Token),
		reliant.WithHTTPClient(c.HTTPClient()),
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.ServerURL)), "http://") {
		opts = append(opts, reliant.WithInsecureHTTP())
	}
	return reliant.New(opts...)
}

// SDKCause is the error the SDK wrapped, so the CLI's own wording for a Connect
// failure (rpcError, annotate) applies unchanged. An error the SDK raised
// itself has no cause and is returned as is.
func SDKCause(err error) error {
	var re *reliant.Error
	if errors.As(err, &re) && errors.Unwrap(re) != nil {
		return errors.Unwrap(re)
	}
	return err
}

// shouldSkipTLSVerify returns true when TLS cert verification is skipped for
// the given server URL whatever RELIANT_SKIP_TLS_VERIFY says: a localhost
// target, where self-signed certs are common in dev.
func shouldSkipTLSVerify(server string) bool {
	for _, prefix := range []string{"https://localhost", "https://127.0.0.1", "https://[::1]"} {
		if strings.HasPrefix(server, prefix) {
			return true
		}
	}
	return false
}

// bearerAuthTransport injects a Bearer token into HTTP requests and names the
// target when the request never lands. "dial tcp [::1]:8080: connection
// refused" tells a user nothing about WHICH server the CLI chose or WHY, which
// is exactly how a dead default server masquerades as an auth problem. Doing it
// in the transport means every server-facing command gets it, including ones
// written later.
type bearerAuthTransport struct {
	token string
	// target is the human-readable server + provenance (connection.DescribeServer).
	target string
	base   http.RoundTripper
}

func (t *bearerAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	// The CLI names itself on every request, so a server below whose floor it
	// falls can refuse with the upgrade command (upgrade_required.go). Set, not
	// Add: the SDK riding this transport is compiled into this binary, so the
	// version to upgrade is the CLI's.
	req.Header.Set(reliantClientHeader, cliClientIdentity())
	rt := t.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	resp, err := rt.RoundTrip(req)
	if err == nil || t.target == "" {
		return resp, err
	}
	// A canceled request is the user's own doing (Ctrl+C, deadline) — reporting
	// it as an unreachable server would be a lie.
	if req.Context().Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return resp, err
	}
	return resp, fmt.Errorf("cannot reach Reliant server %s: %w\n  hint: check the server is running, or pass --server <url> / set RELIANT_SERVER_URL",
		t.target, err)
}
