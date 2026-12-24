// Copyright (c) 2025 Reliant Labs

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// mcpOAuthManifest is an mcp_oauth integration (design §7) that is not in
// the shipped catalog, so the wiring is tested whatever the catalog holds.
const mcpOAuthManifest = `
id: fake_mcp
version: 1
display_name: Fake MCP
connection:
  base_url: https://mcp.fake.example
  auth:
    - mcp_oauth:
        authorization_server: https://auth.fake.example
        scopes: [openid, offline_access]
  probe:
    mcp_tool: whoami
    external_id: response.id
    label: response.name
mcp:
  url: https://mcp.fake.example/mcp
  include: ["*"]
  snapshot:
    - name: whoami
      input_schema: {type: object}
      annotations: {read_only_hint: true}
`

func mcpOAuthCatalog(t *testing.T) []*reliantv1.IntegrationManifest {
	t.Helper()
	m, err := manifest.Parse([]byte(mcpOAuthManifest), manifest.TrustCurated)
	require.NoError(t, err)
	return []*reliantv1.IntegrationManifest{m}
}

// The worker builds its resolver's registry with newConnectionRegistry: it
// refreshes mcp_oauth tokens, so the method must be wired there.
func TestConnectionRegistryWiresMCPOAuth(t *testing.T) {
	t.Parallel()
	reg, err := newConnectionRegistry(mcpOAuthCatalog(t), &db.TestDB{}, nil, nil)
	require.NoError(t, err)
	prov, ok := reg.Get("fake_mcp")
	require.True(t, ok)
	assert.True(t, prov.MCPOAuthAvailable(), "the registry must wire mcp_oauth (Registry.WithMCPAuth)")
}

// The api-server lists an mcp_oauth integration as connectable, and serves
// the client ID metadata document beside the OAuth callback.
func TestAPIConnectionsWiresMCPOAuth(t *testing.T) {
	t.Parallel()
	conns, err := buildAPIConnections(APIConnectionsDeps{
		DB:           &db.TestDB{},
		Integrations: &IntegrationSettings{PublicURL: "https://reliant.example"},
	}, mcpOAuthCatalog(t))
	require.NoError(t, err)

	var found bool
	for _, in := range conns.Service.ListIntegrations() {
		if in.ID != "fake_mcp" {
			continue
		}
		require.Len(t, in.Methods, 1)
		assert.Equal(t, manifest.AuthMcpOAuth, in.Methods[0].Kind)
		assert.True(t, in.Methods[0].Available, "mcp_oauth unavailable: %s", in.Methods[0].Reason)
		found = true
	}
	require.True(t, found, "fake_mcp not listed")

	mux := http.NewServeMux()
	conns.OAuth.Register(func(pattern string, h http.Handler) { mux.Handle(pattern, h) })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, connections.CIMDPath, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var doc struct {
		ClientID     string   `json:"client_id"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &doc))
	assert.Equal(t, "https://reliant.example"+connections.CIMDPath, doc.ClientID)
	assert.Contains(t, doc.RedirectURIs, "https://reliant.example"+connections.CallbackPath("fake_mcp"))
}
