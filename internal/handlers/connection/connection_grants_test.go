// Copyright (c) 2025 Reliant Labs
package connection_test

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/connection"
	"github.com/reliant-labs/reliant/pkg/config"
)

// The grants API is declared ahead of its behaviour: every rpc of it is
// refused the same way, for any caller.
func TestConnectionGrantRPCsAreNotAvailableYet(t *testing.T) {
	t.Parallel()
	svc := connection.NewTestConnection(t, connection.WithPlaceholderDeps())
	ctx := connection.AuthedContext(t)

	calls := map[string]func() error{
		"ListConnectionGrants": func() error {
			_, err := svc.ListConnectionGrants(ctx, connect.NewRequest(&reliantv1.ListConnectionGrantsRequest{ConnectionId: "c"}))
			return err
		},
		"GrantConnection": func() error {
			_, err := svc.GrantConnection(ctx, connect.NewRequest(&reliantv1.GrantConnectionRequest{ConnectionId: "c"}))
			return err
		},
		"RevokeConnectionGrant": func() error {
			_, err := svc.RevokeConnectionGrant(ctx, connect.NewRequest(&reliantv1.RevokeConnectionGrantRequest{ConnectionId: "c", GrantId: "g"}))
			return err
		},
		"SetAttendedAgentAccess": func() error {
			_, err := svc.SetAttendedAgentAccess(ctx, connect.NewRequest(&reliantv1.SetAttendedAgentAccessRequest{ConnectionId: "c"}))
			return err
		},
		"RequestConnectionGrant": func() error {
			_, err := svc.RequestConnectionGrant(ctx, connect.NewRequest(&reliantv1.RequestConnectionGrantRequest{ConnectionId: "c"}))
			return err
		},
		"ListConnectionGrantRequests": func() error {
			_, err := svc.ListConnectionGrantRequests(ctx, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{}))
			return err
		},
		"DecideConnectionGrantRequest": func() error {
			_, err := svc.DecideConnectionGrantRequest(ctx, connect.NewRequest(&reliantv1.DecideConnectionGrantRequestRequest{Id: "r"}))
			return err
		},
		"PreviewWorkflowDigest": func() error {
			_, err := svc.PreviewWorkflowDigest(ctx, connect.NewRequest(&reliantv1.PreviewWorkflowDigestRequest{ConnectionId: "c"}))
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnimplemented, svcerr.Code(err))
		})
	}
}

// A key saved with hosts would be believed to be pinned to them, which
// nothing enforces yet: it is refused, and nothing is created.
func TestCreateApiKeyConnectionRefusesAllowedHosts(t *testing.T) {
	t.Parallel()
	created := false
	svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Connections: &connection.StubConnections{
		CreateAPIKeyFunc: func(context.Context, connections.CreateAPIKeyParams) (*core.Connection, error) {
			created = true
			return &core.Connection{}, nil
		},
	}}), connection.WithPlaceholderDeps())

	_, err := svc.CreateApiKeyConnection(connection.AuthedContext(t), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "pinned", AllowedHosts: []string{"api.example.com"},
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	assert.Contains(t, svcerr.ToConnect(err).Message(), "allowed hosts are not supported yet")
	assert.False(t, created)

	_, err = svc.CreateApiKeyConnection(context.Background(), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "pinned", AllowedHosts: []string{"api.example.com"},
	}))
	assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err), "an unauthenticated caller is refused as one")
}

// The audit list's filters and paging are declared ahead of their behaviour:
// a request that sets one is refused, not answered unfiltered.
func TestListConnectionEventsRefusesFiltersNotSupportedYet(t *testing.T) {
	t.Parallel()
	called := false
	svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{Logger: slog.Default(), Config: &config.Config{}, Connections: &connection.StubConnections{
		EventsFunc: func(context.Context, string, string, int, int64) ([]core.ConnectionEvent, error) {
			called = true
			return nil, nil
		},
	}}), connection.WithPlaceholderDeps())
	ctx := connection.AuthedContext(t)
	run, token := "run-1", "t"
	since := timestamppb.Now()

	for name, req := range map[string]*reliantv1.ListConnectionEventsRequest{
		"kinds":      {Id: "c", Kinds: []string{"sent"}},
		"since":      {Id: "c", Since: since},
		"run_id":     {Id: "c", RunId: &run},
		"page_token": {Id: "c", PageToken: &token},
	} {
		_, err := svc.ListConnectionEvents(ctx, connect.NewRequest(req))
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), name)
		assert.Contains(t, svcerr.ToConnect(err).Message(), "not supported yet", name)
	}
	assert.False(t, called, "a refused request reads nothing")

	_, err := svc.ListConnectionEvents(ctx, connect.NewRequest(&reliantv1.ListConnectionEventsRequest{Id: "c"}))
	require.NoError(t, err, "the unfiltered list works as before")
	assert.True(t, called)
}
