// Copyright (c) 2026 Reliant Labs

// Package attio_test pins the embedded `attio` manifest: an Attio key is
// only ever sent to api.attio.com, and none of its actions is an agent
// tool (GTM's CRM connector setup runs them, internal/gtm/crmactions; the
// HTTP round trip is tested there).
package attio_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

func TestAttioBaseURLIsAFixedLiteral(t *testing.T) {
	m, err := catalog.MustBuiltin().Manifest("attio", 1)
	require.NoError(t, err)
	conn := m.GetConnection()
	assert.Equal(t, "https://api.attio.com/v2", conn.GetBaseUrl())
	assert.Empty(t, conn.GetConnectionParams(), "a connection supplies no setting that could name a host")
	assert.Empty(t, conn.GetAllowedHosts(), "no second host a key may be sent to")
	assert.False(t, conn.GetAllowAnyPublicHost())
	assert.False(t, conn.GetAuthOptional())
	k, ok := manifest.Method(conn, manifest.AuthAPIKey)
	require.True(t, ok)
	assert.Equal(t, []string{"header", "Authorization", "Bearer "}, []string{k.GetApiKey().GetIn(), k.GetApiKey().GetName(), k.GetApiKey().GetPrefix()})

	mutating := map[string]bool{}
	for _, a := range m.GetActions() {
		where := "attio/" + a.GetId()
		req := a.GetRequest()
		assert.Empty(t, req.GetUrl(), "%s: a path under the fixed base, never a url", where)
		assert.True(t, strings.HasPrefix(req.GetPath(), "/"), where)
		assert.Empty(t, a.GetExecutor(), where)
		assert.Equal(t, "server", a.GetPlacement(), where)
		assert.False(t, a.GetTool().GetExpose(), "%s: not an agent tool", where)
		params := a.GetParams().AsMap()
		assert.Equal(t, false, params["additionalProperties"], where)
		props, _ := params["properties"].(map[string]any)
		for _, slug := range []string{"identifier", "attribute"} {
			if p, ok := props[slug].(map[string]any); ok {
				assert.NotEmpty(t, p["pattern"], "%s: %s is held to a slug", where, slug)
			}
		}
		if a.GetMutates() {
			mutating[a.GetId()] = true
		}
	}
	assert.Equal(t, map[string]bool{"status.create": true}, mutating, "creating a stage is its only write")
}
