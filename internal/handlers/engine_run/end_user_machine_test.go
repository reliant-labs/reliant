// Copyright (c) 2025 Reliant Labs

package engine_run_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// A run with end_user has no machine: a chosen one is refused before anything
// is started, a builtin is started with none, and a published version that
// needs one is refused without pointing the app at a machine of its own.

func TestStartRunWithAnEndUserRefusesAMachine(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	client := newBoundServer(t, f)

	_, err := client.client(client.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{
		Workflow: "wf", EndUser: "cust-7",
		Compute: &pb.Compute{Target: &pb.Compute_DaemonId{DaemonId: "machine-1"}},
	}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "%v", err)
	assert.Contains(t, err.Error(), "a run with end_user has no machine")
	assert.Empty(t, f.startedWith)
}

func TestStartRunWithAnEndUserAsksForNoMachine(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	client := newBoundServer(t, f)

	for name, req := range map[string]*pb.StartRunRequest{
		"builtin, compute unset":   {Workflow: "builtin://agent", EndUser: "cust-7"},
		"published, compute unset": {Workflow: "wf", EndUser: "cust-7"},
	} {
		resp, err := client.client(client.appKey).StartRun(context.Background(), connect.NewRequest(req))
		require.NoError(t, err, name)
		assert.True(t, f.startedWith[resp.Msg.GetRun().GetId()].opts.NoMachine, name)
	}

	// The same builtin for the app itself is left to the workflow, as before.
	resp, err := client.client(client.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "builtin://agent"}))
	require.NoError(t, err)
	assert.False(t, f.startedWith[resp.Msg.GetRun().GetId()].opts.NoMachine)
}

func TestStartRunWithAnEndUserRefusesAWorkflowThatNeedsAMachine(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	f.catalog.ResolveFunc = func(_ context.Context, _, _, ref string) (*workflowcatalog.Resolved, error) {
		return &workflowcatalog.Resolved{Name: ref, Version: 1, RootRef: ref, CatalogPin: "published:" + ref, MachineRequirements: []string{"a shell command"}}, nil
	}
	client := newBoundServer(t, f)

	_, err := client.client(client.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf", EndUser: "cust-7"}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "%v", err)
	assert.Contains(t, err.Error(), "a run with end_user has none")
	assert.NotContains(t, err.Error(), "daemon_id")
	assert.Empty(t, f.startedWith)
}
