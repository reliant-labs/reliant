// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// prodControlPlane is the control plane as production's api-server reaches
// it: an in-cluster address, never the public origin a token is accepted at
// (control-plane deploy/kcl/lib/reliant_process.k).
var prodControlPlane = &configv1.ControlPlaneConfig{
	Url:                   "http://admin-server.control-plane-prod.svc.cluster.local:8090",
	InternalServiceSecret: "internal-secret",
}

// reliantCloudMints builds the api-server's connections over the shipped
// catalog with the control plane cp and the token authority at
// authorizationServer (RELIANT_AUTHORIZATION_SERVER), and reports whether
// reliant_cloud is offered one click. Where it is not, the rpc behind it
// refuses with FailedPrecondition and mints nothing.
func reliantCloudMints(t *testing.T, cp *configv1.ControlPlaneConfig, authorizationServer string) bool {
	t.Helper()
	authority := tokenauthority.NewMemory()
	conns, err := buildAPIConnections(APIConnectionsDeps{
		DB:                  &db.TestDB{},
		Integrations:        &IntegrationSettings{PublicURL: "https://reliant.example"},
		ControlPlane:        cp,
		Tokens:              authority,
		AuthorizationServer: authorizationServer,
	}, catalog.MustBuiltin().Manifests())
	require.NoError(t, err)

	var mints, listed bool
	for _, in := range conns.Service.ListIntegrations() {
		if in.ID != "reliant_cloud" {
			continue
		}
		listed = true
		for _, m := range in.Methods {
			mints = mints || m.ReliantMints
		}
	}
	require.True(t, listed, "reliant_cloud is in the shipped catalog")
	if !mints {
		ctx := context.Background()
		_, err := conns.Service.CreateReliantToken(ctx, connections.CreateReliantTokenParams{
			UserID: "alice", IntegrationID: "reliant_cloud", Name: "Security feed",
		})
		require.ErrorIs(t, err, connections.ErrFailedPrecondition)
		minted, err := authority.ListForUser(ctx, "alice", "")
		require.NoError(t, err)
		require.Empty(t, minted, "nothing is minted where the token would be refused")
	}
	return mints
}

// Reliant mints reliant_cloud's token only where the control plane that
// issues it is the one at reliant_cloud's fixed origin: production, whose
// RELIANT_AUTHORIZATION_SERVER is https://admin.reliantapi.com
// (control-plane deploy/kcl/prod/config.k api_server_config.
// authorization_server = lib/env.k's prod control_plane_api_url). A dev or
// staging control plane's token would be saved as an active connection that
// production's admin API refuses at the first poll, so there the dialog keeps
// the paste field.
func TestReliantCloudOneClickOnlyWhereItsTokensAreAccepted(t *testing.T) {
	t.Parallel()
	t.Run("production", func(t *testing.T) {
		require.True(t, reliantCloudMints(t, prodControlPlane, "https://admin.reliantapi.com"))
	})
	for _, authority := range []string{
		"https://admin.staging.reliantapi.com",
		"http://localhost:8090",
		"",
	} {
		t.Run("non-production authority "+authority, func(t *testing.T) {
			require.False(t, reliantCloudMints(t, prodControlPlane, authority))
		})
	}
	t.Run("self-hosted", func(t *testing.T) {
		require.False(t, reliantCloudMints(t, nil, "https://admin.reliantapi.com"))
	})
}
