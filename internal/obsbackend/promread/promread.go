// Package promread is forge's read-only client for a Prometheus-compatible
// query API (Prometheus, Thanos Query, Mimir, Cortex, VictoriaMetrics): what
// `forge obs check` reads an env's declared Observability.read.prometheus
// through (docs/proposals/selfhosted-metrics.md §2.1, §5).
//
// It wraps client_golang's api/prometheus/v1 and uses only the read
// endpoints: instant queries, label values and build info. Never the admin,
// remote-write or rules APIs.
//
// Every request carries the operator's bearer token and the Mimir/Cortex
// tenant when they are set, and nothing else of theirs: an error names the
// server's host and the HTTP status, never the token. A result larger than
// the series cap is ErrTooManySeries, never a truncated answer. A 429 or 503
// is a *StatusError with the server's Retry-After, which the caller maps to
// its retry path.
//
// PromQL has no bind parameters, so a value never reaches a query as text:
// promql.go quotes every value as a string literal and builds every selector
// from validated label names.
//
//forge:exclude-contract: a concrete client over one third-party HTTP API, consumed by one backend
package promread

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
)

// Defaults of Config.
const (
	DefaultTimeout   = 30 * time.Second
	DefaultMaxSeries = 1000
)

// Config is how to reach one server.
type Config struct {
	// URL is the server's base URL: https://, or http:// on loopback. A path
	// is kept (a Grafana data-source proxy, a Mimir /prometheus prefix).
	URL string
	// Token is sent as `Authorization: Bearer <token>`; "" sends none.
	Token string
	// Tenant is sent as X-Scope-OrgID (Mimir, Cortex); "" sends none.
	Tenant string
	// Timeout bounds each request, and is sent as the query's own timeout;
	// 0 is DefaultTimeout.
	Timeout time.Duration
	// MaxSeries caps the series one query may return; 0 is
	// DefaultMaxSeries.
	MaxSeries int
	// Transport carries the requests; nil is http.DefaultTransport.
	Transport http.RoundTripper
	// UserAgent names the caller; "" is "forge".
	UserAgent string
}

// Client reads one server.
type Client struct {
	api       v1.API
	host      string
	timeout   time.Duration
	maxSeries int
}

// ErrTooManySeries is a result over the series cap: the caller reports the
// check not evaluated rather than judging a truncated answer.
var ErrTooManySeries = errors.New("too many series")

// StatusError is a request the server refused with an HTTP status: 401/403
// (the credential), 429 or 503 (come back later: RetryAfter, when it said).
type StatusError struct {
	Host       string
	Status     int
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("%s refused the read credential (HTTP %d)", e.Host, e.Status)
	case http.StatusTooManyRequests:
		return fmt.Sprintf("%s is throttling this caller (HTTP 429)%s", e.Host, retryText(e.RetryAfter))
	}
	return fmt.Sprintf("%s is unavailable (HTTP %d)%s", e.Host, e.Status, retryText(e.RetryAfter))
}

// Retryable reports whether asking again later can succeed.
func (e *StatusError) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status == http.StatusServiceUnavailable
}

func retryText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return "; retry in " + d.String()
}

// QueryError is the server's answer to a query it could not run: a bad
// expression (bad_data), a timeout, an execution failure.
type QueryError struct {
	Host string
	// Type is the API's errorType: bad_data, timeout, canceled, execution,
	// bad_response, server_error, client_error.
	Type string
	Msg  string
}

func (e *QueryError) Error() string {
	return fmt.Sprintf("%s could not run the query (%s): %s", e.Host, e.Type, e.Msg)
}

// Timeout reports whether the query ran out of time on the server.
func (e *QueryError) Timeout() bool { return e.Type == string(v1.ErrTimeout) }

// New builds a client. It sends nothing.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("the Prometheus URL is not an absolute http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the Prometheus URL for %s carries user info, a query or a fragment: name the credential's env var instead", u.Host)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxSeries <= 0 {
		cfg.MaxSeries = DefaultMaxSeries
	}
	base := cfg.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "forge"
	}
	rt := &transport{base: base, host: u.Host, token: cfg.Token, tenant: cfg.Tenant, userAgent: ua}
	hc := &http.Client{Transport: rt, Timeout: cfg.Timeout, CheckRedirect: refuseRedirect(u.Host)}
	c, err := api.NewClient(api.Config{Address: cfg.URL, Client: hc})
	if err != nil {
		return nil, fmt.Errorf("the Prometheus URL for %s: %w", u.Host, err)
	}
	return &Client{api: v1.NewAPI(c), host: u.Host, timeout: cfg.Timeout, maxSeries: cfg.MaxSeries}, nil
}

// Host is the server's host[:port], for a header or a message.
func (c *Client) Host() string { return c.host }

// Vector runs an instant query at at that must answer an instant vector
// (or a scalar, answered as one sample with no labels).
func (c *Client) Vector(ctx context.Context, query string, at time.Time) (model.Vector, error) {
	v, err := c.query(ctx, query, at)
	if err != nil {
		return nil, err
	}
	switch r := v.(type) {
	case model.Vector:
		return r, nil
	case *model.Scalar:
		return model.Vector{{Metric: model.Metric{}, Value: r.Value, Timestamp: r.Timestamp}}, nil
	}
	return nil, &QueryError{Host: c.host, Type: string(v1.ErrBadResponse), Msg: fmt.Sprintf("want an instant vector, got %s", v.Type())}
}

// Matrix runs an instant query at at whose expression is a range selector
// (`x[10m]`): every raw sample in the range, with its own timestamp, which a
// caller reconstructing state transitions needs (no step can skip one).
func (c *Client) Matrix(ctx context.Context, query string, at time.Time) (model.Matrix, error) {
	v, err := c.query(ctx, query, at)
	if err != nil {
		return nil, err
	}
	if m, ok := v.(model.Matrix); ok {
		return m, nil
	}
	return nil, &QueryError{Host: c.host, Type: string(v1.ErrBadResponse), Msg: fmt.Sprintf("want a range vector, got %s", v.Type())}
}

func (c *Client) query(ctx context.Context, query string, at time.Time) (model.Value, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	// The server is asked for one series more than the cap, so a result
	// over it is seen as such even where the server applies the limit (a
	// server that does not know `limit` ignores it).
	v, _, _, err := c.api.Query(ctx, query, at, v1.WithTimeout(c.timeout), v1.WithLimit(uint64(c.maxSeries)+1))
	if err != nil {
		return nil, c.wrap(err)
	}
	n := 0
	switch r := v.(type) {
	case model.Vector:
		n = len(r)
	case model.Matrix:
		n = len(r)
	}
	if n > c.maxSeries {
		return nil, fmt.Errorf("%w: more than %d", ErrTooManySeries, c.maxSeries)
	}
	return v, nil
}

// LabelValues lists the values label takes over [from, to) on the series
// matches selects (none: every series), sorted.
func (c *Client) LabelValues(ctx context.Context, label string, matches []string, from, to time.Time) ([]string, error) {
	if !ValidLabelName(label) && label != model.MetricNameLabel {
		return nil, fmt.Errorf("%q is not a label name", label)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	vals, _, _, err := c.api.LabelValues(ctx, label, matches, from, to, v1.WithLimit(uint64(c.maxSeries)+1))
	if err != nil {
		return nil, c.wrap(err)
	}
	if len(vals) > c.maxSeries {
		return nil, fmt.Errorf("%w: label %s has more than %d values", ErrTooManySeries, label, c.maxSeries)
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = string(v)
	}
	return out, nil
}

// MetricNames lists the metric names over [from, to) whose series matches
// select: the alias probe (`{__name__=~"vllm:.*"}`).
func (c *Client) MetricNames(ctx context.Context, matches []string, from, to time.Time) ([]string, error) {
	return c.LabelValues(ctx, model.MetricNameLabel, matches, from, to)
}

// Version is the server's build version ("3.5.0"), for the report; "" when
// it does not serve build info (some compatible servers do not).
func (c *Client) Version(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	b, err := c.api.Buildinfo(ctx)
	if err != nil {
		return ""
	}
	return b.Version
}

// wrap turns a client error into one of this package's: the HTTP status the
// transport saw, the API's own error, or a transport failure naming the host.
func (c *Client) wrap(err error) error {
	var se *StatusError
	if errors.As(err, &se) {
		return se
	}
	var ae *v1.Error
	if errors.As(err, &ae) {
		return &QueryError{Host: c.host, Type: string(ae.Type), Msg: ae.Msg}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("reading %s: %w", c.host, err)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		// The URL carries the query, not a credential, but it is noise.
		return fmt.Errorf("reading %s: %w", c.host, ue.Err)
	}
	return fmt.Errorf("reading %s: %w", c.host, err)
}

// transport stamps the credential and tenant on every request, and turns the
// statuses a caller must act on (401, 403, 429, 503) into a *StatusError
// before the API client reads the body as an API answer.
type transport struct {
	base      http.RoundTripper
	host      string
	token     string
	tenant    string
	userAgent string
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	if t.tenant != "" {
		req.Header.Set("X-Scope-OrgID", t.tenant)
	}
	req.Header.Set("User-Agent", t.userAgent)
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable:
		_ = resp.Body.Close()
		return nil, &StatusError{Host: t.host, Status: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	}
	return resp, nil
}

// ErrRedirect is a server that answered a redirect: the client follows none,
// since the transport stamps the credential and tenant on every request it
// sends, wherever it goes.
var ErrRedirect = errors.New("the Prometheus server answered a redirect, which forge does not follow with your credential: set observability.read.prometheus.url to the URL it redirects to")

// refuseRedirect is an http.Client CheckRedirect that refuses every
// redirect before it is sent, naming only the hosts.
func refuseRedirect(host string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, _ []*http.Request) error {
		return fmt.Errorf("%w (%s redirected to %s://%s)", ErrRedirect, host, req.URL.Scheme, req.URL.Host)
	}
}

// retryAfter reads a Retry-After header in seconds; an HTTP date or nothing
// is 0.
func retryAfter(v string) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	return 0
}
