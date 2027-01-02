// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestActivateResolvesTheAppsChoices(t *testing.T) {
	f := &activateFlags{
		workflow:     "pr-review",
		projectID:    "proj-1",
		machine:      "cloud",
		daemonLister: fakeDaemonLister{{DaemonId: "daemon-2", Hostname: "cloud"}},
		paramsJSON:   `{"repos":["acme/api"],"promote_prod":true}`,
		params:       []string{"promote_prod=false", "review_model={\"id\":\"m\"}"},
		connections:  []string{"github=conn-1"},
		actingAs:     "owner",
		namePrefix:   "PR pipeline · pr-review",
	}
	c, err := f.resolve(context.Background(), newTriggerActivateCmd(), nil)
	require.NoError(t, err)
	req := f.enableRequest(c)
	assert.Equal(t, "pr-review", req.GetWorkflow())
	assert.Equal(t, "proj-1", req.GetProjectId())
	assert.Equal(t, "daemon-2", req.GetDaemonId(), "a hostname resolves to its daemon id")
	assert.Equal(t, []any{"acme/api"}, req.GetParams()["repos"].AsInterface())
	assert.Equal(t, false, req.GetParams()["promote_prod"].AsInterface(), "--param wins over --params-json")
	assert.Equal(t, map[string]any{"id": "m"}, req.GetParams()["review_model"].AsInterface())
	assert.Equal(t, map[string]string{"github": "conn-1"}, req.GetConnectionIds())
	assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER, req.GetActingIdentity())
	assert.Equal(t, "PR pipeline · pr-review", req.GetNamePrefix())

	assert.Empty(t, req.GetTriggers(), "no --trigger enables every declared trigger")

	// --trigger narrows the same EnableWorkflow call, so an existing
	// activation is updated in place instead of created a second time.
	f.triggers = []string{"queued", "pushed"}
	req = f.enableRequest(c)
	assert.Equal(t, []string{"queued", "pushed"}, req.GetTriggers())
	assert.Equal(t, map[string]string{"github": "conn-1"}, req.GetConnectionIds(), "connections route by integration server-side")
}

func TestActivateNeedsExactlyOnePlaceToRun(t *testing.T) {
	const want = "exactly one of --machine, --machine-pool or --no-machine"
	for name, f := range map[string]*activateFlags{
		"none":                            {},
		"--machine and --no-machine":      {machine: "m", noMachine: true},
		"--machine-pool and --machine":    {machinePool: "gate", machine: "m"},
		"--machine-pool and --no-machine": {machinePool: "gate", noMachine: true},
	} {
		f.workflow, f.projectID = "w", "p"
		_, err := f.resolve(context.Background(), newTriggerActivateCmd(), nil)
		assert.ErrorContains(t, err, want, name)
	}
	c, err := (&activateFlags{workflow: "w", projectID: "p", noMachine: true}).resolve(context.Background(), newTriggerActivateCmd(), nil)
	require.NoError(t, err)
	assert.True(t, c.noMachine)
}

// --machine-pool resolves a pool's name (or id) and sends its id as
// EnableWorkflowRequest.machine_pool_id, the request's only placement, so
// activating an existing activation with it rebinds that activation to the pool.
func TestActivateOnAMachinePool(t *testing.T) {
	pools := fakePoolLister{
		{Id: "pool-1", Spec: &reliantv1.MachinePoolSpec{Name: "gate"}},
		{Id: "pool-2", Spec: &reliantv1.MachinePoolSpec{Name: "builds"}},
	}
	for _, value := range []string{"gate", "pool-1"} {
		f := &activateFlags{workflow: "main-gate", projectID: "p", triggers: []string{"main-push"}, machinePool: value, poolLister: pools}
		c, err := f.resolve(context.Background(), newTriggerActivateCmd(), nil)
		require.NoError(t, err, value)
		req := f.enableRequest(c)
		assert.Equal(t, "pool-1", req.GetMachinePoolId(), value)
		assert.Empty(t, req.GetDaemonId())
		assert.False(t, req.GetNoMachine())
		assert.Equal(t, []string{"main-push"}, req.GetTriggers())
	}

	_, err := (&activateFlags{workflow: "w", projectID: "p", machinePool: "nope", poolLister: pools}).resolve(context.Background(), newTriggerActivateCmd(), nil)
	assert.ErrorContains(t, err, `no machine pool with name or id "nope"`)
	assert.ErrorContains(t, err, "gate (pool-1)", "an unknown pool lists the ones there are")
	assert.ErrorContains(t, err, "builds (pool-2)")

	_, err = (&activateFlags{workflow: "w", projectID: "p", machinePool: "gate", poolLister: fakePoolLister{}}).resolve(context.Background(), newTriggerActivateCmd(), nil)
	assert.ErrorContains(t, err, "you have no machine pools")
}

type fakePoolLister []*reliantv1.MachinePool

func (l fakePoolLister) ListMachinePools(
	_ context.Context,
	_ *connect.Request[reliantv1.ListMachinePoolsRequest],
) (*connect.Response[reliantv1.ListMachinePoolsResponse], error) {
	return connect.NewResponse(&reliantv1.ListMachinePoolsResponse{Pools: l}), nil
}

func TestActivateRejectsMalformedFlags(t *testing.T) {
	_, err := mergeActivateParams(`[1,2]`, nil)
	assert.ErrorContains(t, err, "--params-json must be a JSON object")
	_, err = parseActivateConnections([]string{"github"})
	assert.ErrorContains(t, err, "integration=connection-id")
	_, err = parseActingIdentity("bot")
	assert.ErrorContains(t, err, "owner or app")
}

func TestWorkflowOutcomeAndHealthLabels(t *testing.T) {
	assert.Equal(t, "already enabled", workflowOutcomeLabel(reliantv1.WorkflowTriggerOutcome_WORKFLOW_TRIGGER_OUTCOME_ALREADY_ENABLED))
	assert.Equal(t, "needs setup", triggerHealthLabel(&reliantv1.Trigger{Health: &reliantv1.TriggerHealth{Status: reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_NEEDS_SETUP}}))
	assert.Equal(t, "-", triggerHealthLabel(&reliantv1.Trigger{}))
}

// --placement-priority is sent only when passed: without it an existing
// activation keeps its own (EnableWorkflowRequest.placement_priority unset).
func TestActivatePlacementPriority(t *testing.T) {
	f := &activateFlags{workflow: "main-red-fix", projectID: "p", noMachine: true}
	c, err := f.resolve(context.Background(), newTriggerActivateCmd(), nil)
	require.NoError(t, err)
	assert.Nil(t, f.enableRequest(c).PlacementPriority, "no flag keeps the stored priority")

	cmd := newTriggerActivateCmd()
	require.NoError(t, cmd.Flags().Set("placement-priority", "10"))
	f = &activateFlags{workflow: "main-red-fix", projectID: "p", noMachine: true}
	c, err = f.resolve(context.Background(), cmd, nil)
	require.NoError(t, err)
	req := f.enableRequest(c)
	require.NotNil(t, req.PlacementPriority)
	assert.Equal(t, int32(10), req.GetPlacementPriority())
}

// --max-running / --max-running-per-key / --per-member are sent only when
// passed, each as its own field: without them an existing activation keeps
// its caps (EnableWorkflowRequest.concurrency unset), and 0 is sent as 0,
// which clears that cap back to the workflow's.
func TestActivateConcurrencyFlags(t *testing.T) {
	f := &activateFlags{workflow: "pr", projectID: "p", noMachine: true}
	c, err := f.resolve(context.Background(), newTriggerActivateCmd(), nil)
	require.NoError(t, err)
	assert.Nil(t, f.enableRequest(c).Concurrency, "no flag keeps the stored caps")

	cmd := newTriggerActivateCmd()
	require.NoError(t, cmd.Flags().Set("max-running", "4"))
	require.NoError(t, cmd.Flags().Set("per-member", "0"))
	f = &activateFlags{workflow: "pr", projectID: "p", noMachine: true}
	c, err = f.resolve(context.Background(), cmd, nil)
	require.NoError(t, err)
	got := f.enableRequest(c).GetConcurrency()
	require.NotNil(t, got)
	assert.Equal(t, uint32(4), got.GetMaxRunning())
	require.NotNil(t, got.PerMember, "0 is sent: it clears the cap")
	assert.Zero(t, got.GetPerMember())
	assert.Nil(t, got.MaxRunningPerKey, "a flag not passed is not sent")
}
