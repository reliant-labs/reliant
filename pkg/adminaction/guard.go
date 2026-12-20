package adminaction

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	connectv2 "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// DefaultMaxBodyBytes bounds an admin request body when
// GuardConfig.MaxBodyBytes is zero.
const DefaultMaxBodyBytes = 1 << 20

// GuardConfig configures [NewGuard].
type GuardConfig struct {
	// Verifier checks the operator token. Required.
	Verifier *Verifier
	// Actions is the app's admin procedures. Required.
	Actions Table
	// MaxBodyBytes bounds the request body; zero means DefaultMaxBodyBytes.
	MaxBodyBytes int64
}

// NewGuard puts the operator-token check in front of next, the admin
// routes. It runs before Connect decodes anything:
//
//   - a path that is not an admin procedure is 404, before the body is read;
//   - the request must be a POST of application/json (Connect unary JSON)
//     with no Content-Encoding, and its body at most MaxBodyBytes
//     (InvalidArgument otherwise);
//   - the "Authorization: Bearer" token is verified against the path, the
//     SHA-256 of the exact body bytes and the DryRunHeader;
//   - on success the body is restored for next and the [Operator] is on the
//     request context (authn.OperatorFromContext).
//
// A refusal is written as a Connect error with its reason in the
// x-forge-error-reason header, and next never runs. Pair it with
// [NewInterceptor] in the admin chain, which refuses any call that did not
// come through a guard.
func NewGuard(cfg GuardConfig, next http.Handler) (http.Handler, error) {
	if cfg.Verifier == nil || cfg.Actions == nil || next == nil {
		return nil, errors.New("adminaction: NewGuard needs a Verifier, an Actions table and a next handler")
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	return &guard{cfg: cfg, next: next, errs: connecthttp.NewErrorWriter()}, nil
}

type guard struct {
	cfg  GuardConfig
	next http.Handler
	errs *connecthttp.ErrorWriter
}

func (g *guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.cfg.Actions.Policy(r.URL.Path); !ok {
		http.NotFound(w, r)
		return
	}
	if err := checkTransport(r); err != nil {
		g.refuse(w, r, err)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, g.cfg.MaxBodyBytes+1))
	if err != nil {
		g.refuse(w, r, invalidArgument(RefusalRequest, "read the request body: %v", err))
		return
	}
	if int64(len(body)) > g.cfg.MaxBodyBytes {
		g.refuse(w, r, invalidArgument(RefusalRequest, "request body exceeds %d bytes", g.cfg.MaxBodyBytes))
		return
	}
	dryRun, err := dryRunHeader(r.Header)
	if err != nil {
		g.refuse(w, r, err)
		return
	}
	token, ok := bearer(r.Header)
	if !ok {
		g.refuse(w, r, unauthenticated(RefusalMissingToken, "admin calls need an Authorization: Bearer operator token"))
		return
	}
	op, err := g.cfg.Verifier.Verify(r.Context(), token, Request{Procedure: r.URL.Path, Body: body, DryRun: dryRun})
	if err != nil {
		g.refuse(w, r, err)
		return
	}
	r = r.WithContext(authn.ContextWithOperator(r.Context(), op))
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	g.next.ServeHTTP(w, r)
}

// checkTransport admits only what the body hash can be checked against: an
// uncompressed Connect unary JSON POST.
func checkTransport(r *http.Request) error {
	if r.Method != http.MethodPost {
		return invalidArgument(RefusalRequest, "admin calls are POST, not %s", r.Method)
	}
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return invalidArgument(RefusalRequest, "admin calls are Content-Type application/json, not %q", r.Header.Get("Content-Type"))
	}
	if cs, ok := params["charset"]; ok && !strings.EqualFold(cs, "utf-8") {
		return invalidArgument(RefusalRequest, "admin calls are UTF-8 JSON, not charset %q", cs)
	}
	for _, h := range []string{"Content-Encoding", "Connect-Content-Encoding"} {
		if v := r.Header.Values(h); len(v) > 0 && !(len(v) == 1 && strings.EqualFold(strings.TrimSpace(v[0]), "identity")) {
			return invalidArgument(RefusalRequest, "admin calls are uncompressed: %s %q is refused", h, strings.Join(v, ","))
		}
	}
	return nil
}

func dryRunHeader(h http.Header) (bool, error) {
	switch v := h.Values(DryRunHeader); {
	case len(v) == 0:
		return false, nil
	case len(v) == 1 && v[0] == "1":
		return true, nil
	default:
		return false, invalidArgument(RefusalDryRun, "%s must be \"1\" when present", DryRunHeader)
	}
}

func bearer(h http.Header) (string, bool) {
	v := h.Values("Authorization")
	if len(v) != 1 {
		return "", false
	}
	scheme, token, ok := strings.Cut(v[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func (g *guard) refuse(w http.ResponseWriter, r *http.Request, err error) {
	ce := svcerr.ToConnect(err)
	if reason, ok := svcerr.ReasonOf(err); ok {
		w.Header().Set(svcerr.ReasonHeader, reason)
	}
	_ = g.errs.Write(w, r, connectv2.NewError(connectv2.Code(ce.Code()), ce.Message()))
}
