package serverkit

import (
	"fmt"
	"net/http"

	"github.com/reliant-labs/forge/pkg/observe"
)

// Edge is the HTTP layers a listener puts in front of its routes: CORS,
// security headers, the request id and an outermost wrapper of the
// project's own. Each is a factory the project supplies — the matching logic
// stays in the project's middleware — and Config decides which are on.
// serverkit.Run builds its edge from the Server's fields; a listener in a
// composition graph builds one directly for ListenerDeps.Edge.
type Edge struct {
	CORS            func(origins []string, allowCredentials bool) func(http.Handler) http.Handler
	SecurityHeaders func(production bool) func(http.Handler) http.Handler
	RequestID       func() func(http.Handler) http.Handler
	Outer           func(http.Handler) http.Handler

	// NoCORS declares that this listener serves no browser clients (an API
	// called only with API keys or service tokens), so it has no CORS
	// layer to supply. It answers the development arm of
	// Config.CORSEnabled, which otherwise requires a CORS factory even
	// with no origins configured: with NoCORS set, development serves
	// without a CORS layer, which browsers treat as same-origin only.
	// Origins named in Config.CORSOrigins contradict it and are a boot
	// error, never silently ignored.
	NoCORS bool
}

// Wrap returns the edge for cfg: CORS when cfg.CORSEnabled, security headers
// when cfg.SecurityHeaders, then the request id outermost, inside Outer.
// CORS and security headers are security controls, so one cfg turns on but
// whose factory is nil is an error — never a listener serving with the layer
// silently absent. NoCORS opts a listener with no browser clients out of the
// development arm.
func (e Edge) Wrap(cfg Config) (func(http.Handler) http.Handler, error) {
	if err := checkNoCORS(cfg, e.NoCORS); err != nil {
		return nil, err
	}
	cors := cfg.CORSEnabled() && !e.NoCORS
	if cors && e.CORS == nil {
		return nil, fmt.Errorf("serverkit: CORS is enabled (origins set, or Environment=%s) but no CORS middleware was supplied — refusing to serve with CORS unenforced (a listener with no browser clients sets Edge.NoCORS)", EnvDevelopment)
	}
	if cfg.SecurityHeaders && e.SecurityHeaders == nil {
		return nil, fmt.Errorf("serverkit: Config.SecurityHeaders is enabled but no security-headers middleware was supplied — refusing to serve without security headers")
	}
	return func(handler http.Handler) http.Handler {
		if cors {
			handler = e.CORS(cfg.CORSOrigins, cfg.CORSAllowCredentials)(handler)
		}
		// HSTS only outside development.
		if cfg.SecurityHeaders {
			handler = e.SecurityHeaders(!cfg.IsDevelopment())(handler)
		}
		// The trusted edge's visitor context (observe.EdgeContextMiddleware), for
		// every route the listener serves; a no-op unless FORGE_TRUSTED_EDGE=reliant.
		handler = observe.EdgeContextMiddleware(handler)
		// Outermost of serverkit's own layers, so CORS, security headers and
		// logging all see the correlation id.
		if e.RequestID != nil {
			handler = e.RequestID()(handler)
		}
		if e.Outer != nil {
			handler = e.Outer(handler)
		}
		return handler
	}, nil
}

// checkNoCORS rejects a NoCORS declaration that configured origins
// contradict: an operator naming origins expects them allowed, and a
// listener that declared it has no browser clients would refuse them all.
func checkNoCORS(cfg Config, noCORS bool) error {
	if noCORS && len(cfg.CORSOrigins) > 0 {
		return fmt.Errorf("serverkit: CORS origins are configured (%d) but the listener declares NoCORS — remove the origins, or supply a CORS middleware instead of NoCORS", len(cfg.CORSOrigins))
	}
	return nil
}
