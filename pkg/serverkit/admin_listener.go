package serverkit

// admin_listener.go — the app's internal admin listener.
//
// An admin action is an rpc declaring `(forge.v1.method).admin`: something an
// operator runs against a deployed env from the Forge console, the CLI or a
// workflow. The control plane authorizes and audits each run, then calls the
// app on THIS listener, a second address beside the public one, with a
// single-use operator token (forge/pkg/adminaction) bound to one procedure,
// one request body, one env and one pod.
//
// It differs from a Listener in four ways:
//
//  1. It serves the admin actions of the routes it mounts and nothing else:
//     a path that is not one answers 404 before anything is read.
//  2. Its trust check is that set, read from the mounted services'
//     descriptors, not the services' audience: an admin action of a user
//     service is served here through a chain that authenticates operators.
//  3. In front of the chain, adminaction.NewGuard admits only an uncompressed
//     JSON POST whose operator token verifies against the path and the
//     SHA-256 of the exact body; the chain's auth slot is
//     adminaction.NewInterceptor (AudienceOperator), which enforces each
//     procedure's policy and redacts responses.
//  4. No /mcp, no REST, no CORS or edge, no probes: the API listener keeps
//     those. Its port (forge-admin) is never routed, so only the control
//     plane reaches it.
//
// It never fails boot over keys. Until the control plane has delivered the
// env's operator keys, and once they are more than 7 days old, every call
// answers Unavailable (admin_keys_stale) while the app and its public
// listener run normally.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	connectv2 "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// AudienceOperator is the audience of the admin listener's chain: the
// operators of a deployment, vouched for by the control plane's operator
// tokens. It is never a proto service's audience: an admin action is served
// to operators because its rpc declares `(forge.v1.method).admin`.
const AudienceOperator = "operator"

// The environment the admin listener is configured from. forge's render sets
// them on a workload of an env that enables admin actions
// (forge.AdminActions); AdminConfigFromEnv reads them.
const (
	// EnvAdminAddr is the admin listener's address (":9444"). Unset: no
	// admin listener.
	EnvAdminAddr = "FORGE_ADMIN_ADDR"
	// EnvAdminActionsDisabled, when true, keeps the admin listener from
	// starting whatever else is set: the app's own kill switch.
	EnvAdminActionsDisabled = "FORGE_ADMIN_ACTIONS_DISABLED"
	// EnvAdminJWKS and EnvAdminJWKSFile carry the JWKS snapshot document of
	// the env's operator-token signing keys, inline (a hosted workload's
	// managed secret) or as a file re-read when it changes (a cluster
	// workload's mounted Secret).
	EnvAdminJWKS     = "FORGE_ADMIN_JWKS"
	EnvAdminJWKSFile = "FORGE_ADMIN_JWKS_FILE"
	// EnvAdminIssuer and EnvAdminIssuerFile carry the control plane's
	// admin-actions issuer, which a token's iss must equal.
	EnvAdminIssuer     = "FORGE_ADMIN_ISSUER"
	EnvAdminIssuerFile = "FORGE_ADMIN_ISSUER_FILE"
	// EnvAdminAudience and EnvAdminAudienceFile carry this env's operator
	// audience, adminaction.AudienceFor(<env id>), which a token's aud must
	// equal.
	EnvAdminAudience     = "FORGE_ADMIN_AUDIENCE"
	EnvAdminAudienceFile = "FORGE_ADMIN_AUDIENCE_FILE"
	// EnvAdminImpersonation, when true, is the env's opt-in to actions that
	// run as one of the app's users (forge.AdminActions.impersonation).
	EnvAdminImpersonation = "FORGE_ADMIN_IMPERSONATION"
	// envRelease and envInstance are the release and pod an operator token
	// is checked against when it names them.
	envRelease  = "FORGE_RELEASE"
	envInstance = "HOSTNAME"
)

// AdminConfig is the admin listener's own block: where it binds, the keys
// and identities operator tokens are checked against, and the env's
// switches. AdminConfigFromEnv reads it from the env forge's render sets.
type AdminConfig struct {
	// Addr is the address to bind (":9444"). Empty: no admin listener.
	Addr string
	// Disabled keeps the admin listener off whatever else is set.
	Disabled bool
	// Keys is the delivered JWKS snapshot of the env's operator-token
	// signing keys: a File (re-read on change) or an Inline document.
	Keys auth.JWKSSnapshot
	// Issuer is the control plane's admin-actions issuer; IssuerFile a file
	// holding it, read until it is non-empty. Either may be unset at boot:
	// the listener answers Unavailable until both an issuer and an audience
	// are known.
	Issuer     string
	IssuerFile string
	// Audience is this env's operator audience; AudienceFile a file holding
	// it, read until it is non-empty.
	Audience     string
	AudienceFile string
	// Impersonation is the env's opt-in to actions running as an app user.
	Impersonation bool
	// Release and Instance are this pod's release and name, which a token
	// naming them must match. Empty skips the check.
	Release  string
	Instance string
	// MaxBodyBytes bounds a request body. Zero is the chain's ReadMaxBytes
	// when set, else adminaction.DefaultMaxBodyBytes.
	MaxBodyBytes int64
}

// Enabled reports whether c asks for an admin listener: an address, and not
// disabled.
func (c AdminConfig) Enabled() bool { return c.Addr != "" && !c.Disabled }

// AdminListenerDeps configures an AdminListener. Config is required, and a
// route set with its chain's settings: Routes and Chain (connect-go v1),
// RoutesV2 and ChainV2 (connect-go v2), or both.
type AdminListenerDeps struct {
	// Config is the admin block: address, keys, switches.
	Config AdminConfig
	// Listener is the listener's connection settings (timeouts, TLS). Its
	// Addr is ignored: Config.Addr is the admin listener's.
	Listener ListenerConfig
	// Routes are the routes whose admin actions the listener serves —
	// usually the API listener's own route set — and Chain the settings of
	// the chain it builds them with. Chain.Auth must be unset: the listener
	// fills it with the operator authenticator.
	Routes Routes
	Chain  ChainDeps
	// RoutesV2 and ChainV2 are Routes and Chain for connect-go v2.
	RoutesV2 RoutesV2
	ChainV2  ChainDepsV2
	// ImpersonatedUser builds the claims an impersonating call runs with
	// (adminaction.InterceptorConfig.ImpersonatedUser). nil: claims holding
	// only the user id.
	ImpersonatedUser func(ctx context.Context, op *adminaction.Operator) (*auth.Claims, error)
	// JTI records spent token ids. nil: an in-memory store, right for
	// tokens pinned to one pod.
	JTI adminaction.JTIStore
	// Logger receives the listener's lines; nil is slog.Default().
	Logger *slog.Logger
	// Now is the clock tokens are checked against; nil is time.Now.
	Now func() time.Time
}

// AdminListener is the internal admin listener component: Run, Drain, Close
// and Ready, as a Listener's. Build it with NewAdminListener.
type AdminListener struct {
	l          *Listener
	procedures []string
}

// NewAdminListener mounts the routes' admin actions behind the operator
// guard and chain, and builds the listener; it binds nothing until Listen or
// Run. It returns nil and no error when there is nothing to serve: the
// config asks for no admin listener (no address, or disabled), or the routes
// mount no service declaring an admin action. It fails on a missing route
// set, a chain given its own Auth, a mounted service the proto registry does
// not know, and a chain that cannot be built.
func NewAdminListener(deps AdminListenerDeps) (*AdminListener, error) {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	cfg := deps.Config
	if !cfg.Enabled() {
		if cfg.Disabled && cfg.Addr != "" {
			logger.Info("admin listener off: admin actions are disabled", "env", EnvAdminActionsDisabled)
		}
		return nil, nil
	}
	if deps.Routes == nil && deps.RoutesV2 == nil {
		return nil, errors.New("serverkit.NewAdminListener: AdminListenerDeps.Routes or RoutesV2 is required")
	}
	if deps.Chain.Auth != nil || deps.ChainV2.Auth != nil {
		return nil, errors.New("serverkit.NewAdminListener: leave the chain's Auth unset: the admin listener authenticates operators itself (adminaction.NewInterceptor)")
	}

	// The table is filled once the routes are mounted, from what they
	// mounted; no request is served before then.
	table := &adminTable{}
	icfg := adminaction.InterceptorConfig{
		Actions:          table,
		Impersonation:    cfg.Impersonation,
		ImpersonatedUser: deps.ImpersonatedUser,
		Redact:           adminaction.AdminFieldRedacted,
	}
	mux := http.NewServeMux()
	var services []string
	readMax := 0
	if deps.Routes != nil {
		ic, err := adminaction.NewInterceptorV1(icfg)
		if err != nil {
			return nil, fmt.Errorf("serverkit.NewAdminListener: %w", err)
		}
		chainDeps := deps.Chain
		chainDeps.Auth = AuthWithCaller(AudienceOperator, ic, operatorCaller)
		if chainDeps.Logger == nil {
			chainDeps.Logger = logger
		}
		chain, err := NewChain(chainDeps)
		if err != nil {
			return nil, fmt.Errorf("serverkit.NewAdminListener: %w", err)
		}
		services = append(services, deps.Routes.Register(mux, chain.HandlerOptions()...)...)
		readMax = chainDeps.ReadMaxBytes
	}
	if deps.RoutesV2 != nil {
		ic, err := adminaction.NewInterceptor(icfg)
		if err != nil {
			return nil, fmt.Errorf("serverkit.NewAdminListener: %w", err)
		}
		chainDeps := deps.ChainV2
		chainDeps.Auth = AuthWithCallerV2(AudienceOperator, ic, operatorCaller)
		if chainDeps.Logger == nil {
			chainDeps.Logger = logger
		}
		chain, err := NewChainV2(chainDeps)
		if err != nil {
			return nil, fmt.Errorf("serverkit.NewAdminListener: %w", err)
		}
		services = append(services, deps.RoutesV2.RegisterV2(chain.NewMux(mux))...)
		if readMax == 0 {
			readMax = chainDeps.ReadMaxBytes
		}
	}

	actions := adminaction.Procedures{}
	var unknown []string
	for _, name := range services {
		sd, ok := registeredService(name)
		if !ok {
			unknown = append(unknown, name)
			continue
		}
		declared, _ := adminaction.ServiceProcedures(sd)
		for p, pol := range declared {
			actions[p] = pol
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("serverkit.NewAdminListener: %s mounted %s, which the proto registry does not know, so its admin actions cannot be read", cfg.Addr, strings.Join(unknown, ", "))
	}
	if len(actions) == 0 {
		logger.Info("admin listener off: the routes mount no admin action", "addr", cfg.Addr)
		return nil, nil
	}
	table.set(actions)

	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 && readMax > 0 {
		maxBody = int64(readMax)
	}
	gate := &adminGate{
		cfg:     cfg,
		table:   table,
		next:    mux,
		maxBody: maxBody,
		jti:     deps.JTI,
		now:     deps.Now,
		logger:  logger,
		errs:    connecthttp.NewErrorWriter(),
	}

	lcfg := deps.Listener
	lcfg.Addr = cfg.Addr
	lcfg.MCPDisabled = true
	lcfg.normalize()
	l := &Listener{
		cfg:      lcfg,
		logger:   logger,
		audience: AudienceOperator,
		services: services,
		streams:  &Streams{DrainReserve: lcfg.DrainReserve, RedialOnDrain: lcfg.RedialOnDrain, Logger: logger},
	}
	l.srv = newHTTPServer(lcfg, gate, l.streams)
	procs := make(map[string]bool, len(actions))
	for p := range actions {
		procs[p] = true
	}
	a := &AdminListener{l: l, procedures: sortedProcedures(procs)}
	logger.Info("admin listener configured", "addr", cfg.Addr, "admin_actions", len(a.procedures), "keys_ready", gate.keysError() == nil)
	return a, nil
}

// Procedures are the admin actions the listener serves, sorted.
func (a *AdminListener) Procedures() []string { return append([]string(nil), a.procedures...) }

// Addr is the bound address, or nil before Listen.
func (a *AdminListener) Addr() net.Addr { return a.l.Addr() }

// Listen binds the address without serving yet (Listener.Listen).
func (a *AdminListener) Listen(ctx context.Context) error { return a.l.Listen(ctx) }

// Run binds (unless Listen did) and serves until Drain or ctx ends
// (Listener.Run).
func (a *AdminListener) Run(ctx context.Context) error { return a.l.Run(ctx) }

// Drain stops accepting and drains in-flight calls (Listener.Drain).
func (a *AdminListener) Drain(ctx context.Context) error { return a.l.Drain(ctx) }

// Close ends whatever is left, now (Listener.Close).
func (a *AdminListener) Close(ctx context.Context) error { return a.l.Close(ctx) }

// Ready is nil while bound and not draining (Listener.Ready). Stale or
// absent operator keys do not make it unready: the process's readiness is
// its public traffic's, which keys never affect.
func (a *AdminListener) Ready(ctx context.Context) error { return a.l.Ready(ctx) }

// operatorCaller is the admin chain's caller, read by its audit, activity
// and rate-limit slots: the impersonated user's claims on a call that runs
// as one, else claims naming the operator. Nothing installs these on the
// request context, so authn.GetUser still answers "no user".
func operatorCaller(ctx context.Context) (*authn.Claims, bool) {
	op, ok := authn.OperatorFromContext(ctx)
	if !ok {
		return nil, false
	}
	if c, ok := authn.ClaimsFromContext(ctx); ok && c != nil && c.ImpersonatedBy != nil {
		return c, true
	}
	return &authn.Claims{UserID: op.Subject, Email: op.Email, Roles: op.Roles}, true
}

// adminTable is the admin actions the listener serves, set once after the
// routes are mounted.
type adminTable struct {
	p atomic.Pointer[adminaction.Procedures]
}

func (t *adminTable) set(p adminaction.Procedures) { t.p.Store(&p) }

// Policy implements adminaction.Table.
func (t *adminTable) Policy(procedure string) (adminaction.Policy, bool) {
	p := t.p.Load()
	if p == nil {
		return adminaction.Policy{}, false
	}
	return p.Policy(procedure)
}

// adminGate is the admin listener's handler: 404 for anything that is not an
// admin action, Unavailable while no keys can be checked against, then
// adminaction.NewGuard in front of the routes.
type adminGate struct {
	cfg     AdminConfig
	table   adminaction.Table
	next    http.Handler
	maxBody int64
	jti     adminaction.JTIStore
	now     func() time.Time
	logger  *slog.Logger
	errs    *connecthttp.ErrorWriter

	mu    sync.Mutex
	v     *adminaction.Verifier
	guard http.Handler
}

func (g *adminGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.table.Policy(r.URL.Path); !ok {
		http.NotFound(w, r)
		return
	}
	guard, err := g.guarded()
	if err != nil {
		g.refuse(w, r, err)
		return
	}
	guard.ServeHTTP(w, r)
}

// keysError is why no operator token can be checked yet, nil once one can.
func (g *adminGate) keysError() error {
	_, err := g.guarded()
	return err
}

// guarded returns the guard over the routes, building the verifier the
// first time the issuer and audience are both known, and reports
// Unavailable (adminaction.RefusalKeysUnavailable) while the keys are absent
// or stale.
func (g *adminGate) guarded() (http.Handler, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.v == nil {
		issuer := valueOrFile(g.cfg.Issuer, g.cfg.IssuerFile)
		audience := valueOrFile(g.cfg.Audience, g.cfg.AudienceFile)
		if issuer == "" || audience == "" || (g.cfg.Keys.File == "" && g.cfg.Keys.Inline == "") {
			return nil, keysUnavailable("the control plane has not delivered this env's operator keys yet")
		}
		v, err := adminaction.NewVerifier(adminaction.VerifierConfig{
			Keys: g.cfg.Keys, Issuer: issuer, Audience: audience,
			Release: g.cfg.Release, Instance: g.cfg.Instance, JTI: g.jti, Now: g.now,
		})
		if err != nil {
			g.logger.Error("admin listener: the delivered operator-token configuration is unusable", "error", err)
			return nil, keysUnavailable("the delivered operator-token configuration is unusable")
		}
		guard, err := adminaction.NewGuard(adminaction.GuardConfig{Verifier: v, Actions: g.table, MaxBodyBytes: g.maxBody}, g.next)
		if err != nil {
			return nil, err
		}
		g.v, g.guard = v, guard
	}
	if err := g.v.KeysReady(); err != nil {
		return nil, keysUnavailable("operator keys are absent or stale: %v", err)
	}
	return g.guard, nil
}

func keysUnavailable(format string, args ...any) error {
	return svcerr.WithReason(svcerr.Unavailable(fmt.Sprintf(format, args...)), adminaction.RefusalKeysUnavailable)
}

func (g *adminGate) refuse(w http.ResponseWriter, r *http.Request, err error) {
	ce := svcerr.ToConnect(err)
	if reason, ok := svcerr.ReasonOf(err); ok {
		w.Header().Set(svcerr.ReasonHeader, reason)
	}
	_ = g.errs.Write(w, r, connectv2.NewError(connectv2.Code(ce.Code()), ce.Message()))
}

// valueOrFile is v, else the trimmed content of file (when set and
// readable), else "".
func valueOrFile(v, file string) string {
	if v != "" || file == "" {
		return v
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
