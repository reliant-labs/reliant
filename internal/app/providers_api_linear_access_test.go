// Copyright (c) 2025 Reliant Labs

package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/integrations/linearaccess"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
)

// Linear access is refreshed only on a deployment that receives Linear
// events and has a Linear OAuth client: without either nothing routes by it.
func TestWireLinearAccess(t *testing.T) {
	clients := func(id, secret string) connections.OAuthClients {
		return func(integration string) (string, string) {
			if integration == linearaccess.IntegrationID {
				return id, secret
			}
			return "", ""
		}
	}
	const hook = "webhook-secret"
	for name, cfg := range map[string]webhook.RegistryConfig{
		"no oauth clients":  {LinearWebhookSecret: hook},
		"no linear client":  {OAuthClients: clients("", ""), LinearWebhookSecret: hook},
		"no client secret":  {OAuthClients: clients("client-id", ""), LinearWebhookSecret: hook},
		"no webhook secret": {OAuthClients: clients("client-id", "client-secret")},
	} {
		r, err := wireLinearAccess(nil, nil, nil, cfg)
		require.NoError(t, err, name)
		assert.Nil(t, r, name)
	}
	_, err := wireLinearAccess(nil, nil, nil, webhook.RegistryConfig{OAuthClients: clients("client-id", "client-secret"), LinearWebhookSecret: hook})
	assert.Error(t, err, "configured, it needs the database for saved connections")

	access, err := NewLinearAccess(LinearAccessDeps{Integrations: &IntegrationSettings{}})
	require.NoError(t, err)
	assert.Nil(t, access)
	loop, err := NewLinearAccessLoop(LinearAccessLoopDeps{})
	require.NoError(t, err)
	assert.Nil(t, loop, "no refresher, no loop")
}

// A refusal names each integration's own resources: GitHub's stays
// "repositories", Linear's is "teams".
func TestIntegrationAccessNamesItsResources(t *testing.T) {
	assert.Nil(t, integrationAccess(nil, nil))
	access := integrationAccess(&ghaccess.Refresher{}, &linearaccess.Refresher{})
	require.Len(t, access, 2)
	gh, ok := access[ghaccess.IntegrationID].(trigger.AccessNoun)
	require.True(t, ok)
	assert.Equal(t, "repositories", gh.AccessNoun())
	lin, ok := access[linearaccess.IntegrationID].(trigger.AccessNoun)
	require.True(t, ok)
	assert.Equal(t, "teams", lin.AccessNoun())
	assert.True(t, access[linearaccess.IntegrationID].IsPermanent(linearaccess.ErrNeedsReconnect))
}
