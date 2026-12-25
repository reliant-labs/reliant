// Copyright (c) 2026 Reliant Labs

// Package webpush sends Web Push messages (RFC 8030): sealed for one browser
// (RFC 8291), signed as this server (VAPID, RFC 8292), and posted to the push
// service that browser named.
//
// The endpoint is a URL a browser supplied, so sending is an outbound request
// to an untrusted address. It goes through the SSRF guard http/request@1 uses
// (internal/netguard): the address actually dialed is vetted (no loopback,
// private, link-local or metadata address, so DNS rebinding cannot reach one),
// no ambient proxy is used, and redirects are never followed.
//
// The endpoint is also a secret: whoever has it can post to that browser's
// queue. It never appears in an error, a log line or a span. That is why the
// client is not forge's traced one, which records each request's full URL and
// sends our trace ids along; Send opens a span of its own that names the host.
package webpush

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/netguard"
)

// RequestTimeout bounds one request, connect to last byte.
const RequestTimeout = 10 * time.Second

// maxResponseBytes is how much of a response is read (and discarded) so the
// connection can be reused.
const maxResponseBytes = 64 << 10

const userAgent = "Reliant-Push/1"

// ErrUnavailable is Send's error when this deployment has no VAPID key.
var ErrUnavailable = errors.New("webpush: push notifications are not configured on this server")

// Dialer connects to a vetted address. *netguard.Guard is one.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Deps holds the sender's collaborators.
type Deps struct {
	// Config holds the VAPID key. nil, or with no key: Available is false and
	// nothing is sent.
	//
	// forge:optional-dep
	Config *configv1.WebPushConfig
	// Guard dials; nil is netguard.New(), the guard http/request@1 uses.
	//
	// forge:optional-dep
	Guard Dialer
	// TLS is the client's TLS configuration; nil is Go's default. Tests trust
	// their fake push service with it.
	//
	// forge:optional-dep
	TLS *tls.Config
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

// Subscription is where one browser is reached: PushSubscription's endpoint
// and keys, as the browser gave them.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// Urgency tells the push service whether a sleeping device is worth waking
// (RFC 8030 §5.3).
type Urgency string

const (
	UrgencyNormal Urgency = "normal"
	UrgencyHigh   Urgency = "high"
)

// Message is what is sent. Payload is at most MaxPayload bytes.
type Message struct {
	Payload []byte
	// TTL is how long the push service keeps it for a device it cannot reach.
	TTL     time.Duration
	Urgency Urgency
}

// Status is what became of a message.
type Status string

const (
	// Accepted: the push service took it.
	Accepted Status = "accepted"
	// Gone: the subscription has ended, and never works again.
	Gone Status = "gone"
	// RateLimited: the push service asked to slow down; nothing was sent.
	RateLimited Status = "rate_limited"
	// Rejected: the push service refused the message; nothing was sent.
	Rejected Status = "rejected"
	// Unreached: no connection was made, so nothing was sent.
	Unreached Status = "unreached"
	// Uncertain: the request may have arrived (a timeout, a dropped
	// connection, a 5xx).
	Uncertain Status = "uncertain"
)

// Result is how one Send ended.
type Result struct {
	Status Status
	// Code is the push service's HTTP status; 0 when none came.
	Code int
	// RetryAfter is how long a RateLimited answer asked to wait; 0 when it
	// did not say.
	RetryAfter time.Duration
	// Err is why, for the log; nil when Accepted. It never holds the endpoint.
	Err error
}

//forge:contract
type service struct {
	vapid  *vapid // nil: not configured
	client *http.Client
	now    func() time.Time
}

// New builds the sender. A key that is set and malformed is an error: a
// deployment that meant to send must not quietly not.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	s := &service{now: time.Now}
	if deps.Now != nil {
		s.now = deps.Now
	}
	if key := deps.Config.GetVapidPrivateKey(); key != "" {
		v, err := newVAPID(key, deps.Config.GetSubject())
		if err != nil {
			return nil, err
		}
		s.vapid = v
	}
	dial := netguard.New().DialContext
	if deps.Guard != nil {
		dial = deps.Guard.DialContext
	}
	// forge:lint-disable-next-line forge-tracing-raw-http-client: the traced client records the endpoint, a secret, and sends our trace ids to the push service; Send opens its own span
	s.client = &http.Client{
		Transport: &http.Transport{
			DialContext:           dial,
			Proxy:                 nil, // a proxy would dial on our behalf, unguarded
			TLSClientConfig:       deps.TLS,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   RequestTimeout,
			ResponseHeaderTimeout: RequestTimeout,
			MaxIdleConns:          32,
			IdleConnTimeout:       90 * time.Second,
		},
		Timeout: RequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return s, nil
}

// PublicKey is the key browsers subscribe with, unpadded base64url; "" when
// this deployment cannot send.
func (s *service) PublicKey() string {
	if s.vapid == nil {
		return ""
	}
	return s.vapid.public
}

// Check reports why sub could never be sent to: an endpoint that is not a
// plain https URL on the default port, or keys that are not a browser's. It
// does not resolve the host; the guard judges the address when it dials.
func (s *service) Check(sub Subscription) error {
	if _, err := endpointURL(sub.Endpoint); err != nil {
		return err
	}
	_, _, err := subscriptionKeys(sub)
	return err
}

// Send posts m to sub once; it never retries.
func (s *service) Send(ctx context.Context, sub Subscription, m Message) Result {
	if s.vapid == nil {
		return Result{Status: Unreached, Err: ErrUnavailable}
	}
	u, err := endpointURL(sub.Endpoint)
	if err != nil {
		return Result{Status: Rejected, Err: err}
	}
	ctx, span := otel.Tracer("webpush").Start(ctx, "POST "+u.Host, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("server.address", u.Hostname())))
	defer span.End()
	r := s.post(ctx, u, sub, m)
	span.SetAttributes(attribute.String("webpush.status", string(r.Status)), attribute.Int("http.response.status_code", r.Code))
	if r.Err != nil && r.Status != Gone {
		span.SetStatus(codes.Error, r.Err.Error())
	}
	return r
}

func (s *service) post(ctx context.Context, u *url.URL, sub Subscription, m Message) Result {
	body, err := encrypt(sub, m.Payload)
	if err != nil {
		return Result{Status: Rejected, Err: err}
	}
	authorization, err := s.vapid.authorization(u.Scheme+"://"+u.Host, s.now())
	if err != nil {
		return Result{Status: Unreached, Err: err}
	}
	// Whether a connection was ever made is what tells "certainly not sent"
	// from "maybe".
	connected := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected = true }})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return Result{Status: Rejected, Err: errors.New("webpush: the endpoint is not a usable URL")}
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(m.TTL/time.Second)))
	req.Header.Set("Urgency", string(m.Urgency))
	req.Header.Set("User-Agent", userAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		status := Unreached
		if connected {
			status = Uncertain
		}
		return Result{Status: status, Err: fmt.Errorf("webpush: post to %s: %w", u.Host, withoutURL(err))}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	return s.classify(u.Host, resp)
}

func (s *service) classify(host string, resp *http.Response) Result {
	r := Result{Code: resp.StatusCode}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		r.Status = Accepted
		return r
	case code == http.StatusNotFound || code == http.StatusGone:
		r.Status = Gone
	case code == http.StatusTooManyRequests:
		r.Status = RateLimited
		r.RetryAfter = s.retryAfter(resp.Header.Get("Retry-After"))
	case code >= 500:
		r.Status = Uncertain
	default:
		r.Status = Rejected
	}
	r.Err = fmt.Errorf("webpush: %s answered %d", host, resp.StatusCode)
	return r
}

// retryAfter reads a Retry-After header: seconds, or a date.
func (s *service) retryAfter(v string) time.Duration {
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, at.Sub(s.now()))
	}
	return 0
}

// endpointURL parses an endpoint. Its error never holds the endpoint.
func endpointURL(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, errors.New("webpush: the endpoint is not a URL")
	}
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return nil, errors.New("webpush: the endpoint is not a plain https URL")
	}
	return u, nil
}

// withoutURL is err without the *url.Error around it, whose text is the whole
// request URL.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
