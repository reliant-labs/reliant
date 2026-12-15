package serverclient

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxBodyPrefix bounds the body kept from a failing response, for
// classification only.
const maxBodyPrefix = 2 << 10

var errResponseTooLarge = errors.New("serverclient: response exceeds the size limit")

// authTransport authorizes each request, caps each response body, and records
// what a failing response said: the SDK's errors carry none of it.
type authTransport struct {
	base           http.RoundTripper
	auth           Authorizer
	acceptLanguage string
	maxBytes       int64
	rec            *recorder
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if t.acceptLanguage != "" {
		r.Header.Set("Accept-Language", t.acceptLanguage)
	}
	if t.auth != nil {
		if err := t.auth.Apply(r); err != nil {
			t.rec.setApplyErr(err)
			if r.Body != nil {
				_ = r.Body.Close()
			}
			return nil, err
		}
	}
	resp, err := t.base.RoundTrip(r)
	if o, ok := t.auth.(interface {
		Observe(*http.Response, error)
	}); ok {
		if resp != nil && resp.Request == nil {
			resp.Request = r
		}
		o.Observe(resp, err)
	}
	if err != nil {
		return nil, err
	}
	body := io.ReadCloser(&cappedBody{rc: resp.Body, remaining: t.maxBytes, rec: t.rec})
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		t.rec.setFailure(nil)
	} else {
		prefix, _ := io.ReadAll(io.LimitReader(body, maxBodyPrefix))
		t.rec.setFailure(&httpFailure{
			status:     resp.StatusCode,
			bodyPrefix: string(prefix),
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
			authHeader: resp.Header.Get("WWW-Authenticate"),
		})
		body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(prefix), body), body}
	}
	resp.Body = body
	return resp, nil
}

// cappedBody fails a read past the cap rather than truncating silently: a
// cut JSON-RPC message would surface as a parse error naming nothing.
type cappedBody struct {
	rc        io.ReadCloser
	remaining int64
	rec       *recorder
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		// Probe for one more byte: a body exactly at the cap is fine.
		var one [1]byte
		n, err := b.rc.Read(one[:])
		if n > 0 {
			b.rec.setTooLarge()
			return 0, errResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.rc.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *cappedBody) Close() error { return b.rc.Close() }

type httpFailure struct {
	status     int
	bodyPrefix string
	retryAfter time.Duration
	authHeader string
}

// recorder holds what one session's transport saw. failure is the latest
// non-2xx response, cleared by any later 2xx one, so a discover the server
// refused before an initialize that worked is not blamed for a later error.
type recorder struct {
	mu       sync.Mutex
	failure  *httpFailure
	tooLarge bool
	applyErr error
}

type recordSnapshot struct {
	failure  *httpFailure
	tooLarge bool
	applyErr error
}

func (r *recorder) setFailure(f *httpFailure) {
	r.mu.Lock()
	r.failure = f
	r.mu.Unlock()
}

func (r *recorder) setTooLarge() {
	r.mu.Lock()
	r.tooLarge = true
	r.mu.Unlock()
}

func (r *recorder) setApplyErr(err error) {
	r.mu.Lock()
	if r.applyErr == nil {
		r.applyErr = err
	}
	r.mu.Unlock()
}

func (r *recorder) snapshot() recordSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return recordSnapshot{failure: r.failure, tooLarge: r.tooLarge, applyErr: r.applyErr}
}

// parseRetryAfter reads Retry-After as delay-seconds or an HTTP date; zero
// when absent, unparseable or in the past.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d.Round(time.Second)
		}
	}
	return 0
}
