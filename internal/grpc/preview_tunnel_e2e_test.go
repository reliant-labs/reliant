// Copyright (c) 2026 Reliant Labs
package grpc

// Preview links for a self-hosted machine, end to end over the real gateway
// pieces (docs/design/byo-preview-tunnel.md in control-plane, Acceptance):
//
//	test (workspace-proxy) ── HTTP ──► previewtunnel.Listener ─ Registry ─┐
//	                       ── NATS lookup (daemon.v1.query.<id>.preview-tunnel)
//	ToolsDaemonService.ConnectPreviewTunnel ◄── NewDaemonListener (h2c, rlat_ auth)
//	        ▲ yamux over the stream
//	daemonruntime.PreviewTunnel ──► PreviewForwarder ──► a loopback-only server
//
// Each replica is a real daemon listener, tunnel listener and registry; the
// replicas share the database, the token authority and NATS, as a gateway
// deployment's do.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/gorilla/websocket"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonquery"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/handlers/tools_daemon"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
	"github.com/reliant-labs/reliant/internal/previewtunnel/previewtunneltest"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/servergateway"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// tunnelKey signs the preview grants every replica here verifies.
var (
	tunnelKeyOnce sync.Once
	tunnelKey     *previewtunneltest.Key
)

func grantKey(t *testing.T) *previewtunneltest.Key {
	tunnelKeyOnce.Do(func() { tunnelKey = previewtunneltest.NewKey(t, "e2e") })
	return tunnelKey
}

// previewGrant is a grant for daemonID and port, as workspace-proxy carries it.
func previewGrant(t *testing.T, daemonID string, port int) string {
	t.Helper()
	return grantKey(t).Grant(t, daemonID, port)
}

// tunnelFleet is what a gateway deployment's replicas share.
type tunnelFleet struct {
	repo      *db.TestDB
	authority *tokenauthority.Memory
	natsURL   string
	proxyNATS *nats.Conn
}

func newTunnelFleet(t *testing.T) *tunnelFleet {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	proxyNATS, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(proxyNATS.Close)
	return &tunnelFleet{repo: repo, authority: tokenauthority.NewMemory(), natsURL: srv.ClientURL(), proxyNATS: proxyNATS}
}

// mint is a daemon credential for userID; bound to a daemon id when
// boundTo is set.
func (f *tunnelFleet) mint(t *testing.T, userID, boundTo string) (bearer, tokenID string) {
	t.Helper()
	req := tokenauthority.MintRequest{UserID: userID, Name: "daemon", Scopes: []fat.Scope{fat.ScopeDaemonConnect}}
	if boundTo != "" {
		req.Resource = &fat.Resource{Kind: fat.ResourceDaemon, ID: boundTo}
	}
	minted, err := f.authority.MintForUser(context.Background(), req)
	require.NoError(t, err)
	return minted.Plaintext, minted.TokenID
}

// tunnelReplica is one gateway replica: the daemon listener, the tools
// daemon service with its tunnel registry, the tunnel listener, and the
// disconnect command subscriber.
type tunnelReplica struct {
	service   *tools_daemon.Service
	registry  *previewtunnel.Registry
	daemon    *DaemonListener
	daemonURL string
	tunnel    *previewtunnel.Listener
	endpoint  string
}

func (f *tunnelFleet) replica(t *testing.T, cfg previewtunnel.Config) *tunnelReplica {
	t.Helper()
	nc, err := nats.Connect(f.natsURL)
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	// The registry answers lookups with the tunnel listener's address,
	// known once it is bound.
	var registry *previewtunnel.Registry
	tunnel := previewtunnel.NewListener("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		registry.ServeHTTP(w, r)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, tunnel.Listen(ctx))
	cfg.Endpoint = tunnel.Addr().String()
	cfg.Grants = previewtunnel.GrantConfig{
		Keys:     previewtunneltest.KeySet(grantKey(t)),
		Issuer:   previewtunneltest.Issuer,
		Audience: previewtunneltest.Audience,
	}
	registry, err = previewtunnel.NewRegistry(cfg, nc)
	require.NoError(t, err)
	ran := make(chan error, 1)
	go func() { ran <- tunnel.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-ran)
		_ = registry.Close(context.Background())
	})

	repo := f.repo
	svc, err := tools_daemon.New(tools_daemon.Deps{Refetch: chatupdates.NewFromORM(repo.ORM(), repo, nil), Logger: slog.Default(), Config: &config.Config{},
		Projects: store.NewProjectExtStore(repo.ORM()), Access: projectaccess.NewFromORM(repo.ORM()), Installs: store.NewProjectDaemonExtStore(repo.ORM()),
		Catalogs: machinecatalog.NewFromORM(repo.ORM(), repo), Attachments: store.NewDaemonAttachmentExtStore(repo.ORM()), LocalModels: store.NewDaemonExtStore(repo.ORM()),
		Repo: rowreads.WithRepo(repo), Checkouts: store.NewProjectDaemonDetachmentExtStore(repo.ORM()), Pools: store.NewMachinePoolExtStore(repo.ORM()),
		MachineStats: tools_daemon.MachineStatsSelection{}, PreviewTunnels: registry})
	require.NoError(t, err)
	t.Cleanup(svc.Close)

	disconnects := servergateway.NewDisconnectCommandSubscriber(svc)
	require.NoError(t, disconnects.Start(nc))
	t.Cleanup(disconnects.Stop)

	daemon := newTestDaemonListener(t, f.authority, svc)
	return &tunnelReplica{service: svc, registry: registry, daemon: daemon, daemonURL: serveDaemonListener(t, daemon), tunnel: tunnel, endpoint: cfg.Endpoint}
}

// fakeDaemon is a daemon's tool session: registered on ConnectDaemon, and
// answering every command the gateway sends it.
type fakeDaemon struct {
	id string
}

func connectFakeDaemon(t *testing.T, gatewayURL, bearer string) *fakeDaemon {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	client := reliantv1connect.NewToolsDaemonServiceClient(priorKnowledgeClient(), gatewayURL, connect.WithGRPC())
	stream := client.ConnectDaemon(ctx)
	stream.RequestHeader().Set("Authorization", "Bearer "+bearer)
	require.NoError(t, stream.Send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_Register{
		Register: &reliantv1.DaemonRegister{Hostname: "laptop", Platform: "linux", DaemonType: "local"},
	}}))
	ack := nextMessage(t, stream, "the registration ack", func(m *reliantv1.ServerMessage) bool { return m.GetRegistrationAck() != nil })
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		for {
			msg, err := stream.Receive()
			if err != nil {
				return
			}
			if cmd := msg.GetDaemonCommand(); cmd != nil {
				_ = stream.Send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_DaemonCommandResponse{
					DaemonCommandResponse: &reliantv1.DaemonCommandResponse{RequestId: cmd.GetRequestId(), CommandType: cmd.GetCommandType(), Success: true},
				}})
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = stream.CloseResponse()
		<-answered
	})
	return &fakeDaemon{id: ack.GetRegistrationAck().GetDaemonId()}
}

// tunnelDaemon runs the daemon's real preview tunnel (daemonruntime) for
// daemonID, dialing whichever replica target names: the load balancer.
type tunnelDaemon struct {
	target atomic.Pointer[string]
}

func (f *tunnelFleet) runTunnel(t *testing.T, bearer, daemonID string, to *tunnelReplica) *tunnelDaemon {
	t.Helper()
	d := &tunnelDaemon{}
	d.dialTo(to)
	httpClient := &http.Client{Transport: tunnelBearerTransport{bearer: bearer, next: &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, _ string, _ *tls.Config) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, *d.target.Load())
		},
	}}}
	tunnel := daemonruntime.NewPreviewTunnel(daemonruntime.PreviewTunnelOptions{
		Client:   daemonruntime.NewPreviewTunnelClient(httpClient, "http://gateway.test"),
		DaemonID: func() string { return daemonID },
		MinDelay: 20 * time.Millisecond,
		MaxDelay: 200 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tunnel.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		testkit.Receive(t, "the daemon's tunnel to stop", (<-chan struct{})(done))
	})
	return d
}

func (d *tunnelDaemon) dialTo(r *tunnelReplica) {
	addr := strings.TrimPrefix(r.daemonURL, "http://")
	d.target.Store(&addr)
}

type tunnelBearerTransport struct {
	bearer string
	next   http.RoundTripper
}

func (b tunnelBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.bearer)
	return b.next.RoundTrip(req)
}

// lookup asks NATS which replica holds daemonID's tunnel, as
// workspace-proxy does; "" when none answers.
func (f *tunnelFleet) lookup(daemonID string) string {
	msg, err := f.proxyNATS.Request(daemonquery.SubjectPreviewTunnel(daemonID), nil, 500*time.Millisecond)
	if err != nil {
		return ""
	}
	e, err := daemonquery.ParsePreviewTunnelEndpoint(msg.Data)
	if err != nil {
		return ""
	}
	return e.Endpoint
}

// awaitTunnel waits until the lookup names want's endpoint.
func (f *tunnelFleet) awaitTunnel(t *testing.T, daemonID string, want *tunnelReplica) {
	t.Helper()
	testkit.Eventually(t, "the tunnel's lookup to name "+want.endpoint, func() bool { return f.lookup(daemonID) == want.endpoint })
}

// forward sends a request as workspace-proxy does, to endpoint.
func forward(t *testing.T, endpoint, method, daemonID string, userPort int, path string, authz bool) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+endpoint+"/"+strconv.Itoa(userPort)+path, nil)
	require.NoError(t, err)
	req.Header.Set(previewtunnel.HeaderDaemon, daemonID)
	if authz {
		req.Header.Set(previewtunnel.HeaderAuthorization, previewGrant(t, daemonID, userPort))
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(b)
}

// loopbackServer is a user's dev server, bound to 127.0.0.1 only.
func loopbackServer(t *testing.T, h http.Handler) int {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// A loopback-only server answers through the tunnel; a request without a
// preview grant never reaches it.
func TestPreviewTunnelReachesALoopbackOnlyServer(t *testing.T) {
	f := newTunnelFleet(t)
	gw := f.replica(t, previewtunnel.Config{})
	bearer, _ := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, gw.daemonURL, bearer)
	f.runTunnel(t, bearer, daemon.id, gw)

	var reached atomic.Int32
	port := loopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		_, _ = fmt.Fprintf(w, "path=%s host=%s", r.URL.RequestURI(), r.Host)
	}))
	f.awaitTunnel(t, daemon.id, gw)

	resp := forward(t, gw.endpoint, http.MethodGet, daemon.id, port, "/src/app.ts?v=1", true)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, fmt.Sprintf("path=/src/app.ts?v=1 host=localhost:%d", port), body(t, resp))

	resp = forward(t, gw.endpoint, http.MethodGet, daemon.id, port, "/", false)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "no grant: refused before anything else")
	require.EqualValues(t, 1, reached.Load(), "the refused request never reached the server")

	// A port nothing listens on is the forwarder's answer, worded for a
	// self-hosted machine.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	unused := closed.Addr().(*net.TCPAddr).Port
	require.NoError(t, closed.Close())
	resp = forward(t, gw.endpoint, http.MethodGet, daemon.id, unused, "/", true)
	require.Equal(t, http.StatusBadGateway, resp.StatusCode)
	require.Contains(t, body(t, resp), "on this machine")
}

// A WebSocket passes through both ways (vite HMR), and holds one of the
// machine's connections while open: at the cap, the next request is refused
// with 429.
func TestPreviewTunnelCarriesAWebSocketWithinTheConnectionCap(t *testing.T) {
	f := newTunnelFleet(t)
	gw := f.replica(t, previewtunnel.Config{MaxConnections: 1})
	bearer, _ := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, gw.daemonURL, bearer)
	f.runTunnel(t, bearer, daemon.id, gw)

	upgrader := websocket.Upgrader{}
	port := loopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteMessage(websocket.TextMessage, []byte("hello from the server"))
		for {
			kind, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			_ = c.WriteMessage(kind, append([]byte("echo:"), msg...))
		}
	}))
	f.awaitTunnel(t, daemon.id, gw)

	header := http.Header{}
	header.Set(previewtunnel.HeaderDaemon, daemon.id)
	header.Set(previewtunnel.HeaderAuthorization, previewGrant(t, daemon.id, port))
	ws, resp, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://%s/%d/hmr", gw.endpoint, port), header)
	require.NoError(t, err)
	defer resp.Body.Close()
	defer ws.Close()

	_, msg, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, "hello from the server", string(msg))
	for _, text := range []string{"one", "two"} {
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(text)))
		_, msg, err = ws.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, "echo:"+text, string(msg))
	}

	refused := forward(t, gw.endpoint, http.MethodGet, daemon.id, port, "/", true)
	require.Equal(t, http.StatusTooManyRequests, refused.StatusCode)
	require.Equal(t, previewtunnel.ErrorLimit, refused.Header.Get(previewtunnel.HeaderError))
}

// A large download arrives byte-exact while the machine's tool calls keep
// completing on its tool stream.
func TestPreviewTunnelLargeDownloadLeavesToolCallsAlone(t *testing.T) {
	testkit.Slow(t, "moves 64 MiB through gRPC, yamux and two HTTP hops under -race")
	f := newTunnelFleet(t)
	gw := f.replica(t, previewtunnel.Config{MaxBytesPerSecond: 1 << 30})
	bearer, _ := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, gw.daemonURL, bearer)
	f.runTunnel(t, bearer, daemon.id, gw)

	const size = 64 << 20
	payload := make([]byte, size)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range payload {
		payload[i] = byte(rng.Uint32())
	}
	want := sha256.Sum256(payload)
	port := loopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, _ = w.Write(payload)
	}))
	f.awaitTunnel(t, daemon.id, gw)

	downloaded := make(chan [32]byte, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/%d/bundle.bin", gw.endpoint, port), nil)
		req.Header.Set(previewtunnel.HeaderDaemon, daemon.id)
		req.Header.Set(previewtunnel.HeaderAuthorization, previewGrant(t, daemon.id, port))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			downloaded <- [32]byte{}
			return
		}
		defer resp.Body.Close()
		h := sha256.New()
		_, _ = io.Copy(h, resp.Body)
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		downloaded <- sum
	}()

	calls := 0
	for {
		select {
		case got := <-downloaded:
			require.Equal(t, want, got, "the download arrives byte-exact")
			require.Positive(t, calls, "tool calls completed while the download ran")
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		resp, err := gw.service.SendDaemonCommandToDaemon(ctx, "user-a", daemon.id, &reliantv1.DaemonCommandRequest{CommandType: "test.echo"})
		cancel()
		require.NoError(t, err, "a tool call during the download")
		require.True(t, resp.GetSuccess())
		calls++
	}
}

// A gateway drain moves the tunnel: the draining replica stops answering the
// lookup, the daemon opens a tunnel on another replica, the request in
// flight on the old one finishes, and the next request succeeds there.
func TestPreviewTunnelMovesOffADrainingReplica(t *testing.T) {
	f := newTunnelFleet(t)
	a := f.replica(t, previewtunnel.Config{})
	b := f.replica(t, previewtunnel.Config{})
	bearer, _ := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, b.daemonURL, bearer) // the tool stream on b
	d := f.runTunnel(t, bearer, daemon.id, a)           // the tunnel on a

	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	port := loopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			<-release
		}
		_, _ = w.Write([]byte("served " + r.URL.Path))
	}))
	f.awaitTunnel(t, daemon.id, a)

	inFlight := make(chan string, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/%d/slow", a.endpoint, port), nil)
		req.Header.Set(previewtunnel.HeaderDaemon, daemon.id)
		req.Header.Set(previewtunnel.HeaderAuthorization, previewGrant(t, daemon.id, port))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			inFlight <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		inFlight <- string(b)
	}()
	testkit.Receive(t, "the slow request reaching the server", (<-chan struct{})(entered))

	// The load balancer sends new streams to b from here on; a drains.
	d.dialTo(b)
	drained := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		drained <- a.daemon.Drain(ctx)
	}()

	f.awaitTunnel(t, daemon.id, b)
	resp := forward(t, b.endpoint, http.MethodGet, daemon.id, port, "/next", true)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "served /next", body(t, resp))

	resp = forward(t, a.endpoint, http.MethodGet, daemon.id, port, "/stale", true)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "the draining replica takes no new request")
	require.Equal(t, previewtunnel.ErrorNoTunnel, resp.Header.Get(previewtunnel.HeaderError))

	close(release)
	require.Equal(t, "served /slow", testkit.Receive(t, "the in-flight request", (<-chan string)(inFlight)))
	require.NoError(t, testkit.Receive(t, "a's drain", (<-chan error)(drained)))
}

// The disconnect command ends the tunnel even on a replica that does not
// hold the machine's tool stream, and the revoked credential opens no other.
func TestPreviewTunnelEndsWhenTheCredentialIsRevoked(t *testing.T) {
	f := newTunnelFleet(t)
	a := f.replica(t, previewtunnel.Config{})
	b := f.replica(t, previewtunnel.Config{})
	bearer, tokenID := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, a.daemonURL, bearer) // the tool stream on a
	f.runTunnel(t, bearer, daemon.id, b)                // the tunnel on b
	port := loopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	f.awaitTunnel(t, daemon.id, b)
	require.Equal(t, http.StatusOK, forward(t, b.endpoint, http.MethodGet, daemon.id, port, "/", true).StatusCode)

	require.NoError(t, f.authority.RevokeForUser(context.Background(), "user-a", tokenID))
	cmd, err := json.Marshal(daemonwire.DisconnectCommand{DaemonID: daemon.id, Reason: "credential revoked", RequestID: "req-1"})
	require.NoError(t, err)
	require.NoError(t, f.proxyNATS.Publish(daemonwire.SubjectDisconnectCommand, cmd))

	testkit.Eventually(t, "the revoked machine's tunnel to be gone", func() bool {
		resp := forward(t, b.endpoint, http.MethodGet, daemon.id, port, "/", true)
		return resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get(previewtunnel.HeaderError) == previewtunnel.ErrorNoTunnel
	})
	require.Empty(t, f.lookup(daemon.id), "no replica answers for a revoked machine")
}

// Only the machine's own credentials may carry its previews.
func TestPreviewTunnelRefusesCredentialsThatDoNotOwnTheMachine(t *testing.T) {
	f := newTunnelFleet(t)
	gw := f.replica(t, previewtunnel.Config{})
	ownerBearer, _ := f.mint(t, "user-a", "")
	owned := connectFakeDaemon(t, gw.daemonURL, ownerBearer)
	// A machine registered with a credential bound to it: its id is
	// reserved for bound credentials.
	boundBearer, _ := f.mint(t, "user-a", "machine-bound")
	bound := connectFakeDaemon(t, gw.daemonURL, boundBearer)
	require.Equal(t, "machine-bound", bound.id)
	strangerBearer, _ := f.mint(t, "user-b", "")

	open := func(bearer, daemonID string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client := reliantv1connect.NewToolsDaemonServiceClient(priorKnowledgeClient(), gw.daemonURL, connect.WithGRPC())
		stream := client.ConnectPreviewTunnel(ctx)
		stream.RequestHeader().Set("Authorization", "Bearer "+bearer)
		defer func() { _ = stream.CloseResponse() }()
		if err := stream.Send(&reliantv1.PreviewTunnelFrame{Frame: &reliantv1.PreviewTunnelFrame_Open{Open: &reliantv1.PreviewTunnelOpen{DaemonId: daemonID}}}); err != nil && err != io.EOF {
			return err
		}
		msg, err := stream.Receive()
		if err != nil {
			return err
		}
		if msg.GetAck() == nil {
			return fmt.Errorf("answered with %T", msg.GetFrame())
		}
		return nil
	}

	for name, tc := range map[string]struct {
		bearer, daemonID string
		want             connect.Code
	}{
		"another user's machine, unbound":       {strangerBearer, owned.id, connect.CodePermissionDenied},
		"a machine that does not exist":         {ownerBearer, "no-such-machine", connect.CodePermissionDenied},
		"own machine reserved for bound tokens": {ownerBearer, bound.id, connect.CodePermissionDenied},
		"a bound credential naming another id":  {boundBearer, owned.id, connect.CodePermissionDenied},
	} {
		err := open(tc.bearer, tc.daemonID)
		require.Error(t, err, name)
		require.Equal(t, tc.want, connect.CodeOf(err), "%s: %v", name, err)
	}
	require.NoError(t, open(ownerBearer, owned.id), "the owner's own machine")
	require.NoError(t, open(boundBearer, bound.id), "a bound credential's own machine")
}

// A gateway with no tunnels (an older one) answers Unimplemented; the daemon
// then waits its slow retry rather than its backoff, and its tool session is
// untouched.
func TestPreviewTunnelAgainstAnOldGatewayRetriesSlowly(t *testing.T) {
	f := newTunnelFleet(t)
	repo := f.repo
	svc, err := tools_daemon.New(tools_daemon.Deps{Refetch: chatupdates.NewFromORM(repo.ORM(), repo, nil), Logger: slog.Default(), Config: &config.Config{},
		Projects: store.NewProjectExtStore(repo.ORM()), Access: projectaccess.NewFromORM(repo.ORM()), Installs: store.NewProjectDaemonExtStore(repo.ORM()),
		Catalogs: machinecatalog.NewFromORM(repo.ORM(), repo), Attachments: store.NewDaemonAttachmentExtStore(repo.ORM()), LocalModels: store.NewDaemonExtStore(repo.ORM()),
		Repo: rowreads.WithRepo(repo), Checkouts: store.NewProjectDaemonDetachmentExtStore(repo.ORM()), Pools: store.NewMachinePoolExtStore(repo.ORM()),
		MachineStats: tools_daemon.MachineStatsSelection{}})
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	url := serveDaemonListener(t, newTestDaemonListener(t, f.authority, svc))
	bearer, _ := f.mint(t, "user-a", "")
	daemon := connectFakeDaemon(t, url, bearer)

	var mu sync.Mutex
	var attempts []time.Time
	counting := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/ConnectPreviewTunnel") {
			mu.Lock()
			attempts = append(attempts, time.Now())
			mu.Unlock()
		}
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+bearer)
		return priorKnowledgeClient().Transport.RoundTrip(req)
	})}
	tunnel := daemonruntime.NewPreviewTunnel(daemonruntime.PreviewTunnelOptions{
		Client:   daemonruntime.NewPreviewTunnelClient(counting, url),
		DaemonID: func() string { return daemon.id },
		// The ordinary backoff would retry at once; the old-gateway wait is
		// what spaces the attempts.
		MinDelay:        time.Millisecond,
		MaxDelay:        time.Millisecond,
		OldGatewayDelay: 300 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tunnel.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	testkit.Eventually(t, "a second attempt", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(attempts) >= 2
	})
	mu.Lock()
	gap := attempts[1].Sub(attempts[0])
	mu.Unlock()
	require.GreaterOrEqual(t, gap, 250*time.Millisecond, "Unimplemented waits the old-gateway delay, not the backoff")

	cmdCtx, cmdCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cmdCancel()
	resp, err := svc.SendDaemonCommandToDaemon(cmdCtx, "user-a", daemon.id, &reliantv1.DaemonCommandRequest{CommandType: "test.echo"})
	require.NoError(t, err)
	require.True(t, resp.GetSuccess(), "the tool session is untouched")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
