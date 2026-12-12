package httpaction

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const policySecret = "synthetic-pinned-key"

// pinnedCred writes X-Key and holds a host list like a pinned connection.
// It records what it was asked, so a test can see every hop was judged.
type pinnedCred struct {
	list []string
	// refuse, when set, also refuses a URL (the hop's path, say), to prove
	// the policy is consulted even where the start-host pin would pass.
	refuse func(*url.URL) bool

	mu      sync.Mutex
	applied int
	asked   []string
}

func (c *pinnedCred) ConnectionID() string      { return "pinned" }
func (c *pinnedCred) Params() map[string]string { return nil }
func (c *pinnedCred) Scrub(s string) string     { return strings.ReplaceAll(s, policySecret, "[redacted]") }
func (c *pinnedCred) Apply(r *http.Request) error {
	c.mu.Lock()
	c.applied++
	c.mu.Unlock()
	if !hostlist.MatchesRequest(c.list, r) {
		return fmt.Errorf("apply refused %s", r.URL.Hostname())
	}
	r.Header.Set("X-Key", policySecret)
	return nil
}
func (c *pinnedCred) AllowsURL(u *url.URL) error {
	c.mu.Lock()
	c.asked = append(c.asked, u.Host+u.Path)
	c.mu.Unlock()
	if !hostlist.Matches(c.list, u) || (c.refuse != nil && c.refuse(u)) {
		return fmt.Errorf("policy refused %s", u.Host)
	}
	return nil
}

type hit struct {
	host, path, key, body string
}

type recorder struct {
	mu   sync.Mutex
	hits []hit
}

func (r *recorder) add(req *http.Request) {
	b, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.hits = append(r.hits, hit{req.Host, req.URL.Path, req.Header.Get("X-Key"), string(b)})
	r.mu.Unlock()
}

func (r *recorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, h := range r.hits {
		out = append(out, h.host+h.path)
	}
	return out
}

func runPinned(t *testing.T, handler func(rec *recorder, w http.ResponseWriter, r *http.Request), cred Credential, params map[string]any) (*Result, *recorder, error) {
	t.Helper()
	rec := &recorder{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		handler(rec, w, r)
	}))
	m, action := builtinHTTPRequest(t)
	params["connection"] = "pinned"
	res, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, action, params, &fixedSource{cred: cred}, CallSite{RunID: "run"})
	return res, rec, err
}

func redirectTo(loc string, code int) func(*recorder, http.ResponseWriter, *http.Request) {
	return func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", loc)
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

func TestRedirectsOfAPinnedCredential(t *testing.T) {
	const start = "https://api.example.com/redirect"
	for name, tc := range map[string]struct {
		location string
		want     string
	}{
		"another host":          {"https://evil.example.com/target", "a credential is never sent to a second host"},
		"the same host, a port": {"https://api.example.com:8443/target", "a credential is never sent to a second host"},
		"https to http":         {"http://api.example.com/target", "only sent over https"},
		"another host, http":    {"http://evil.example.com/target", "redirect refused"},
	} {
		t.Run(name, func(t *testing.T) {
			cred := &pinnedCred{list: []string{"api.example.com"}}
			_, rec, err := runPinned(t, redirectTo(tc.location, http.StatusFound), cred, map[string]any{"url": start})
			require.ErrorContains(t, err, "redirect refused")
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths(), "the target was never requested")
			assert.NotContains(t, fmt.Sprint(err), policySecret)
		})
	}
}

// 307 and 308 replay the method and the body; both must still stop at the
// host check, with nothing replayed at the target.
func TestRedirectWithABodyIsNotReplayedAtAnotherHost(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			cred := &pinnedCred{list: []string{"api.example.com"}}
			_, rec, err := runPinned(t, redirectTo("https://evil.example.com/target", code), cred,
				map[string]any{"url": "https://api.example.com/redirect", "method": "POST", "body": map[string]any{"secret": "payload"}})
			require.ErrorContains(t, err, "redirect refused")
			rec.mu.Lock()
			defer rec.mu.Unlock()
			require.Len(t, rec.hits, 1, "only the start was requested")
			assert.Equal(t, "api.example.com", rec.hits[0].host)
		})
	}
}

// The policy is the credential's own rule, so it applies where the start-host
// pin alone would let a hop through: the same host, another path.
func TestHostPolicyIsConsultedOnEveryHop(t *testing.T) {
	cred := &pinnedCred{list: []string{"api.example.com"}, refuse: func(u *url.URL) bool { return u.Path == "/blocked" }}
	handler := func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a":
			http.Redirect(w, r, "/b", http.StatusFound)
		case "/b":
			http.Redirect(w, r, "/c", http.StatusFound)
		case "/c":
			http.Redirect(w, r, "/blocked", http.StatusFound)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}
	_, rec, err := runPinned(t, handler, cred, map[string]any{"url": "https://api.example.com/a"})
	require.ErrorContains(t, err, "redirect refused")
	require.ErrorContains(t, err, "policy refused")
	assert.Equal(t, []string{"api.example.com/a", "api.example.com/b", "api.example.com/c"}, rec.paths(), "/blocked was never requested")
	cred.mu.Lock()
	defer cred.mu.Unlock()
	assert.Equal(t, []string{"api.example.com/b", "api.example.com/c", "api.example.com/blocked"}, cred.asked, "every hop was judged")
	assert.Equal(t, 1, cred.applied, "Go copies the headers onto a redirect without calling Apply again: the policy is the only gate on the hops")
}

func TestAllowedRedirectOnTheSameHostStillWorks(t *testing.T) {
	cred := &pinnedCred{list: []string{"api.example.com"}}
	handler := func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
	res, rec, err := runPinned(t, handler, cred, map[string]any{"url": "https://api.example.com/old"})
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res)
	assert.Equal(t, []string{"api.example.com/old", "api.example.com/new"}, rec.paths())
	assert.Equal(t, policySecret, rec.hits[1].key, "the copied header is what authenticates the second hop")
}

func TestReturnedRedirectIsNeverSentToTheTarget(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"follow_redirects false": {"url": "https://api.example.com/redirect", "follow_redirects": false},
	} {
		t.Run(name, func(t *testing.T) {
			cred := &pinnedCred{list: []string{"api.example.com"}}
			res, rec, err := runPinned(t, redirectTo("https://evil.example.com/target", http.StatusFound), cred, params)
			require.NoError(t, err)
			require.False(t, res.IsError, "%+v", res)
			assert.Equal(t, http.StatusFound, res.StatusCode)
			headers, _ := res.Data["headers"].(map[string]any)
			assert.Equal(t, "https://evil.example.com/target", headers["location"])
			assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths(), "the target was not requested")
			cred.mu.Lock()
			defer cred.mu.Unlock()
			assert.Empty(t, cred.asked, "nothing was followed, so nothing was judged")
		})
	}
}

const paginatedAnyHost = `
id: web
version: 1
display_name: Web
connection: { allow_any_public_host: true, auth_optional: true, auth: [{ api_key: {} }] }
actions:
  - id: list
    placement: server
    mutates: false
    params: { type: object, properties: { url: { type: string }, connection: { type: string } } }
    request:
      method: GET
      url: "{{ params.url }}"
      pagination: { style: next_url, next_url: "response.next" }
    output: { select: "response.items" }
`

func runPaginated(t *testing.T, next string, cred Credential) (*Result, *recorder, error) {
	t.Helper()
	rec := &recorder{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[1],"next":"` + next + `"}`))
	}))
	m, err := manifest.Parse([]byte(paginatedAnyHost), manifest.TrustCurated)
	require.NoError(t, err)
	res, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, m.GetActions()[0],
		map[string]any{"url": "https://api.example.com/list", "connection": "pinned"}, &fixedSource{cred: cred}, CallSite{RunID: "run"})
	if err == nil {
		require.Equal(t, "pinned", res.ConnectionID, "the call was authenticated")
	}
	return res, rec, err
}

func TestPaginationLinkToAnotherHostIsRefused(t *testing.T) {
	for name, next := range map[string]string{
		"another host": "https://evil.example.com/list?page=2",
		"another port": "https://api.example.com:8443/list?page=2",
		"http":         "http://api.example.com/list?page=2",
	} {
		t.Run(name, func(t *testing.T) {
			cred := &pinnedCred{list: []string{"api.example.com"}}
			_, rec, err := runPaginated(t, next, cred)
			require.ErrorContains(t, err, "pagination link refused")
			assert.Equal(t, []string{"api.example.com/list"}, rec.paths(), "the link was never requested")
		})
	}
}

func TestPaginationLinkIsJudgedByThePolicy(t *testing.T) {
	cred := &pinnedCred{list: []string{"api.example.com"}, refuse: func(u *url.URL) bool { return u.Path == "/elsewhere" }}
	_, rec, err := runPaginated(t, "/elsewhere?page=2", cred)
	require.ErrorContains(t, err, "pagination link refused")
	require.ErrorContains(t, err, "policy refused")
	assert.Equal(t, []string{"api.example.com/list"}, rec.paths())
}

// The step's own credential is stacked after the connection's: either one's
// policy refusing is enough, and a credential without a policy adds none.
func TestStackedCredentialAsksBothPolicies(t *testing.T) {
	conn := &pinnedCred{list: []string{"api.example.com"}}
	step := &pinnedCred{list: []string{"api.example.com"}, refuse: func(u *url.URL) bool { return u.Path == "/target" }}
	stacked := withStepCredential(conn, step)
	hp, ok := stacked.(HostPolicy)
	require.True(t, ok, "a stacked credential has a host policy")

	require.NoError(t, hp.AllowsURL(mustURL(t, "https://api.example.com/fine")))
	require.Error(t, hp.AllowsURL(mustURL(t, "https://evil.example.com/fine")), "the connection's list")
	require.Error(t, hp.AllowsURL(mustURL(t, "https://api.example.com/target")), "the step's rule")

	// A step credential with no policy of its own leaves the connection's in force.
	plain := withStepCredential(conn, fakeCred{id: "s", secret: "x"})
	require.Error(t, plain.(HostPolicy).AllowsURL(mustURL(t, "https://evil.example.com/")))
	require.NoError(t, plain.(HostPolicy).AllowsURL(mustURL(t, "https://api.example.com/")))
}

func TestStackedCredentialRefusesARedirectEndToEnd(t *testing.T) {
	m, action := builtinHTTPRequest(t)
	rec := &recorder{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/blocked", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	conn := &pinnedCred{list: []string{"api.example.com"}}
	step := &pinnedCred{list: []string{"api.example.com"}, refuse: func(u *url.URL) bool { return u.Path == "/blocked" }}
	src := &fixedSource{cred: conn}
	_, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, action,
		map[string]any{"url": "https://api.example.com/old", "connection": "pinned"}, src, CallSite{RunID: "run", StepCredential: step})
	require.ErrorContains(t, err, "redirect refused")
	assert.Equal(t, []string{"api.example.com/old"}, rec.paths())
}

// A credential that has no host policy keeps the behaviour it had.
func TestCredentialWithoutAPolicyStillFollowsASameHostRedirect(t *testing.T) {
	handler := func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}
	res, rec, err := runPinned(t, handler, fakeCred{id: "pinned", secret: policySecret}, map[string]any{"url": "https://api.example.com/old"})
	require.NoError(t, err)
	require.False(t, res.IsError)
	assert.Len(t, rec.paths(), 2)
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

// boundCred is pinnedCred that says its list replaces the start-host pin.
type boundCred struct{ *pinnedCred }

func (boundCred) HostListBound() bool { return true }

// boundNoPolicy reports bound but has no host policy, so nothing would enforce
// its list: the start-host pin must stay.
type boundNoPolicy struct{ fakeCred }

func (boundNoPolicy) HostListBound() bool { return true }

var (
	_ HostListBound = boundCred{}
	_ HostPolicy    = boundCred{}
)

func redirectChain(host string) func(*recorder, http.ResponseWriter, *http.Request) {
	return func(_ *recorder, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://"+host+"/landed", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

// A bound credential's list decides: a hop to another LISTED host is followed,
// to an unlisted one is refused. (The tests above use an unbound credential,
// whose start-host pin refuses any second host.)
func TestHostListBoundCredentialFollowsTheListAcrossHosts(t *testing.T) {
	cred := boundCred{&pinnedCred{list: []string{"api.example.com", "other.example.com"}}}
	res, rec, err := runPinned(t, redirectChain("other.example.com"), cred, map[string]any{"url": "https://api.example.com/redirect"})
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res)
	assert.Equal(t, []string{"api.example.com/redirect", "other.example.com/landed"}, rec.paths())

	_, rec, err = runPinned(t, redirectChain("evil.example.com"), boundCred{&pinnedCred{list: []string{"api.example.com", "other.example.com"}}},
		map[string]any{"url": "https://api.example.com/redirect"})
	require.ErrorContains(t, err, "redirect refused")
	assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())
}

// A credential that reports bound without a host policy keeps the start-host
// pin: dropping it would leave the hop checked by nothing.
func TestBoundCredentialWithoutAPolicyKeepsTheStartHostPin(t *testing.T) {
	var cred Credential = boundNoPolicy{fakeCred{id: "pinned", secret: policySecret}}
	_, isPolicy := cred.(HostPolicy)
	require.False(t, isPolicy)
	_, rec, err := runPinned(t, redirectChain("other.example.com"), cred, map[string]any{"url": "https://api.example.com/redirect"})
	require.ErrorContains(t, err, "redirect refused")
	require.ErrorContains(t, err, "a credential is never sent to a second host")
	assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())
}

// A step credential stacked on a bound connection is held to the start host:
// the stack is not itself bound, so listed-to-listed is refused.
func TestStackedCredentialOverABoundConnectionKeepsTheStartHostPin(t *testing.T) {
	conn := boundCred{&pinnedCred{list: []string{"api.example.com", "other.example.com"}}}
	step := &pinnedCred{list: []string{"api.example.com", "other.example.com"}}
	stacked := withStepCredential(conn, step)
	if hb, ok := stacked.(HostListBound); ok {
		require.False(t, hb.HostListBound(), "a stacked credential is never bound")
	}

	m, action := builtinHTTPRequest(t)
	rec := &recorder{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		redirectChain("other.example.com")(rec, w, r)
	}))
	_, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, action,
		map[string]any{"url": "https://api.example.com/redirect", "connection": "pinned"}, &fixedSource{cred: conn},
		CallSite{RunID: "run", StepCredential: step})
	require.ErrorContains(t, err, "redirect refused")
	require.ErrorContains(t, err, "a credential is never sent to a second host")
	assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths(), "the second listed host was never requested")
}

// Pagination follows a link from one listed host to another listed host with
// a bound credential, and refuses one to an unlisted host.
func TestPaginationFromOneListedHostToAnotherIsFollowed(t *testing.T) {
	list := []string{"api.example.com", "other.example.com"}
	rec := &recorder{}
	hit := 0
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.Header().Set("Content-Type", "application/json")
		hit++
		next := ""
		if hit == 1 {
			next = "https://other.example.com/list?page=2"
		}
		_, _ = w.Write([]byte(`{"items":[` + fmt.Sprint(hit) + `],"next":"` + next + `"}`))
	}))
	m, err := manifest.Parse([]byte(paginatedAnyHost), manifest.TrustCurated)
	require.NoError(t, err)
	res, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, m.GetActions()[0],
		map[string]any{"url": "https://api.example.com/list", "connection": "pinned"},
		&fixedSource{cred: boundCred{&pinnedCred{list: list}}}, CallSite{RunID: "run"})
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res)
	assert.Equal(t, []string{"api.example.com/list", "other.example.com/list"}, rec.paths())
	assert.Equal(t, []any{1.0, 2.0}, res.Data["items"])

	// The same link to an unlisted host is refused, and never requested.
	_, rec2, err := runPaginated(t, "https://evil.example.com/list?page=2", boundCred{&pinnedCred{list: list}})
	require.ErrorContains(t, err, "pagination link refused")
	assert.Equal(t, []string{"api.example.com/list"}, rec2.paths())
}

// Runner.Client never follows a redirect: a 3xx is the answer, and the target
// is never requested, so a credential an executor applied cannot be replayed
// onto another host by net/http's default redirect handling.
func TestRunnerClientReturnsRedirectsWithoutFollowing(t *testing.T) {
	hits := &recorder{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.add(r)
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte("landed"))
	}))
	runner := tenantRunner(t, srv)
	c := runner.Client()
	require.NotNil(t, c.CheckRedirect)

	req, err := http.NewRequest(http.MethodGet, "https://api.example.com/old", nil)
	require.NoError(t, err)
	req.Header.Set("X-Key", policySecret)
	resp, err := c.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Equal(t, "/new", resp.Header.Get("Location"))
	assert.Equal(t, []string{"api.example.com/old"}, hits.paths(), "the target was not requested")

	// The runner's own client is untouched: Client returns a copy.
	assert.Nil(t, runner.client.CheckRedirect)
	assert.NotSame(t, runner.client, c)
}

// A change made to what Client returns does not change the runner; WithTransport
// does, and the runner's requests then go through it.
func TestRunnerWithTransportReplacesWhatIsSent(t *testing.T) {
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("X-Via")))
	}))
	runner := tenantRunner(t, srv)

	runner.Client().Transport = viaTransport{base: runner.client.Transport}
	req, err := http.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	require.NoError(t, err)
	resp, err := runner.client.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Empty(t, string(body), "changing a copy changed nothing")

	swapped := runner.WithTransport(viaTransport{base: runner.client.Transport})
	req, err = http.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	require.NoError(t, err)
	resp, err = swapped.client.Do(req)
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, "swapped", string(body))
	assert.Same(t, runner.executors, swapped.executors)
}

type viaTransport struct{ base http.RoundTripper }

func (v viaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("X-Via", "swapped")
	return v.base.RoundTrip(r)
}
