// Copyright (c) 2025 Reliant Labs
package grpc

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/mcpkit"
	"github.com/reliant-labs/forge/pkg/mountkit"
	"github.com/reliant-labs/forge/pkg/serverkit"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/connectorgrant"
	"github.com/reliant-labs/reliant/internal/handlers/catalog"
	"github.com/reliant-labs/reliant/internal/handlers/forge"
	streaminghandler "github.com/reliant-labs/reliant/internal/handlers/streaming"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/mcpserver"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// testRouter stands in for the daemon router. Any call panics on the nil
// embedded DaemonRouter, which is how a test says "no daemon is reached here".
type testRouter struct{ toolexec.DaemonRouter }

// testGrants stands in for the connector grant store, on the same terms.
type testGrants struct{ connectorgrant.Store }

// testRoute mounts what one test serves: a service (mountService), or the
// API's plain-HTTP routes (testHTTPRoutes). The API root's own route set is
// internal/app's; these tests pin the listener, the chain and the handlers
// behind it, so each mounts only what it calls.
type testRoute func(mux *http.ServeMux, opts ...connect.HandlerOption) []string

// mountService mounts svc with the listener's chain and the mount's own
// options over it, as the generated route set does.
func mountService(name string, svc mountkit.Registrar, mount ...mountkit.Option) testRoute {
	return func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
		mountkit.RegisterService(mux, svc, opts, mount...)
		return []string{name}
	}
}

// plainRoutes mounts plain-HTTP routes of a test's own, outside the chain.
func plainRoutes(mounts ...func(mux *http.ServeMux)) testRoute {
	return func(mux *http.ServeMux, _ ...connect.HandlerOption) []string {
		for _, mount := range mounts {
			mount(mux)
		}
		return nil
	}
}

// testUserAuth is the user authenticator under API-key auth; nothing these
// tests send reaches its token authority.
func testUserAuth(t *testing.T) *UserAuth {
	t.Helper()
	a, err := NewUserAuth(auth.Settings{Mode: auth.ModeAPIKey, APIKey: drainTestAPIKey}, drainTestAuthority{})
	require.NoError(t, err)
	return a
}

// testStreaming is the real StreamingService, with no hubs, over a repository
// answering the one query StreamUserUpdates makes for a client with nothing to
// catch up on; any other query fails as not expected here.
func testStreaming(t *testing.T) testRoute {
	t.Helper()
	repo := &streaminghandler.MockRepository{
		GetLatestUserUpdateSequenceFunc: func(context.Context, string) (int64, error) { return 0, nil },
	}
	svc, err := streaminghandler.New(streaminghandler.Deps{TriggerReads: &streaminghandler.MockTriggerReads{}, Logger: slog.Default(), Config: &config.Config{}, Repo: repo, Senders: &streaminghandler.MockSenders{}, ChatRows: &streaminghandler.MockChatRows{}, Heads: &streaminghandler.MockHeads{}, UserLog: &streaminghandler.MockUserLog{}, OrgFeed: &streaminghandler.MockOrgFeed{}, Siblings: &streaminghandler.MockSiblings{}, SpawnCalls: &streaminghandler.MockSpawnCalls{}})
	require.NoError(t, err)
	return mountService("reliant.v1.StreamingService", svc)
}

// testForge is the real ForgeService, with mount's options over the chain.
func testForge(t *testing.T, mount ...mountkit.Option) testRoute {
	t.Helper()
	svc, err := forge.New(forge.Deps{Logger: slog.Default(), Config: &config.Config{}, Router: &forge.MockRouter{}, Repo: &forge.MockRepository{}, Projects: &projectaccess.MockService{}})
	require.NoError(t, err)
	return mountService("reliant.v1.ForgeService", svc, mount...)
}

// testCatalog is the real CatalogService answering ListInputOptions from
// options (none: the rpc is unimplemented).
func testCatalog(t *testing.T, options catalog.InputOptions) testRoute {
	t.Helper()
	svc, err := catalog.New(catalog.Deps{Logger: slog.Default(), Config: &config.Config{}, InputOptions: options})
	require.NoError(t, err)
	return mountService("reliant.v1.CatalogService", svc)
}

// testHTTPRoutes are the API's plain-HTTP routes over stand-ins these tests
// never call through.
func testHTTPRoutes(t *testing.T, authn *UserAuth) testRoute {
	t.Helper()
	routes, err := NewAPIHTTPRoutes(APIHTTPRoutesDeps{
		Auth:      authn,
		Repo:      drainTestRoutesStore{},
		Placement: drainTestPlacement{},
		Router:    testRouter{},
		OAuth:     connections.NewOAuthHTTP(nil),
		Inbound:   webhook.NewInbound(nil, nil, nil, nil, ""),
		Grants:    testGrants{},
		Tokens:    drainTestAuthority{},
	})
	require.NoError(t, err)
	return func(mux *http.ServeMux, _ ...connect.HandlerOption) []string {
		routes.Register(mux)
		return nil
	}
}

// startTestServer serves routes under API-key auth as the api root does —
// through a UserChain, on an APIListener — on a loopback port, returning the
// listener and its base URL.
func startTestServer(t *testing.T, routes ...testRoute) (*APIListener, string) {
	t.Helper()
	return startTestServerWithClientVersions(t, nil, routes...)
}

// startTestServerWithClientVersions is startTestServer with a client version
// policy on both the chain and the listener's edge, as the api root wires it.
func startTestServerWithClientVersions(t *testing.T, policy *configv1.ClientVersionPolicy, routes ...testRoute) (*APIListener, string) {
	t.Helper()
	chain, err := NewUserChain(UserChainDeps{Auth: testUserAuth(t), ClientVersions: policy})
	require.NoError(t, err)
	listener, err := NewAPIListener(APIListenerDeps{
		BindAddress:    "127.0.0.1",
		Chain:          chain,
		ClientVersions: policy,
		Routes: serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
			var services []string
			for _, route := range routes {
				services = append(services, route(mux, opts...)...)
			}
			return services
		}),
	})
	require.NoError(t, err)
	require.NoError(t, listener.Listen(context.Background()))

	runCtx, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- listener.Run(runCtx) }()
	t.Cleanup(func() {
		stop()
		require.NoError(t, <-served)
	})
	return listener, "http://" + listener.Addr().String()
}

// The plain-HTTP routes beside the Connect services authenticate themselves:
// the terminal websocket and the connector MCP endpoint answer an anonymous
// caller 401, not 404.
func TestAPIHTTPRoutesAreMounted(t *testing.T) {
	_, baseURL := startTestServer(t, testHTTPRoutes(t, testUserAuth(t)))

	for _, path := range []string{"/api/v2/terminal/ws", mcpserver.MountPath} {
		t.Run(path, func(t *testing.T) {
			resp, err := h2cClient().Get(baseURL + path)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		})
	}
}

// The scaffolded RPC registry must not replace the connector's /mcp route
// or publish forge's synthetic credential-check procedure on this listener.
func TestAPIKeepsConnectorMCPWithoutGeneratedRPCTools(t *testing.T) {
	_, baseURL := startTestServer(t, testHTTPRoutes(t, testUserAuth(t)))
	client := h2cClient()
	for _, bearer := range []string{"", drainTestAPIKey} {
		for _, body := range []string{
			`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"reliant.v1.ForgeService.GetTopology","arguments":{}}}`,
		} {
			req, err := http.NewRequest(http.MethodPost, baseURL+mcpserver.MountPath, strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if bearer != "" {
				req.Header.Set("Authorization", "Bearer "+bearer)
			}
			resp, err := client.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode,
				"/mcp must still require a connector credential, not accept RPC API keys or expose generated tools")
		}

		req, err := http.NewRequest(http.MethodPost, baseURL+mcpkit.AuthCheckProcedure, strings.NewReader(`{}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusNotFound, resp.StatusCode, "generated MCP credential-check route must not be mounted")
	}
}

// /health on the API port is what the web client reads the auth mode from
// (frontends/web/src/hooks/useAuthMode.ts): its JSON is unchanged.
func TestAPIHealthReportsTheAuthMode(t *testing.T) {
	_, baseURL := startTestServer(t, testHTTPRoutes(t, testUserAuth(t)))

	resp, err := h2cClient().Get(baseURL + "/health")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	var body map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Equal(t, map[string]string{"status": "ok", "service": "grpc-server", "auth_mode": auth.ModeAPIKey}, body)
}

// /health/workflows is served to an anonymous caller on the API listener,
// beside /health and not shadowed by it, and with no workflow check wired it
// answers 503: a process that cannot check workflows never reports them up.
func TestAPIWorkflowHealthIsPublicAndStrict(t *testing.T) {
	_, baseURL := startTestServer(t, testHTTPRoutes(t, testUserAuth(t)))

	resp, err := h2cClient().Get(baseURL + WorkflowHealthPath)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	var body map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Equal(t, map[string]string{"status": "unavailable"}, body)
}

func TestAPIHTTPRoutesRequireTheirCollaborators(t *testing.T) {
	_, err := NewAPIHTTPRoutes(APIHTTPRoutesDeps{})
	require.Error(t, err)
}
