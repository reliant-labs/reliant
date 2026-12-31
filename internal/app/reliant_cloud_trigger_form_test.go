// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/catalog"
	builtin "github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/catalogindex"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

type reliantCloudConnections map[string][]*core.Connection

func (c reliantCloudConnections) ListConnections(_ context.Context, userID, _ string) ([]*core.Connection, error) {
	return c[userID], nil
}

// The vulnerability trigger form on a hosted deployment is exactly what it
// was before the Reliant Cloud read broker: the trigger's catalog entry lists
// only the saved-connection method (Reliant mints its vuln:read token), needs
// a connection, and is not connected for a user without one, so the
// connection picker shows Connect (frontends/web ConnectionPicker:
// connectionPickerState "unconnected"); once they connect it is connected.
// The broker shows only on the read actions it serves.
func TestReliantCloudTriggerFormIsAsBeforeTheReadBroker(t *testing.T) {
	cp := &configv1.ControlPlaneConfig{Url: "http://admin-server.ns.svc.cluster.local:8090", InternalServiceSecret: "s"}
	conns, err := buildAPIConnections(APIConnectionsDeps{
		DB: &db.TestDB{}, ControlPlane: cp, Tokens: tokenauthority.NewMemory(), AuthorizationServer: "https://admin.reliantapi.com",
		Integrations: &IntegrationSettings{PublicURL: "https://reliant.example"},
	}, builtin.MustBuiltin().Manifests())
	require.NoError(t, err)

	// The connect dialog lists the ways to connect: only the token, as before.
	var listed bool
	for _, in := range conns.Service.ListIntegrations() {
		if in.ID != "reliant_cloud" {
			continue
		}
		listed = true
		require.Len(t, in.Methods, 1, "no delegated method among the ways to connect")
		assert.Equal(t, "api_key", in.Methods[0].Kind)
		require.Len(t, in.ActionAuthorities, 1)
		assert.True(t, in.ActionAuthorities[0].Status.Available, in.ActionAuthorities[0].Status.Reason)
	}
	require.True(t, listed)

	idx, err := catalogindex.Builtin()
	require.NoError(t, err)
	saved := reliantCloudConnections{"connected": {{IntegrationID: "reliant_cloud", AuthKind: core.ConnectionAuthAPIKey, Status: core.ConnectionStatusActive}}}
	svc, err := catalog.New(catalog.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Search:             catalogindex.NewService(idx, saved, catalogindex.DelegatedAvailable(delegatedAvailable(cp))),
		IntegrationMethods: catalog.IntegrationMethodsFrom(conns.Service),
	})
	require.NoError(t, err)
	entry := func(user, ref string) *reliantv1.CatalogEntry {
		t.Helper()
		ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
		resp, err := svc.GetCatalogEntry(ctx, connect.NewRequest(&reliantv1.GetCatalogEntryRequest{Ref: ref}))
		require.NoError(t, err)
		return resp.Msg.GetEntry()
	}
	kinds := func(e *reliantv1.CatalogEntry) []reliantv1.ConnectionAuthKind {
		var out []reliantv1.ConnectionAuthKind
		for _, m := range e.GetConnection().GetMethods() {
			out = append(out, m.GetKind())
		}
		return out
	}

	trigger := entry("newcomer", "reliant_cloud/vulnerability.found@1")
	assert.True(t, trigger.GetConnection().GetRequired(), "a polled trigger listens through a saved connection")
	assert.Equal(t, []reliantv1.ConnectionAuthKind{reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_API_KEY}, kinds(trigger),
		"the trigger's picker offers Connect, never \"Uses your connected Reliant Cloud account\"")
	assert.True(t, trigger.GetConnection().GetMethods()[0].GetReliantMints(), "Connect with your Reliant account, as before")
	assert.False(t, trigger.GetSummary().GetConnected(), "a user with no saved connection is not connected")
	assert.True(t, entry("connected", "reliant_cloud/vulnerability.found@1").GetSummary().GetConnected(), "once they connect, they are")

	read := entry("newcomer", "reliant_cloud/issue.list@1")
	assert.Contains(t, kinds(read), reliantv1.ConnectionAuthKind_CONNECTION_AUTH_KIND_DELEGATED, "a read the broker serves")
	assert.True(t, read.GetSummary().GetConnected(), "a read needs nothing set up")

	selfHosted := &configv1.ControlPlaneConfig{}
	svc, err = catalog.New(catalog.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Search:             catalogindex.NewService(idx, saved, catalogindex.DelegatedAvailable(delegatedAvailable(selfHosted))),
		IntegrationMethods: catalog.IntegrationMethodsFrom(conns.Service),
	})
	require.NoError(t, err)
	assert.False(t, entry("newcomer", "reliant_cloud/issue.list@1").GetSummary().GetConnected(), "self-hosted: a read needs a saved connection, as before")
}
