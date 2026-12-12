// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
)

// countingAuth is a serverclient.Authorizer that counts how often the
// resolved credential was asked, in front of the real Resolved.
type countingAuth struct {
	r     *connections.Resolved
	calls atomic.Int32
}

func (c *countingAuth) Apply(req *http.Request) error {
	c.calls.Add(1)
	return c.r.Apply(req)
}

// serverTransport delivers every request to the fake server whatever host
// its URL names, with the Host header the fake expects. It sits BELOW the
// authorizing transport, so Resolved.Apply still judges the URL as written.
type serverTransport struct {
	base http.RoundTripper
	addr string
}

func (s serverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Host = s.addr
	return s.base.RoundTrip(r)
}

func redirectedTransport(t *testing.T, srv *mcptest.Server) http.RoundTripper {
	t.Helper()
	addr := strings.TrimPrefix(srv.URL, "https://")
	addr, _, _ = strings.Cut(addr, "/")
	base := srv.Client().Transport.(*http.Transport).Clone()
	var d net.Dialer
	base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}
	base.TLSClientConfig.InsecureSkipVerify = true // the fake's certificate is for 127.0.0.1; the URL names another host
	return serverTransport{base: base, addr: addr}
}

// Every round-trip of an MCP session goes through Resolved.Apply, so a
// pinned connection's list holds for each of them: a listed endpoint is
// served and every request that reached it was judged; an unlisted one is
// refused on the first request, and nothing reaches the server.
func TestMCPTransport_AppliesTheHostListOnEveryRoundTrip(t *testing.T) {
	e := pinnedEnv(t)
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "ping"})
	transport := redirectedTransport(t, srv)
	call := func(resolved *connections.Resolved, endpointURL string) (*countingAuth, error) {
		auth := &countingAuth{r: resolved}
		_, err := serverclient.New(transport).Call(context.Background(),
			serverclient.Endpoint{URL: endpointURL, Timeout: 10 * time.Second}, auth, serverclient.CallRequest{Tool: "ping"})
		return auth, err
	}

	listed, err := e.createPinned("alice", "listed", "example.com")
	require.NoError(t, err)
	got, err := e.resolvePinned("alice", listed.ID)
	require.NoError(t, err)

	auth, err := call(got, "https://example.com/mcp")
	require.NoError(t, err, "a listed endpoint is served")
	reqs := srv.Requests()
	require.GreaterOrEqual(t, len(reqs), 2, "a session is several round-trips")
	assert.EqualValues(t, len(reqs), auth.calls.Load(), "Apply ran once per round-trip")
	for _, r := range reqs {
		assert.Equal(t, "Bearer "+secretCanary, r.Authorization, r.Method)
	}

	other, err := e.createPinned("alice", "other", "api.example.net")
	require.NoError(t, err)
	gotOther, err := e.resolvePinned("alice", other.ID)
	require.NoError(t, err)
	before := len(srv.Requests())
	auth, err = call(gotOther, "https://example.com/mcp")
	require.Error(t, err, "an endpoint outside the list is refused")
	assert.GreaterOrEqual(t, auth.calls.Load(), int32(1))
	assert.Equal(t, before, len(srv.Requests()), "nothing reached the server")
	assert.NotContains(t, err.Error(), secretCanary)
}
