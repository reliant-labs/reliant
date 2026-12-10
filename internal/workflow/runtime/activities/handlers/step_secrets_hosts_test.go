package handlers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

const hostKey = "synthetic-host-pinned-key"

var keyRef = stepsecrets.Ref{Environment: "trader/staging", Name: "TRADER_KEY"}

// slotsFor is the credential slot an Authorization header declares.
func slotsFor() []secretHeader {
	return []secretHeader{{name: "Authorization", prefix: "Bearer ", secret: "TRADER_KEY"}}
}

func secretWith(hosts ...string) map[string]stepsecrets.Secret {
	return map[string]stepsecrets.Secret{"TRADER_KEY": {Value: hostKey, AllowedHosts: hosts}}
}

func credFor(t *testing.T, hosts ...string) *secretHeaderCredential {
	t.Helper()
	c, err := newSecretHeaderCredential(slotsFor(), secretWith(hosts...))
	require.NoError(t, err)
	return c
}

func reqTo(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, rawURL, nil)
	require.NoError(t, err)
	return r
}

// A secret whose access entry pins hosts is written only into a request to one
// of them: Apply refuses any other host and a Host header naming another site,
// and the credential is a HostPolicy and HostListBound so the runner judges
// every redirect hop and pagination link by the same list.
func TestSecretHeaderCredentialIsHeldToTheGrantedHosts(t *testing.T) {
	c := credFor(t, "api.example.com", "eu.example.com")

	for _, ok := range []string{"https://api.example.com/v1", "https://eu.example.com/v1?x=1", "https://API.example.com:443/v1"} {
		req := reqTo(t, ok)
		require.NoError(t, c.Apply(req), ok)
		assert.Equal(t, "Bearer "+hostKey, req.Header.Get("Authorization"), ok)
		assert.NoError(t, c.AllowsURL(req.URL), ok)
	}
	for name, bad := range map[string]string{
		"another host":   "https://evil.example.com/v1",
		"a subdomain":    "https://x.api.example.com/v1",
		"another port":   "https://api.example.com:8443/v1",
		"http":           "http://api.example.com/v1",
		"an IP literal":  "https://203.0.113.9/v1",
		"userinfo":       "https://u:p@api.example.com/v1",
		"look-alike dot": "https://api.example.com.evil.test/v1",
	} {
		req := reqTo(t, bad)
		err := c.Apply(req)
		require.Error(t, err, name)
		assert.Empty(t, req.Header.Get("Authorization"), "%s: the value was never written", name)
		assert.Error(t, c.AllowsURL(req.URL), name)
		assert.NotContains(t, err.Error(), hostKey)
	}

	// req.Host replaces the URL's host as the Host header: a CDN routes on it.
	req := reqTo(t, "https://api.example.com/v1")
	req.Host = "evil.example.com"
	require.Error(t, c.Apply(req), "a listed address with another site's Host header")
	assert.Empty(t, req.Header.Get("Authorization"))
	req.Host = "API.example.com"
	require.NoError(t, c.Apply(req), "the same host in another case is the same host")

	var hl httpaction.HostListBound = c
	assert.True(t, hl.HostListBound())
	assert.Equal(t, "", c.ConnectionID())
}

// Several secrets in one request: it may go only where every one of them may.
func TestSecretHeaderCredentialIntersectsTheHostsOfItsSecrets(t *testing.T) {
	slots := []secretHeader{
		{name: "Authorization", prefix: "Bearer ", secret: "A"},
		{name: "X-Api-Key", secret: "B"},
	}
	secrets := map[string]stepsecrets.Secret{
		"A": {Value: "va", AllowedHosts: []string{"api.example.com", "eu.example.com"}},
		"B": {Value: "vb", AllowedHosts: []string{"api.example.com", "us.example.com"}},
	}
	c, err := newSecretHeaderCredential(slots, secrets)
	require.NoError(t, err)
	require.NoError(t, c.Apply(reqTo(t, "https://api.example.com/")))
	for _, h := range []string{"eu.example.com", "us.example.com", "evil.example.com"} {
		require.Error(t, c.Apply(reqTo(t, "https://"+h+"/")), h)
	}

	// Disjoint lists allow nothing, rather than falling back to anything.
	secrets["B"] = stepsecrets.Secret{Value: "vb", AllowedHosts: []string{"us.example.com"}}
	c, err = newSecretHeaderCredential(slots, secrets)
	require.NoError(t, err)
	for _, h := range []string{"api.example.com", "eu.example.com", "us.example.com"} {
		require.Error(t, c.Apply(reqTo(t, "https://"+h+"/")), h)
	}
}

// With no allowed_hosts nothing changes: no policy refuses a URL, the list does
// not replace the start-host pin, and Apply sends to whatever the runner lets
// through.
func TestSecretHeaderCredentialWithoutHostsKeepsTheStartHostPin(t *testing.T) {
	c := credFor(t)
	assert.False(t, c.HostListBound(), "the start host still decides")
	assert.NoError(t, c.AllowsURL(mustParseURL(t, "https://anything.example.net/")))
	req := reqTo(t, "https://api.example.com/")
	require.NoError(t, c.Apply(req))
	assert.Equal(t, "Bearer "+hostKey, req.Header.Get("Authorization"))

	// One pinned secret and one not: the list holds, and the start host pin is
	// kept for the unpinned one.
	mixed, err := newSecretHeaderCredential(
		[]secretHeader{{name: "Authorization", prefix: "Bearer ", secret: "A"}, {name: "X-Api-Key", secret: "B"}},
		map[string]stepsecrets.Secret{"A": {Value: "va", AllowedHosts: []string{"api.example.com"}}, "B": {Value: "vb"}})
	require.NoError(t, err)
	assert.False(t, mixed.HostListBound())
	require.Error(t, mixed.Apply(reqTo(t, "https://evil.example.com/")))
	require.NoError(t, mixed.Apply(reqTo(t, "https://api.example.com/")))
}

func mustParseURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func TestSecretHeaderCredentialRefusesAMissingOrUnsendableValue(t *testing.T) {
	_, err := newSecretHeaderCredential(slotsFor(), map[string]stepsecrets.Secret{})
	require.ErrorContains(t, err, "resolved to no value")
	_, err = newSecretHeaderCredential(slotsFor(), map[string]stepsecrets.Secret{"TRADER_KEY": {Value: "a\nb"}})
	require.ErrorContains(t, err, "line break")
	assert.NotContains(t, fmt.Sprint(err), "a\nb")
}

// toServer routes every dial, whatever host it names, to srv, and trusts its
// certificate (whose names include example.com): so a step is driven end to end
// against a real host name, with the host policy and the redirect rules real.
func toServer(srv *httptest.Server) http.RoundTripper {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	return &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12},
	}
}

type seen struct {
	mu   sync.Mutex
	hits []string
	keys []string
}

func (s *seen) add(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits = append(s.hits, r.Host+r.URL.Path)
	s.keys = append(s.keys, r.Header.Get("Authorization")+r.Header.Get("X-Api-Key")+r.Header.Get("X-Key")+r.Header.Get("X-Trader-Auth"))
}

func (s *seen) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...)
}

func hostActivity(srv *httptest.Server, resolver SecretResolver) *ActionActivity {
	runner := httpaction.NewRunner(netguardtest.Guard()).WithTransport(toServer(srv))
	return NewActionActivityWith(catalog.MustBuiltin(), runner, nil).WithSecretResolver(resolver)
}

func pinnedResolver(hosts ...string) *fakeResolver {
	r := traderResolver()
	r.hosts = map[stepsecrets.Ref][]string{keyRef: hosts}
	return r
}

func authHeader() map[string]any {
	return map[string]any{"Authorization": "Bearer " + stepsecrets.Marker("TRADER_KEY")}
}

// A step whose secret is pinned sends to a listed host, tells the controller
// which host it means to reach (so the ticket covers it), and nowhere else.
func TestPinnedSecretStepSendsToAListedHostAndNamesItToTheController(t *testing.T) {
	rec := &seen{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	resolver := pinnedResolver("api.example.com")
	a := hostActivity(srv, resolver)
	node := httpAction(t, map[string]any{"url": "https://API.example.com/v1/orders", "headers": authHeader()})
	out, _, _ := runSecretAction(t, a, node)
	require.False(t, out.GetIsError(), out.GetContent())
	assert.Equal(t, []string{"API.example.com/v1/orders"}, rec.paths(), "the request keeps the URL's spelling")
	assert.Equal(t, []string{"Bearer " + stagingKey}, rec.keys)
	require.Len(t, resolver.calls, 1)
	assert.Equal(t, "api.example.com", strings.ToLower(resolver.calls[0].host), "the controller is told the step's host")
}

// A step whose URL is not one of the secret's granted hosts is refused before
// anything is sent, and the failure names the host, never the value.
func TestPinnedSecretStepRefusesAHostThatWasNotGranted(t *testing.T) {
	rec := &seen{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rec.add(r) }))
	a := hostActivity(srv, pinnedResolver("api.example.com"))
	node := httpAction(t, map[string]any{"url": "https://evil.example.com/v1", "headers": authHeader()})
	out, in, logs := runSecretAction(t, a, node)
	require.True(t, out.GetIsError())
	assert.Contains(t, out.GetContent(), "evil.example.com")
	assert.Empty(t, rec.paths(), "nothing reached the server")
	for _, text := range []string{outputText(t, out), logs, fmt.Sprint(in)} {
		assert.NotContains(t, text, stagingKey)
	}
}

// Go copies a request's headers onto a redirect without Apply running again, so
// the runner asks the credential about every hop: a Location off the granted
// list is never requested.
func TestPinnedSecretStepRefusesARedirectOffTheGrantedHosts(t *testing.T) {
	for name, loc := range map[string]string{
		"another host":          "https://evil.example.com/target",
		"a listed host's port":  "https://api.example.com:8443/target",
		"https downgraded":      "http://api.example.com/target",
		"a look-alike":          "https://api.example.com.evil.test/target",
		"an unlisted subdomain": "https://x.api.example.com/target",
	} {
		t.Run(name, func(t *testing.T) {
			rec := &seen{}
			srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				if r.URL.Path == "/redirect" {
					w.Header().Set("Location", loc)
					w.WriteHeader(http.StatusFound)
				}
			}))
			a := hostActivity(srv, pinnedResolver("api.example.com"))
			node := httpAction(t, map[string]any{"url": "https://api.example.com/redirect", "headers": authHeader()})
			out, _, logs := runSecretAction(t, a, node)
			require.True(t, out.GetIsError())
			assert.Contains(t, out.GetContent(), "redirect refused")
			assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths(), "the target was never requested")
			assert.NotContains(t, outputText(t, out)+logs, stagingKey)
		})
	}
}

// A redirect from one granted host to another is followed: the list, not the
// host the call started at, decides. The key rides in X-Api-Key, which Go
// copies onto the redirect (it drops Authorization across domains itself).
func TestPinnedSecretStepFollowsARedirectBetweenGrantedHosts(t *testing.T) {
	rec := &seen{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", "https://eu.example.com/target")
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	a := hostActivity(srv, pinnedResolver("api.example.com", "eu.example.com"))
	node := httpAction(t, map[string]any{"url": "https://api.example.com/redirect", "headers": map[string]any{"X-Api-Key": stepsecrets.Marker("TRADER_KEY")}})
	out, _, _ := runSecretAction(t, a, node)
	require.False(t, out.GetIsError(), out.GetContent())
	assert.Equal(t, []string{"api.example.com/redirect", "eu.example.com/target"}, rec.paths())
	assert.Equal(t, []string{stagingKey, stagingKey}, rec.keys)
}

// With no allowed_hosts today's behaviour is kept: the call is held to the host
// it started at, so a redirect to another host is refused and any start host is
// sent to.
func TestUnpinnedSecretStepKeepsTodaysStartHostPin(t *testing.T) {
	rec := &seen{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", "https://eu.example.com/target")
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	a := hostActivity(srv, traderResolver())
	node := httpAction(t, map[string]any{"url": "https://api.example.com/redirect", "headers": authHeader()})
	out, _, _ := runSecretAction(t, a, node)
	require.True(t, out.GetIsError())
	assert.Contains(t, out.GetContent(), "a credential is never sent to a second host")
	assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())

	out, _, _ = runSecretAction(t, a, httpAction(t, map[string]any{"url": "https://other.example.com/v1", "headers": authHeader()}))
	require.False(t, out.GetIsError(), out.GetContent())
}

const paginatedList = `
id: web
version: 1
display_name: Web
connection: { allow_any_public_host: true, auth_optional: true, auth: [{ api_key: {} }] }
actions:
  - id: list
    placement: server
    mutates: false
    params: { type: object, properties: { url: { type: string } } }
    request:
      method: GET
      url: "{{ params.url }}"
      pagination: { style: next_url, next_url: "response.next" }
    output: { select: "response.items" }
`

// A pagination link is judged like a redirect: onto the granted list it is
// followed, off it it is refused and never requested.
func TestPinnedSecretStepJudgesEveryPaginationLink(t *testing.T) {
	run := func(t *testing.T, next string, hosts ...string) (*httpaction.Result, *seen, error) {
		t.Helper()
		rec := &seen{}
		hit := 0
		srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.add(r)
			hit++
			link := ""
			if hit == 1 {
				link = next
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[` + fmt.Sprint(hit) + `],"next":"` + link + `"}`))
		}))
		m, err := manifest.Parse([]byte(paginatedList), manifest.TrustCurated)
		require.NoError(t, err)
		runner := httpaction.NewRunner(netguardtest.Guard()).WithTransport(toServer(srv))
		res, err := runner.RunAuthenticated(context.Background(), m, m.GetActions()[0],
			map[string]any{"url": "https://api.example.com/list"}, nil,
			httpaction.CallSite{RunID: "run", StepCredential: credFor(t, hosts...)})
		return res, rec, err
	}

	t.Run("a granted host is followed", func(t *testing.T) {
		res, rec, err := run(t, "https://eu.example.com/list?page=2", "api.example.com", "eu.example.com")
		require.NoError(t, err)
		assert.Equal(t, []string{"api.example.com/list", "eu.example.com/list"}, rec.paths())
		assert.Equal(t, []any{1.0, 2.0}, res.Data["items"])
		assert.Equal(t, []string{"Bearer " + hostKey, "Bearer " + hostKey}, rec.keys)
	})
	for name, next := range map[string]string{
		"another host": "https://evil.example.com/list?page=2",
		"another port": "https://api.example.com:8443/list?page=2",
		"http":         "http://api.example.com/list?page=2",
	} {
		t.Run(name+" is refused", func(t *testing.T) {
			_, rec, err := run(t, next, "api.example.com", "eu.example.com")
			require.ErrorContains(t, err, "pagination link refused")
			assert.Equal(t, []string{"api.example.com/list"}, rec.paths(), "the link was never requested")
		})
	}
	t.Run("no hosts keeps the start host pin", func(t *testing.T) {
		_, rec, err := run(t, "https://eu.example.com/list?page=2")
		require.ErrorContains(t, err, "pagination link refused")
		assert.Equal(t, []string{"api.example.com/list"}, rec.paths())
	})
}

// The host a step tells the controller is the one its URL names, before any
// request exists; a step whose target is not known yet names none.
func TestStepTargetHost(t *testing.T) {
	m := catalog.MustBuiltin()
	web, err := m.Resolve("http/request@1")
	require.NoError(t, err)
	for _, tc := range []struct{ url, want string }{
		{"https://API.example.com:8443/v1?x=1", "API.example.com"},
		{"https://127.0.0.1:9/x", "127.0.0.1"},
		{"://bad", ""},
		{"", ""},
	} {
		assert.Equal(t, tc.want, stepTargetHost(web.Manifest, map[string]any{"url": tc.url}), tc.url)
	}
}

// A pin the worker is handed must be one it can hold a request to. An empty
// list, or one that changes when normalized, fails the step before anything is
// sent, and is never read as "no pin"; an absent list is the unpinned case.
func TestSecretHeaderCredentialRefusesAPinItCannotHold(t *testing.T) {
	for name, hosts := range map[string][]string{
		"present but empty": {},
		"upper case":        {"API.example.com"},
		"trailing dot":      {"api.example.com."},
		"a port":            {"api.example.com:443"},
		"an IP address":     {"203.0.113.9"},
		"unsorted":          {"b.example.com", "a.example.com"},
		"duplicated":        {"a.example.com", "a.example.com"},
		"a wildcard":        {"*.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := newSecretHeaderCredential(slotsFor(), map[string]stepsecrets.Secret{"TRADER_KEY": {Value: hostKey, AllowedHosts: hosts}})
			require.ErrorContains(t, err, "not a usable list")
			assert.Nil(t, c)
			assert.NotContains(t, err.Error(), hostKey)
		})
	}
	c, err := newSecretHeaderCredential(slotsFor(), map[string]stepsecrets.Secret{"TRADER_KEY": {Value: hostKey}})
	require.NoError(t, err)
	assert.False(t, c.HostListBound(), "no list is the unpinned case")
}

// pinnedConnection is a saved connection pinned to a host list, as a
// host-pinned API key is: a credential with its own host policy, held to its
// list on Apply and on every hop. It is also the CredentialSource that hands
// itself to the step.
type pinnedConnection struct {
	staticCred
	list []string
}

func (c pinnedConnection) Apply(r *http.Request) error {
	if !hostlist.MatchesRequest(c.list, r) {
		return fmt.Errorf("the connection is not sent to %q", r.URL.Hostname())
	}
	return c.staticCred.Apply(r)
}

func (c pinnedConnection) AllowsURL(u *url.URL) error {
	if !hostlist.Matches(c.list, u) {
		return fmt.Errorf("the connection is not sent to %q", u.Hostname())
	}
	return nil
}

func (c pinnedConnection) HostListBound() bool { return true }

func (c pinnedConnection) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return c, nil
}

// A generic HTTP step with both a pinned connection and a pinned secret header
// is held to both: the request goes only where both lists allow, a request or
// redirect to a host only one of them lists is refused, and with an unpinned
// connection the call keeps its start-host pin. Neither list widens the other.
func TestConnectionAndPinnedSecretHeaderAreBothHeldToTheirHosts(t *testing.T) {
	run := func(t *testing.T, conn httpaction.CredentialSource, secretHosts []string, target, redirectTo string) (failure string, rec *seen) {
		t.Helper()
		rec = &seen{}
		srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.add(r)
			if redirectTo != "" && r.URL.Path == "/redirect" {
				w.Header().Set("Location", redirectTo)
				w.WriteHeader(http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		runner := httpaction.NewRunner(netguardtest.Guard()).WithTransport(toServer(srv))
		a := NewActionActivityWith(catalog.MustBuiltin(), runner, conn).WithSecretResolver(pinnedResolver(secretHosts...))
		out, _, _ := runSecretAction(t, a, httpAction(t, map[string]any{
			"url": target, "connection": "conn", "headers": map[string]any{"X-Trader-Auth": stepsecrets.Marker("TRADER_KEY")},
		}))
		if out.GetIsError() {
			failure = out.GetContent()
			assert.NotContains(t, outputText(t, out), stagingKey)
			assert.NotContains(t, failure, "conn-secret-7")
		}
		return failure, rec
	}
	base := staticCred{id: "conn", secret: "conn-secret-7"}
	pinned := pinnedConnection{base, []string{"api.example.com", "eu.example.com"}}

	t.Run("a host both allow is sent to, with both credentials", func(t *testing.T) {
		failure, rec := run(t, pinned, []string{"api.example.com", "us.example.com"}, "https://api.example.com/v1", "")
		require.Empty(t, failure)
		assert.Equal(t, []string{"api.example.com/v1"}, rec.paths())
		assert.Equal(t, []string{"conn-secret-7" + stagingKey}, rec.keys, "the connection's X-Key and the step's X-Trader-Auth both arrived")
	})
	t.Run("a host only the connection allows is refused", func(t *testing.T) {
		failure, rec := run(t, pinned, []string{"api.example.com"}, "https://eu.example.com/v1", "")
		assert.Contains(t, failure, "eu.example.com")
		assert.Empty(t, rec.paths())
	})
	t.Run("a host only the secret allows is refused", func(t *testing.T) {
		failure, rec := run(t, pinned, []string{"api.example.com", "us.example.com"}, "https://us.example.com/v1", "")
		assert.Contains(t, failure, "us.example.com")
		assert.Empty(t, rec.paths())
	})
	t.Run("a redirect to a host only one of them allows is not followed", func(t *testing.T) {
		failure, rec := run(t, pinned, []string{"api.example.com", "us.example.com"}, "https://api.example.com/redirect", "https://eu.example.com/target")
		assert.Contains(t, failure, "redirect refused")
		assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())
	})
	t.Run("a redirect between hosts both allow still stops at the start host", func(t *testing.T) {
		// A connection and a step credential stacked keep the start-host pin on
		// top of both lists: the lists never widen where the call may go.
		failure, rec := run(t, pinned, []string{"api.example.com", "eu.example.com"}, "https://api.example.com/redirect", "https://eu.example.com/target")
		assert.Contains(t, failure, "a credential is never sent to a second host")
		assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())
	})
	t.Run("with an unpinned connection the start-host pin is kept", func(t *testing.T) {
		failure, rec := run(t, base, []string{"api.example.com", "eu.example.com"}, "https://api.example.com/redirect", "https://eu.example.com/target")
		assert.Contains(t, failure, "a credential is never sent to a second host")
		assert.Equal(t, []string{"api.example.com/redirect"}, rec.paths())

		failure, rec = run(t, base, []string{"api.example.com"}, "https://api.example.com/v1", "")
		require.Empty(t, failure)
		assert.Equal(t, []string{"api.example.com/v1"}, rec.paths())
	})
}
