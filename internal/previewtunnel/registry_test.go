// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/yamux"
	"github.com/nats-io/nats-server/v2/server"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/daemonquery"
	"github.com/reliant-labs/reliant/internal/previewtunnel/previewtunneltest"
)

// gateway is a Registry served the way the tunnel listener serves it, with
// its metrics on a reader the test collects, verifying grants signed by key.
type gateway struct {
	r      *Registry
	url    string
	reader *sdkmetric.ManualReader
	key    *previewtunneltest.Key
}

// grantConfig verifies grants signed by keys, with the test issuer and
// audience.
func grantConfig(keys ...*previewtunneltest.Key) GrantConfig {
	return GrantConfig{Keys: previewtunneltest.KeySet(keys...), Issuer: previewtunneltest.Issuer, Audience: previewtunneltest.Audience}
}

func newGateway(t *testing.T, cfg Config, nc *nats.Conn) *gateway {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	cfg.MeterProvider = sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	key := previewtunneltest.NewKey(t, "key-1")
	if cfg.Grants.Keys == "" {
		cfg.Grants = grantConfig(key)
	}
	r, err := NewRegistry(cfg, nc)
	require.NoError(t, err)
	srv := httptest.NewServer(r)
	t.Cleanup(func() {
		srv.Close()
		_ = r.Close(context.Background())
	})
	return &gateway{r: r, url: srv.URL, reader: reader, key: key}
}

// grant is a valid grant for daemonID and the port path starts with.
func (g *gateway) grant(t *testing.T, daemonID, path string) string {
	t.Helper()
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	port, err := strconv.Atoi(seg)
	require.NoError(t, err)
	return g.key.Grant(t, daemonID, port)
}

// machine is a daemon's end of a tunnel: a yamux server serving h, as the
// daemon serves its preview forwarder.
type machine struct {
	tunnel *Tunnel
	goAway <-chan struct{}
}

func (g *gateway) attach(t *testing.T, daemonID string, h http.Handler) *machine {
	t.Helper()
	gwSide, machineSide := net.Pipe()
	watched, goAway := WatchGoAway(machineSide)
	session, err := yamux.Server(watched, YamuxConfig())
	require.NoError(t, err)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(session) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = session.Close()
	})
	tunnel, err := g.r.Attach(daemonID, "user-1", gwSide)
	require.NoError(t, err)
	return &machine{tunnel: tunnel, goAway: goAway}
}

func (g *gateway) request(t *testing.T, method, path, daemonID, authz string, body io.Reader) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, g.url+path, body)
	require.NoError(t, err)
	if daemonID != "" {
		req.Header.Set(HeaderDaemon, daemonID)
	}
	if authz != "" {
		req.Header.Set(HeaderAuthorization, authz)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// sum is the counter's total across the points matching attrs.
func (g *gateway) sum(t *testing.T, name string, attrs ...attribute.KeyValue) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, g.reader.Collect(context.Background(), &rm))
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			s, ok := m.Data.(metricdata.Sum[int64])
			require.True(t, ok, "%s is an int64 sum", name)
			for _, dp := range s.DataPoints {
				match := true
				for _, a := range attrs {
					if v, ok := dp.Attributes.Value(a.Key); !ok || v != a.Value {
						match = false
					}
				}
				if match {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestForwardsTheRequestAsTheMachineShouldSeeIt(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	seen := make(chan *http.Request, 1)
	g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		seen <- r
		w.Header().Set(HeaderError, ErrorNoTunnel) // a user's server cannot fake the gateway's refusal
		_, _ = w.Write([]byte("hello from the machine"))
	}))

	req, err := http.NewRequest(http.MethodPost, g.url+"/5173/src/main.tsx?x=1", strings.NewReader("payload"))
	require.NoError(t, err)
	req.Header.Set(HeaderDaemon, "d-1")
	req.Header.Set(HeaderAuthorization, g.grant(t, "d-1", "/5173/"))
	req.Header.Set("Authorization", "Bearer the-users-own")
	req.Header.Set("X-Forwarded-Host", "5173-d-1.workspaces.example")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "hello from the machine", string(got))
	require.Empty(t, resp.Header.Get(HeaderError))

	r := testkit.Receive(t, "the forwarded request", (<-chan *http.Request)(seen))
	require.Equal(t, "/5173/src/main.tsx", r.URL.Path, "the path goes on as it came: the daemon reads the port off it")
	require.Equal(t, "x=1", r.URL.RawQuery)
	require.Empty(t, r.Header.Get(HeaderDaemon), "the tunnel headers stop at the gateway")
	require.Empty(t, r.Header.Get(HeaderAuthorization))
	require.Equal(t, "Bearer the-users-own", r.Header.Get("Authorization"), "the user's own Authorization is theirs")
	require.Equal(t, "5173-d-1.workspaces.example", r.Header.Get("X-Forwarded-Host"))
	body, _ := io.ReadAll(r.Body)
	require.Equal(t, "payload", string(body))

	require.EqualValues(t, 1, g.sum(t, RequestsMetric))
	require.Positive(t, g.sum(t, BytesMetric, attribute.String("direction", "to_machine")))
	require.Positive(t, g.sum(t, BytesMetric, attribute.String("direction", "from_machine")))
	require.EqualValues(t, 1, g.sum(t, OpenMetric))
}

func TestNoTunnelIsAnsweredSoTheProxyResolvesAgain(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	resp := g.request(t, http.MethodGet, "/3000/", "d-missing", g.grant(t, "d-missing", "/3000/"), nil)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	require.Equal(t, ErrorNoTunnel, resp.Header.Get(HeaderError))

	resp = g.request(t, http.MethodGet, "/3000/", "", g.grant(t, "d-1", "/3000/"), nil)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.EqualValues(t, 1, g.sum(t, RefusalsMetric, attribute.String("reason", "no_tunnel")))
}

// A machine that went quiet may already hold a tunnel on another replica, so
// this one stops taking its requests before the keepalive gives up on it.
func TestASilentTunnelTakesNoRequests(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	m := g.attach(t, "d1", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	// Silent first: nothing crosses an idle tunnel before its first
	// keepalive, so no late frame can count as hearing from the machine.
	m.tunnel.heard.at.Store(time.Now().Add(-silentAfter).UnixNano())
	resp := g.request(t, http.MethodGet, "/5173/", "d1", g.grant(t, "d1", "/5173/"), nil)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	require.Equal(t, ErrorNoTunnel, resp.Header.Get(HeaderError))

	m.tunnel.heard.at.Store(time.Now().UnixNano())
	require.Equal(t, http.StatusOK, g.request(t, http.MethodGet, "/5173/", "d1", g.grant(t, "d1", "/5173/"), nil).StatusCode)
}

// The tunnel's own end cancels a request waiting for bandwidth. The client is
// still there, and must hear that it failed, not an empty 200.
func TestATunnelClosingMidRequestIsAnError(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	m := g.attach(t, "d1", http.NotFoundHandler())

	rec := httptest.NewRecorder()
	m.tunnel.proxyError(rec, httptest.NewRequest(http.MethodPost, "/5173/", nil), context.Canceled)
	require.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestConnectionCapRefusesWithLimit(t *testing.T) {
	g := newGateway(t, Config{MaxConnections: 1}, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte("done"))
	}))

	first := make(chan int, 1)
	authz := g.grant(t, "d-1", "/3000/")
	go func() {
		req, _ := http.NewRequest(http.MethodGet, g.url+"/3000/slow", nil)
		req.Header.Set(HeaderDaemon, "d-1")
		req.Header.Set(HeaderAuthorization, authz)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			first <- 0
			return
		}
		_ = resp.Body.Close()
		first <- resp.StatusCode
	}()
	testkit.Receive(t, "the first request reaching the machine", (<-chan struct{})(entered))

	resp := g.request(t, http.MethodGet, "/3000/other", "d-1", g.grant(t, "d-1", "/3000/other"), nil)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	require.Equal(t, ErrorLimit, resp.Header.Get(HeaderError))
	require.EqualValues(t, 1, g.sum(t, RefusalsMetric, attribute.String("reason", "limit")))

	close(release)
	require.Equal(t, http.StatusOK, testkit.Receive(t, "the first request's answer", (<-chan int)(first)))
}

// A draining tunnel stops taking requests and lookups at once, tells the
// daemon to move (yamux GoAway), finishes what is in flight, then ends.
func TestDrainFinishesInFlightThenEnds(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	m := g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte("finished"))
	}))

	first := make(chan string, 1)
	authz := g.grant(t, "d-1", "/3000/")
	go func() {
		req, _ := http.NewRequest(http.MethodGet, g.url+"/3000/slow", nil)
		req.Header.Set(HeaderDaemon, "d-1")
		req.Header.Set(HeaderAuthorization, authz)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			first <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		first <- string(b)
	}()
	testkit.Receive(t, "the in-flight request reaching the machine", (<-chan struct{})(entered))

	m.tunnel.Drain()
	testkit.Receive(t, "the daemon seeing GoAway", m.goAway)
	require.True(t, g.r.Draining())

	resp := g.request(t, http.MethodGet, "/3000/new", "d-1", g.grant(t, "d-1", "/3000/new"), nil)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "a draining tunnel takes no new request")
	require.Equal(t, ErrorNoTunnel, resp.Header.Get(HeaderError))
	select {
	case <-m.tunnel.Done():
		t.Fatal("the tunnel ended with a request still in flight")
	default:
	}

	close(release)
	require.Equal(t, "finished", testkit.Receive(t, "the in-flight request's answer", (<-chan string)(first)))
	testkit.Receive(t, "the drained tunnel ending", m.tunnel.Done())
	require.ErrorIs(t, m.tunnel.Err(), errDraining)

	gwSide, _ := net.Pipe()
	_, err := g.r.Attach("d-2", "user-1", gwSide)
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "a draining replica takes no new tunnel")
}

func TestNewerTunnelReplacesTheOlder(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	older := g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("older")) }))
	g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("newer")) }))

	testkit.Receive(t, "the older tunnel ending", older.tunnel.Done())
	require.ErrorIs(t, older.tunnel.Err(), errReplaced)
	resp := g.request(t, http.MethodGet, "/3000/", "d-1", g.grant(t, "d-1", "/3000/"), nil)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, "newer", string(body))
}

// Revocation ends every tunnel the replica holds for the machine, a
// draining one included, with Unauthenticated.
func TestDisconnectEndsDrainingTunnelsToo(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	m := g.attach(t, "d-1", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	authz := g.grant(t, "d-1", "/3000/")
	go func() {
		req, _ := http.NewRequest(http.MethodGet, g.url+"/3000/held", nil)
		req.Header.Set(HeaderDaemon, "d-1")
		req.Header.Set(HeaderAuthorization, authz)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	testkit.Receive(t, "the held request", (<-chan struct{})(entered))
	m.tunnel.Drain()

	require.False(t, g.r.Disconnect("d-other", "revoked"))
	require.True(t, g.r.Disconnect("d-1", "credential revoked"))
	testkit.Receive(t, "the revoked tunnel ending", m.tunnel.Done())
	require.Equal(t, connect.CodeUnauthenticated, svcerr.Code(m.tunnel.Err()))
	require.Contains(t, m.tunnel.Err().Error(), "credential revoked")
}

// The replica holding the tunnel answers its lookup with its endpoint, and
// stops answering the moment the tunnel drains.
func TestLookupIsAnsweredWhileTheTunnelTakesRequests(t *testing.T) {
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	gwConn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(gwConn.Close)
	proxyConn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(proxyConn.Close)

	g := newGateway(t, Config{Endpoint: "10.0.0.7:9192"}, gwConn)
	subject := daemonquery.SubjectPreviewTunnel("d-1")
	_, err = proxyConn.Request(subject, nil, 100*time.Millisecond)
	require.Error(t, err, "no tunnel, no answer")

	m := g.attach(t, "d-1", http.NotFoundHandler())
	var answer daemonquery.PreviewTunnelEndpoint
	testkit.Eventually(t, "the lookup answered", func() bool {
		msg, err := proxyConn.Request(subject, nil, 200*time.Millisecond)
		if err != nil {
			return false
		}
		answer, err = daemonquery.ParsePreviewTunnelEndpoint(msg.Data)
		return err == nil
	})
	require.Equal(t, "10.0.0.7:9192", answer.Endpoint)

	m.tunnel.Drain()
	_, err = proxyConn.Request(subject, nil, 200*time.Millisecond)
	require.Error(t, err, "a draining tunnel answers no lookup")
}

// The broker's grant for the lookup ships with control-plane, so a gateway may
// be up before it. A machine that connected meanwhile is found once it lands,
// without reconnecting.
func TestLookupIsAnsweredOnceTheBrokerAllowsIt(t *testing.T) {
	options := func(port int, allowed ...string) *server.Options {
		opts := natstest.DefaultTestOptions
		opts.Port = port
		opts.Users = []*server.User{
			{Username: "gateway", Password: "pw", Permissions: &server.Permissions{
				Subscribe: &server.SubjectPermission{Allow: append([]string{"_INBOX.>"}, allowed...)},
			}},
			{Username: "proxy", Password: "pw"},
		}
		return &opts
	}
	srv := natstest.RunServer(options(-1))
	t.Cleanup(srv.Shutdown)
	connect := func(user string) *nats.Conn {
		nc, err := nats.Connect(srv.ClientURL(), nats.UserInfo(user, "pw"))
		require.NoError(t, err)
		t.Cleanup(nc.Close)
		return nc
	}
	proxyConn := connect("proxy")

	g := newGateway(t, Config{Endpoint: "10.0.0.7:9192"}, connect("gateway"))
	g.attach(t, "d-1", http.NotFoundHandler())
	testkit.Eventually(t, "the broker refusing the lookup", func() bool { return !g.r.lookups.Active() })

	require.NoError(t, srv.ReloadOptions(options(srv.Addr().(*net.TCPAddr).Port, daemonquery.SubjectPreviewTunnelAll)))
	testkit.Eventually(t, "the lookup answered", func() bool {
		msg, err := proxyConn.Request(daemonquery.SubjectPreviewTunnel("d-1"), nil, 200*time.Millisecond)
		return err == nil && strings.Contains(string(msg.Data), "10.0.0.7:9192")
	})
}

// Past the bandwidth cap a transfer is slowed, never refused.
func TestBandwidthCapSlowsTheTransfer(t *testing.T) {
	const rate = 256 << 10
	g := newGateway(t, Config{MaxBytesPerSecond: rate}, nil)
	payload := bytes.Repeat([]byte("x"), 192<<10)
	g.attach(t, "d-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) }))

	start := time.Now()
	resp := g.request(t, http.MethodGet, "/3000/big", "d-1", g.grant(t, "d-1", "/3000/big"), nil)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, payload, got)
	// The bucket starts full (its burst, 64 KiB); the rest waits at 256 KiB/s.
	require.GreaterOrEqual(t, time.Since(start), 400*time.Millisecond)
}

func TestEndpointPrefersTheHostsOwnIPv4(t *testing.T) {
	cidr := func(s string) net.Addr {
		ip, n, err := net.ParseCIDR(s)
		require.NoError(t, err)
		n.IP = ip
		return n
	}
	advertised, err := ResolveEndpoint("gw.internal:1", 9192)
	require.NoError(t, err)
	require.Equal(t, "gw.internal:1", advertised, "an advertised address is used verbatim")
	require.Equal(t, "10.1.2.3:9192", endpointFrom([]net.Addr{cidr("127.0.0.1/8"), cidr("fd00::5/64"), cidr("10.1.2.3/24")}, 9192))
	require.Equal(t, "[fd00::5]:9192", endpointFrom([]net.Addr{cidr("127.0.0.1/8"), cidr("fe80::1/64"), cidr("fd00::5/64")}, 9192))
	require.Empty(t, endpointFrom([]net.Addr{cidr("127.0.0.1/8")}, 9192))

	for _, bad := range []string{"k3d-control-plane-v2-server-0", "10.0.0.1", ":9192", "gw:"} {
		_, err := ResolveEndpoint(bad, 9192)
		require.Error(t, err, "%q has no complete host:port: a boot error", bad)
	}
}

// The lookup reply's endpoint is the advertised address verbatim (a name,
// with a port other than the listener's), or, unset, this host's own
// non-loopback IP and the listener's port.
func TestLookupReplyNamesTheEndpoint(t *testing.T) {
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	proxyConn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(proxyConn.Close)

	ownIP := endpointFrom(mustInterfaceAddrs(t), DefaultPort)
	for name, tc := range map[string]struct{ advertise, want string }{
		"advertised, verbatim": {"k3d-control-plane-v2-server-0:30192", "k3d-control-plane-v2-server-0:30192"},
		"unset: own IP":        {"", ownIP},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.want == "" {
				t.Skip("this host has no non-loopback address")
			}
			endpoint, err := ResolveEndpoint(tc.advertise, DefaultPort)
			require.NoError(t, err)
			gwConn, err := nats.Connect(srv.ClientURL())
			require.NoError(t, err)
			t.Cleanup(gwConn.Close)
			g := newGateway(t, Config{Endpoint: endpoint}, gwConn)
			daemonID := "d-" + strings.ReplaceAll(name, " ", "-")
			daemonID = strings.NewReplacer(",", "", ":", "").Replace(daemonID)
			g.attach(t, daemonID, http.NotFoundHandler())

			var got string
			testkit.Eventually(t, "the lookup answered", func() bool {
				msg, err := proxyConn.Request(daemonquery.SubjectPreviewTunnel(daemonID), nil, 200*time.Millisecond)
				if err != nil {
					return false
				}
				var e daemonquery.PreviewTunnelEndpoint
				e, err = daemonquery.ParsePreviewTunnelEndpoint(msg.Data)
				got = e.Endpoint
				return err == nil
			})
			require.Equal(t, tc.want, got)
			if tc.advertise == "" {
				host, port, err := net.SplitHostPort(got)
				require.NoError(t, err)
				require.Equal(t, "9192", port)
				require.False(t, net.ParseIP(host).IsLoopback())
			}
		})
	}
}

func mustInterfaceAddrs(t *testing.T) []net.Addr {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	require.NoError(t, err)
	return addrs
}

// The GoAway watcher follows yamux's framing: a data frame's body is
// skipped, so bytes inside it that look like a GoAway header are not one,
// and headers split across reads are reassembled.
func TestGoAwayWatcherFollowsTheFraming(t *testing.T) {
	header := func(typ byte, length uint32) []byte {
		h := make([]byte, yamuxHeaderSize)
		h[1] = typ
		binary.BigEndian.PutUint32(h[8:], length)
		return h
	}
	fakeGoAway := header(yamuxTypeGoAway, 0)
	stream := append(header(yamuxTypeData, uint32(len(fakeGoAway))), fakeGoAway...)
	stream = append(stream, header(1, 4096)...) // a window update: no body
	w := &goAwayWatcher{goAway: make(chan struct{})}
	for _, b := range stream {
		w.observe([]byte{b})
	}
	select {
	case <-w.goAway:
		t.Fatal("bytes inside a data frame were read as a GoAway")
	default:
	}
	real := header(yamuxTypeGoAway, 0)
	w.observe(real[:5])
	w.observe(real[5:])
	select {
	case <-w.goAway:
	default:
		t.Fatal("a GoAway split across reads was missed")
	}
}

// No request trailer reaches the machine, whether the client sends it after
// the body or the request arrives with it filled in; response trailers come
// back as the machine sent them.
func TestRequestTrailersStopAtTheGateway(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	seen := make(chan http.Header, 2)
	g.attach(t, "m-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		seen <- r.Trailer.Clone()
		w.Header().Set("Trailer", "X-Machine-Trailer")
		_, _ = w.Write([]byte("ok"))
		w.Header().Set("X-Machine-Trailer", "from-the-machine")
	}))
	grant := g.key.Grant(t, "m-1", 5173)

	conn, err := net.Dial("tcp", strings.TrimPrefix(g.url, "http://"))
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte("POST /5173/ HTTP/1.1\r\nHost: gateway\r\n" +
		HeaderDaemon + ": m-1\r\n" + HeaderAuthorization + ": " + grant + "\r\n" +
		"Transfer-Encoding: chunked\r\nTrailer: " + HeaderAuthorization + ", " + HeaderDaemon + ", X-Client-Trailer\r\n" +
		"Connection: close\r\n\r\n" +
		"1\r\nx\r\n0\r\n" +
		HeaderAuthorization + ": " + grant + "\r\n" + HeaderDaemon + ": m-2\r\nX-Client-Trailer: from-the-client\r\n\r\n"))
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.Equal(t, "from-the-machine", resp.Trailer.Get("X-Machine-Trailer"), "response trailers go back")
	require.Empty(t, testkit.Receive(t, "the trailers the machine saw", (<-chan http.Header)(seen)))

	req := httptest.NewRequest(http.MethodPost, "/5173/", strings.NewReader("x"))
	req.ContentLength = -1
	req.Header.Set(HeaderDaemon, "m-1")
	req.Header.Set(HeaderAuthorization, grant)
	req.Trailer = http.Header{HeaderAuthorization: {grant}, HeaderDaemon: {"m-2"}, "X-Client-Trailer": {"filled-in"}}
	rec := httptest.NewRecorder()
	g.r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Empty(t, testkit.Receive(t, "the trailers the machine saw", (<-chan http.Header)(seen)))
}
