package guardedhttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type observingCred struct {
	applyErr error
	status   int
	err      error
	observed int
	sawReq   *http.Request
}

func (c *observingCred) Apply(req *http.Request) error {
	c.sawReq = req
	return c.applyErr
}

func (c *observingCred) Observe(resp *http.Response, err error) {
	c.observed++
	c.err = err
	if resp != nil {
		c.status = resp.StatusCode
		if resp.Request != c.sawReq {
			panic("the response does not carry the request the credential signed")
		}
	}
}

func TestDoTellsAnObservingCredentialTheStatus(t *testing.T) {
	target, _ := url.Parse("https://example.com/rpc?q=1")
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	})}
	cred := &observingCred{}
	if _, err := Do(context.Background(), client, "GET", target, http.Header{}, nil, 10, cred); err != nil {
		t.Fatal(err)
	}
	if cred.observed != 1 || cred.status != 202 {
		t.Fatalf("observed %d times, status %d; want once, 202", cred.observed, cred.status)
	}
}

func TestDoTellsAnObservingCredentialAboutAFailedSend(t *testing.T) {
	target, _ := url.Parse("https://example.com/rpc")
	boom := errors.New("connection refused")
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, boom })}
	cred := &observingCred{}
	if _, err := Do(context.Background(), client, "GET", target, http.Header{}, nil, 10, cred); err == nil {
		t.Fatal("a failed send succeeded")
	}
	if cred.observed != 1 || !errors.Is(cred.err, boom) || cred.status != 0 {
		t.Fatalf("observed %d, err %v, status %d", cred.observed, cred.err, cred.status)
	}
}

func TestDoDoesNotObserveWhenApplyRefuses(t *testing.T) {
	target, _ := url.Parse("https://example.com/rpc")
	sent := false
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { sent = true; return nil, nil })}
	cred := &observingCred{applyErr: errors.New("refused")}
	if _, err := Do(context.Background(), client, "GET", target, http.Header{}, nil, 10, cred); err == nil {
		t.Fatal("a refusing credential succeeded")
	}
	if sent || cred.observed != 0 {
		t.Fatalf("sent=%v observed=%d; a refused request is neither sent nor observed", sent, cred.observed)
	}
}

func TestDoWorksWithACredentialThatDoesNotObserve(t *testing.T) {
	target, _ := url.Parse("https://example.com/rpc")
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	if _, err := Do(context.Background(), client, "GET", target, http.Header{}, nil, 10, plainCred{}); err != nil {
		t.Fatal(err)
	}
}

type plainCred struct{}

func (plainCred) Apply(*http.Request) error { return nil }
