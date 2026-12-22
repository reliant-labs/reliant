package serverkit_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/serverkit"
)

// admin_listener_run_test.go — Server.AdminListener under serverkit.Run: a
// hand-composed root hands Run the admin listener, and Run binds it with the
// API listener and drains it with the API listener on shutdown.

// blockingAdminRoutes is the fixture service whose DeleteOrder admin action
// signals entered and then waits for release.
func blockingAdminRoutes(entered chan<- struct{}, release <-chan struct{}) serverkit.Routes {
	registerAdminService()
	return serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
		mux.Handle(adminDeleteProc, connect.NewUnaryHandler(adminDeleteProc, func(_ context.Context, req *connect.Request[structpb.Struct]) (*connect.Response[structpb.Struct], error) {
			close(entered)
			<-release
			return connect.NewResponse(req.Msg), nil
		}, opts...))
		return []string{adminSvc}
	})
}

// TestRun_AdminListenerDrainsInFlightCallOnShutdown pins the drain: an admin
// call executing when SIGTERM lands finishes with 200, the admin address
// stops accepting new connections meanwhile, and OnShutdown — which closes
// what handlers use — runs only after the call returned.
func TestRun_AdminListenerDrainsInFlightCallOnShutdown(t *testing.T) {
	requireSelfSIGTERM(t)
	// Not parallel — sends SIGTERM.
	addr, adminAddr := freeAddr(t), freeAddr(t)
	k := newOperatorKey(t)
	acfg := adminConfig(t, k)
	acfg.Addr = adminAddr

	entered, release := make(chan struct{}), make(chan struct{})
	admin, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{
		Config: acfg, Routes: blockingAdminRoutes(entered, release), Logger: discardLogger(),
	})
	if err != nil || admin == nil {
		t.Fatalf("NewAdminListener = %v, %v; want a listener", admin, err)
	}

	var (
		mu              sync.Mutex
		shutdownRan     bool
		callSawTornDown bool
	)
	srv := serverkit.Server{
		Handler:       emptyHandler(),
		AdminListener: admin,
		OnShutdown: func(context.Context) error {
			mu.Lock()
			shutdownRan = true
			mu.Unlock()
			return nil
		},
	}
	errCh, _ := runInBackground(t, baseConfig(addr), srv)
	waitReady(t, addr, 2*time.Second)

	token := k.mint(t, adminDeleteProc, orderBody)
	statusCh := make(chan int, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, "http://"+adminAddr+adminDeleteProc, bytes.NewReader(orderBody)) //nolint:noctx // deliberately outlives the request ctx
		if err != nil {
			statusCh <- 0
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			statusCh <- 0
			return
		}
		_ = res.Body.Close()
		statusCh <- res.StatusCode
	}()
	select { // the admin call is executing
	case <-entered:
	case code := <-statusCh:
		close(release)
		t.Fatalf("the admin call never reached its handler (HTTP %d; 0 is no listener on the admin address)", code)
	case <-time.After(10 * time.Second):
		t.Fatal("the admin call never reached its handler")
	}

	sigCh := make(chan error, 1)
	go func() { sigCh <- shutdownAndWait(t, errCh, 15*time.Second) }()

	// The drain has begun: the admin address refuses new connections while
	// the call already in flight keeps running.
	eventually(t, "the admin listener to stop accepting", func() bool {
		conn, err := net.Dial("tcp", adminAddr)
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	})
	mu.Lock()
	callSawTornDown = shutdownRan
	mu.Unlock()
	close(release)

	select {
	case code := <-statusCh:
		if code != http.StatusOK {
			t.Errorf("in-flight admin call returned %d during the drain, want 200", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight admin call never completed")
	}
	if callSawTornDown {
		t.Error("OnShutdown ran while an admin call was still executing — the admin listener must drain before the teardown")
	}
	if err := <-sigCh; err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !shutdownRan {
		t.Error("OnShutdown never ran")
	}
}

// TestRun_UnconfiguredAdminListenerBindsNothing pins the inert default: with
// the kill switch set or no address, NewAdminListener returns nil, a root
// assigns it to Server.AdminListener as is, and Run serves with nothing
// bound on the admin address.
func TestRun_UnconfiguredAdminListenerBindsNothing(t *testing.T) {
	requireSelfSIGTERM(t)
	// Not parallel — sends SIGTERM.
	addr, adminAddr := freeAddr(t), freeAddr(t)
	k := newOperatorKey(t)
	h := &adminHandlers{}
	for name, cfg := range map[string]serverkit.AdminConfig{
		"no address": {},
		"disabled":   func() serverkit.AdminConfig { c := adminConfig(t, k); c.Addr, c.Disabled = adminAddr, true; return c }(),
	} {
		a, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: cfg, Routes: h.routes(), Logger: discardLogger()})
		if err != nil || a != nil {
			t.Fatalf("%s: NewAdminListener = %v, %v; want nil, nil", name, a, err)
		}
	}

	errCh, _ := runInBackground(t, baseConfig(addr), serverkit.Server{Handler: emptyHandler(), AdminListener: nil})
	waitReady(t, addr, 2*time.Second)
	if conn, err := net.Dial("tcp", adminAddr); err == nil {
		_ = conn.Close()
		t.Error("something is listening on the admin address of a process with no admin listener")
	}
	if err := shutdownAndWait(t, errCh, 15*time.Second); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

// TestRun_AdminListenerBindFailureFailsBoot pins that a process whose admin
// address is taken does not boot, and lets go of the API address it had
// already bound.
func TestRun_AdminListenerBindFailureFailsBoot(t *testing.T) {
	t.Parallel()
	addr := freeAddr(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	k := newOperatorKey(t)
	acfg := adminConfig(t, k)
	acfg.Addr = taken.Addr().String()
	h := &adminHandlers{}
	admin, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: acfg, Routes: h.routes(), Logger: discardLogger()})
	if err != nil || admin == nil {
		t.Fatalf("NewAdminListener = %v, %v; want a listener", admin, err)
	}

	errCh, _ := runInBackground(t, baseConfig(addr), serverkit.Server{Handler: emptyHandler(), AdminListener: admin})
	var runErr error
	select {
	case runErr = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("Run is serving with its admin address taken; want a boot failure")
	}
	if runErr == nil || !strings.Contains(runErr.Error(), "admin listener") {
		t.Fatalf("Run = %v, want an admin listener bind error", runErr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the API address is still held after a failed boot: %v", err)
	}
	_ = ln.Close()
}
