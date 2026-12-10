package serverclient_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
)

// observingBearer is a credential that counts what it is told about each
// request, as an audited connection does.
type observingBearer struct {
	bearer
	mu       sync.Mutex
	applied  []*http.Request
	statuses []int
}

func (o *observingBearer) Apply(r *http.Request) error {
	o.mu.Lock()
	o.applied = append(o.applied, r)
	o.mu.Unlock()
	return o.bearer.Apply(r)
}

func (o *observingBearer) Observe(resp *http.Response, _ error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if resp != nil && resp.Request != nil {
		for _, a := range o.applied {
			if a == resp.Request {
				o.statuses = append(o.statuses, resp.StatusCode)
				return
			}
		}
	}
	o.statuses = append(o.statuses, -1)
}

// Every HTTP request of an MCP session is signed and observed: one tool call
// is as many requests as the session makes. The test pins that number, which is
// how many audit rows a call writes for a connection audited per request.
func TestEveryRequestOfASessionIsObservedWithItsOwnRequest(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "read_doc"})
	cred := &observingBearer{bearer: bearer(token)}
	if _, err := serverclient.New(srv.Client().Transport).Call(context.Background(), endpoint(srv), cred, serverclient.CallRequest{Tool: "read_doc"}); err != nil {
		t.Fatal(err)
	}
	if len(cred.applied) == 0 {
		t.Fatal("no request was signed")
	}
	if len(cred.statuses) != len(cred.applied) {
		t.Fatalf("%d requests signed, %d observed", len(cred.applied), len(cred.statuses))
	}
	for i, s := range cred.statuses {
		if s < 200 || s >= 300 {
			t.Errorf("request %d observed status %d, want its own 2xx response", i, s)
		}
	}
	for _, r := range srv.Requests() {
		t.Logf("request: %s %s", r.HTTPMethod, r.Method)
	}
	// The audit volume of an MCP call: against a stateless server a call is
	// the initialize round-trip and the tools/call, so two rows.
	if n := len(cred.applied); n != 2 {
		t.Errorf("one MCP tools/call made %d HTTP requests, want 2", n)
	}
	if n := len(srv.Requests()); n != len(cred.applied) {
		t.Errorf("server saw %d requests, credential signed %d", n, len(cred.applied))
	}
}

func TestObserveIsNotCalledOnACredentialWithoutIt(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "read_doc"})
	if _, err := serverclient.New(srv.Client().Transport).Call(context.Background(), endpoint(srv), bearer(token), serverclient.CallRequest{Tool: "read_doc"}); err != nil {
		t.Fatal(err)
	}
}
