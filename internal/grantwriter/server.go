package grantwriter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/grantwriter/baostore"
)

// maxBody bounds a request: the largest is a cluster's key set.
const maxBody = 1 << 20

// Server serves one [Config].
type Server struct {
	cfg     Config
	store   baostore.Service
	log     *slog.Logger
	callers map[string]Caller // by subject
}

// New validates the config. It does not contact the store: a store that is down
// must not keep the writer from starting.
func New(cfg Config, log *slog.Logger) (*Server, error) {
	cfg, err := cfg.resolve()
	if err != nil {
		return nil, err
	}
	st, err := baostore.New(baostore.Deps{Config: cfg.Store})
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, store: st, log: log, callers: map[string]Caller{}}
	for _, c := range cfg.Callers {
		s.callers[c.Subject] = c
	}
	return s, nil
}

// Listen is the address to serve on.
func (s *Server) Listen() string { return s.cfg.Listen }

// Handler is the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for pattern, fn := range map[string]action{
		"PUT /v1/clusters/{id}":      s.putCluster,
		"GET /v1/clusters/{id}":      s.getCluster,
		"DELETE /v1/clusters/{id}":   s.deleteCluster,
		"PUT /v1/namespace-reads":    s.putNamespaceRead,
		"GET /v1/namespace-reads":    s.getNamespaceRead,
		"DELETE /v1/namespace-reads": s.deleteNamespaceRead,
		"PUT /v1/reads/{purpose}":    s.putRead,
		"GET /v1/reads/{purpose}":    s.getRead,
		"DELETE /v1/reads/{purpose}": s.deleteRead,
		"PUT /v1/copies/{id}":        s.putCopy,
		"GET /v1/copies/{id}":        s.getCopy,
		"DELETE /v1/copies/{id}":     s.deleteCopy,
		"PUT /v1/destroys":           s.putDestroy,
		"GET /v1/destroys":           s.getDestroy,
		"DELETE /v1/destroys":        s.deleteDestroy,
	} {
		mux.HandleFunc(pattern, s.serve(pattern, fn))
	}
	return mux
}

// call is one authenticated request, and what its audit line says about it.
type call struct {
	caller Caller
	attrs  []slog.Attr
}

func (c *call) note(attrs ...slog.Attr) { c.attrs = append(c.attrs, attrs...) }

type action func(context.Context, *http.Request, *call) (any, error)

// refusal is an answer the writer chose: the request is the problem.
type refusal struct {
	status int
	reason string
}

func (r *refusal) Error() string { return r.reason }

func invalid(err error) error    { return &refusal{http.StatusBadRequest, err.Error()} }
func forbidden(why string) error { return &refusal{http.StatusForbidden, why} }

var errUnauthenticated = &refusal{http.StatusUnauthorized, "a service-account token of a declared caller is required"}

// serve authenticates, runs the action, and writes exactly one audit line.
func (s *Server) serve(pattern string, fn action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &call{}
		var out any
		caller, err := s.authenticate(r)
		if err == nil {
			c.caller = caller
			out, err = fn(r.Context(), r, c)
		}
		status := statusOf(err)
		s.audit(r, pattern, c, status, err)
		if err != nil {
			out = map[string]string{"error": publicReason(status, err)}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	}
}

func statusOf(err error) int {
	var r *refusal
	switch {
	case err == nil:
		return http.StatusOK
	case errors.As(err, &r):
		return r.status
	case errors.Is(err, baostore.ErrUnreachable):
		return http.StatusServiceUnavailable
	}
	return http.StatusBadGateway
}

// publicReason keeps a transport error's addresses out of the answer.
func publicReason(status int, err error) string {
	if status == http.StatusServiceUnavailable {
		return baostore.ErrUnreachable.Error()
	}
	return err.Error()
}

func (s *Server) audit(r *http.Request, pattern string, c *call, status int, err error) {
	attrs := []slog.Attr{
		slog.String("caller", c.caller.Name),
		slog.String("request", pattern),
		slog.Int("status", status),
	}
	attrs = append(attrs, c.attrs...)
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	s.log.LogAttrs(r.Context(), level, "grant request", attrs...)
}

// authenticate identifies the caller. The token's unverified subject only
// picks which role to try; OpenBao then verifies the token against that role,
// and the claims it verified are checked again here, so a role bound more
// loosely than it should be still admits nobody else.
func (s *Server) authenticate(r *http.Request) (Caller, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return Caller{}, errUnauthenticated
	}
	sub, aud := claims(token)
	caller, ok := s.callers[sub]
	if !ok || !slices.Contains(aud, s.cfg.CallerAudience) {
		return Caller{}, errUnauthenticated
	}
	if _, err := s.store.Login(r.Context(), s.cfg.Layout.ReaderMount, caller.Role(), token); err != nil {
		if status := storeStatus(err); status >= 400 && status < 500 {
			return Caller{}, errUnauthenticated
		}
		return Caller{}, err
	}
	return caller, nil
}

// claims reads a JWT's subject and audiences WITHOUT verifying it.
func claims(token string) (sub string, aud []string) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", nil
	}
	var c struct {
		Sub string          `json:"sub"`
		Aud json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return "", nil
	}
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		return c.Sub, []string{one}
	}
	_ = json.Unmarshal(c.Aud, &aud)
	return c.Sub, aud
}

// decode reads exactly one JSON object with no unknown field, so a request that
// tries to carry policy text or role settings is refused rather than ignored.
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return invalid(err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return invalid(errors.New("the body holds more than one JSON value"))
	}
	return nil
}
