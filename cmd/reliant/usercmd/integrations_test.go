// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// fakeConnections is the ConnectionService read behind `integrations list`.
type fakeConnections struct {
	reliantv1connect.UnimplementedConnectionServiceHandler
	mu       sync.Mutex
	conns    []*reliantv1.Connection
	listReqs []*reliantv1.ListConnectionsRequest
	bearer   string
}

func (f *fakeConnections) ListConnections(_ context.Context, r *connect.Request[reliantv1.ListConnectionsRequest]) (*connect.Response[reliantv1.ListConnectionsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listReqs = append(f.listReqs, r.Msg)
	f.bearer = r.Header().Get("Authorization")
	var out []*reliantv1.Connection
	for _, c := range f.conns {
		if r.Msg.IntegrationId != nil && c.GetIntegrationId() != r.Msg.GetIntegrationId() {
			continue
		}
		if c.GetOwnerKind() == reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG && c.GetOrgId() != r.Msg.GetOrgId() {
			continue
		}
		out = append(out, c)
	}
	return connect.NewResponse(&reliantv1.ListConnectionsResponse{Connections: out}), nil
}

func newConnectionsServer(t *testing.T) *fakeConnections {
	t.Helper()
	cliconntest.Isolate(t)
	fake := &fakeConnections{conns: []*reliantv1.Connection{
		{Id: "conn-gh", IntegrationId: "github", Name: "work", AccountLabel: "octocat", IsDefault: true,
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE, OwnerKind: reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_USER},
		{Id: "conn-slack", IntegrationId: "slack", Name: "acme-slack", AccountLabel: "acme",
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_NEEDS_REAUTH, StatusReason: "invalid_grant"},
		{Id: "conn-org", IntegrationId: "slack", Name: "acme bot", AccountLabel: "acme-bot",
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE, OwnerKind: reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG, OrgId: "org-1"},
	}}
	mux := http.NewServeMux()
	p, h := reliantv1connect.NewConnectionServiceHandler(fake)
	mux.Handle(p, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	return fake
}

// `integrations list` is a new top-level group: it must load the CLI's
// connection config (cli_config.proto subtrees, cliconn.BindCLIConfig) and dial the
// server as the login.
func TestIntegrationsListDialsTheServer(t *testing.T) {
	fake := newConnectionsServer(t)

	stdout, stderr, err := execute(t, "integrations", "list")
	require.NoError(t, err, stderr)
	assert.Equal(t, "Bearer "+fakeLoginToken, fake.bearer)
	assert.Contains(t, stdout, "INTEGRATION")
	assert.Contains(t, stdout, "github")
	assert.Contains(t, stdout, "octocat")
	assert.Contains(t, stdout, "conn-gh")
	assert.Contains(t, stdout, "needs_reauth (invalid_grant)")
	assert.NotContains(t, stdout, "conn-org", "an org's connections only with --org")

	stdout, stderr, err = execute(t, "integrations", "list", "--integration", "slack", "--org", "org-1", "--json")
	require.NoError(t, err, stderr)
	last := fake.listReqs[len(fake.listReqs)-1]
	assert.Equal(t, "slack", last.GetIntegrationId())
	assert.Equal(t, "org-1", last.GetOrgId())
	var rows []connectionRow
	require.NoError(t, json.Unmarshal([]byte(stdout), &rows), stdout)
	require.Len(t, rows, 2)
	assert.Equal(t, "conn-slack", rows[0].ID)
	assert.Equal(t, "you", rows[0].Owner)
	assert.Equal(t, connectionRow{ID: "conn-org", Integration: "slack", Name: "acme bot", Account: "acme-bot", Status: "active", Owner: "org", OrgID: "org-1"}, rows[1])
}

func TestIntegrationsListSaysWhereToConnect(t *testing.T) {
	fake := newConnectionsServer(t)
	fake.conns = nil
	stdout, stderr, err := execute(t, "integrations", "list")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "No integration connections. Connect an account in the app: Settings → Integrations.")
}
