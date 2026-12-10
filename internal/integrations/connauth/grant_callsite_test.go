// Copyright (c) 2025 Reliant Labs

package connauth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// The run's own facts, which decide whether a grants-mode connection is an
// attended agent's, reach the resolver as the call site's; a request that says
// nothing is neither attended nor a person's.
func TestCredentialPassesTheRunsAttendanceAndIdentityToTheResolver(t *testing.T) {
	var got []connections.CallSite
	src := connauth.New(connauth.Deps{Resolver: &connauth.MockResolver{
		ForCallFunc: func(_ context.Context, call connections.CallSite, _ connections.Ref) (*connections.Resolved, error) {
			got = append(got, call)
			return nil, &connections.Error{Code: connections.CodeFailedPrecondition, Message: "recorded"}
		},
	}})
	for _, req := range []httpaction.CredentialRequest{
		{RunID: "r", NodeID: "n", ToolCallID: "t", ConnectionID: "c", IntegrationID: "http", ServerPlaced: true},
		{RunID: "r", ConnectionID: "c", IntegrationID: "http", ServerPlaced: true, Unattended: true, ActingPerson: true},
		{RunID: "r", ConnectionID: "c", IntegrationID: "http", ServerPlaced: true, ActingPerson: true},
	} {
		_, err := src.Credential(context.Background(), req)
		require.Error(t, err)
	}
	require.Len(t, got, 3)
	assert.False(t, got[0].Automation || got[0].ActingPerson, "a call site that says nothing is no attended agent's: ActingPerson stays false")
	assert.True(t, got[1].Automation)
	assert.True(t, got[1].ActingPerson)
	assert.False(t, got[2].Automation)
	assert.True(t, got[2].ActingPerson)
	assert.Equal(t, connections.PlacementServer, got[2].Placement)
}

// A read-only check carries the run's facts the same way: those the caller
// recorded on the context, else an unattended run's, which grants the least.
func TestUsableChecksCarryTheRunsFactsToTheResolver(t *testing.T) {
	var got []connections.CallSite
	src := connauth.New(connauth.Deps{Resolver: &connauth.MockResolver{
		UsableFunc: func(_ context.Context, call connections.CallSite, refs []connections.Ref) (map[connections.Ref]error, error) {
			got = append(got, call)
			out := map[connections.Ref]error{}
			for _, ref := range refs {
				out[ref] = nil
			}
			return out, nil
		},
	}})
	named := map[string]string{"http": "conn_1"}
	ctx := context.Background()
	_, err := src.UsableConnections(ctx, "run", named)
	require.NoError(t, err)
	_, err = src.UsableConnections(httpaction.WithRunFacts(ctx, httpaction.RunFacts{ActingPerson: true}), "run", named)
	require.NoError(t, err)
	_, err = src.UsableConnections(httpaction.WithRunFacts(ctx, httpaction.RunFacts{Unattended: true, ActingPerson: true}), "run", named)
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.True(t, got[0].Automation)
	assert.False(t, got[0].ActingPerson, "a check that recorded no facts is an unattended run's")
	assert.False(t, got[1].Automation)
	assert.True(t, got[1].ActingPerson, "an attended person's run")
	assert.True(t, got[2].Automation)
	assert.True(t, got[2].ActingPerson)
}
