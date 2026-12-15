package httpaction

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// auditedCred stands in for an audited connection: Apply opens a "row" bound
// to the request's context, AuditRedirect opens one per hop (and can be told to
// fail), and Observe records each response's status on its request's row.
type auditedCred struct {
	fakeCred
	mu       sync.Mutex
	rows     []*auditRow
	failFrom int // AuditRedirect fails from this hop on; 0 never
	hops     int
}

type auditRow struct {
	method string
	status int
}

type auditRowKey struct{}

func (c *auditedCred) open(req *http.Request) {
	row := &auditRow{method: req.Method}
	c.rows = append(c.rows, row)
	*req = *req.WithContext(context.WithValue(req.Context(), auditRowKey{}, row))
}

func (c *auditedCred) Apply(r *http.Request) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open(r)
	return c.fakeCred.Apply(r)
}

func (c *auditedCred) AuditRedirect(next *http.Request) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hops++
	if prev, _ := next.Response.Request.Context().Value(auditRowKey{}).(*auditRow); prev != nil {
		prev.status = next.Response.StatusCode
	}
	if c.failFrom != 0 && c.hops >= c.failFrom {
		return errors.New("audit store is down")
	}
	c.open(next)
	return nil
}

func (c *auditedCred) Observe(resp *http.Response, _ error) {
	if resp == nil || resp.Request == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if row, _ := resp.Request.Context().Value(auditRowKey{}).(*auditRow); row != nil {
		row.status = resp.StatusCode
	}
}

const redirectManifest = `
id: acme
version: 1
display_name: Acme
connection:
  base_url: "https://blue.acme.example.com/api"
  auth:
    - api_key: { in: header, name: X-Key }
actions:
  - id: thing.post
    placement: server
    params: { type: object }
    request:
      method: POST
      path: /things
      body:
        name: widget
`

func redirectRun(t *testing.T, cred Credential, h http.Handler) (*Result, error) {
	t.Helper()
	srv := netguardtest.NewTLSServer(t, h)
	m, err := manifest.Parse([]byte(redirectManifest), manifest.TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	r := tenantRunner(t, srv)
	return r.RunAuthenticated(context.Background(), m, m.GetActions()[0], map[string]any{}, &fixedSource{cred: cred}, CallSite{RunID: "run"})
}

// A 307 replays the POST, credential and body, to the new path of the same
// host without the connection's Apply running again: each hop is its own audit
// row, the 307 on the first and the final status on the second.
func TestRedirectHopOfAnAuditedCredentialIsItsOwnRowWithItsOwnStatus(t *testing.T) {
	var keys []string
	var bodies []string
	cred := &auditedCred{fakeCred: fakeCred{id: "c1", secret: "key-1"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/things", func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("X-Key"))
		http.Redirect(w, r, "/api/things/created", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/things/created", func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("X-Key"))
		b := make([]byte, 64)
		n, _ := r.Body.Read(b)
		bodies = append(bodies, string(b[:n]))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	res, err := redirectRun(t, cred, mux)
	if err != nil || res.IsError {
		t.Fatalf("run: %v %+v", err, res)
	}
	if len(keys) != 2 || keys[0] != "key-1" || keys[1] != "key-1" {
		t.Fatalf("the credential rode both hops: %v", keys)
	}
	if len(cred.rows) != 2 {
		t.Fatalf("want one row per hop, got %d", len(cred.rows))
	}
	if cred.rows[0].status != 307 || cred.rows[1].status != 201 {
		t.Errorf("statuses = %d, %d; want 307, 201", cred.rows[0].status, cred.rows[1].status)
	}
	if cred.rows[1].method != "POST" {
		t.Errorf("the replayed hop is a POST, got %q", cred.rows[1].method)
	}
	if len(bodies) != 1 || bodies[0] == "" {
		t.Errorf("a 307 replays the body: %v", bodies)
	}
}

// If the second hop's row cannot be written the redirect is refused, so only
// the first credentialed request ever reaches the server.
func TestRedirectHopIsRefusedWhenItsAuditRowCannotBeWritten(t *testing.T) {
	var hits []string
	cred := &auditedCred{fakeCred: fakeCred{id: "c1", secret: "key-1"}, failFrom: 1}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/things", func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path+" "+r.Header.Get("X-Key"))
		http.Redirect(w, r, "/api/things/created", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/things/created", func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path+" "+r.Header.Get("X-Key"))
		w.WriteHeader(http.StatusCreated)
	})
	_, err := redirectRun(t, cred, mux)
	if err == nil {
		t.Fatal("a redirect whose audit row cannot be written was followed")
	}
	if len(hits) != 1 || hits[0] != "/api/things key-1" {
		t.Fatalf("only the first request may reach the server, got %v", hits)
	}
	if len(cred.rows) != 1 || cred.rows[0].status != 307 {
		t.Errorf("the first hop's row keeps the redirect's status: %+v", cred.rows)
	}
}

// A credential that does not audit redirects is followed as before.
func TestRedirectOfACredentialWithoutAuditIsUnchanged(t *testing.T) {
	cred := fakeCred{id: "c1", secret: "key-1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/things", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/things/created", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/things/created", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	res, err := redirectRun(t, cred, mux)
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("run: %v %+v", err, res)
	}
}
