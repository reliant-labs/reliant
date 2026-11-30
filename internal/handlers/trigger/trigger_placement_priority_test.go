// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A trigger's placement_priority is stored on create, returned on read, kept
// by an update that leaves it unset (an older client cannot see it) and
// replaced by one that sets it.
func TestTriggerPlacementPriorityPersists(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.PlacementPriority = proto.Int32(10) }))
	require.NotNil(t, created.PlacementPriority)
	assert.Equal(t, int32(10), created.GetPlacementPriority())

	update := func(mutate func(*reliantv1.TriggerDefinition)) *reliantv1.Trigger {
		t.Helper()
		resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: created.GetId(), Trigger: env.definition(mutate)}))
		require.NoError(t, err)
		return resp.Msg.GetTrigger()
	}
	kept := update(func(d *reliantv1.TriggerDefinition) {
		d.Message = "edited by a client that predates placement_priority"
	})
	require.NotNil(t, kept.PlacementPriority, "unset on update keeps the stored placement priority")
	assert.Equal(t, int32(10), kept.GetPlacementPriority())

	replaced := update(func(d *reliantv1.TriggerDefinition) { d.PlacementPriority = proto.Int32(-2) })
	assert.Equal(t, int32(-2), replaced.GetPlacementPriority())

	got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)
	assert.Equal(t, int32(-2), got.Msg.GetTrigger().GetPlacementPriority())
}

// A run-now's placement_priority goes to the fire it starts.
func TestFireTriggerPassesThePlacementPriority(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))
	_, err := env.svc.FireTrigger(env.ctx, connect.NewRequest(&reliantv1.FireTriggerRequest{Id: created.GetId(), PlacementPriority: proto.Int32(9)}))
	require.NoError(t, err)
	_, err = env.svc.FireTrigger(env.ctx, connect.NewRequest(&reliantv1.FireTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)

	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	require.Len(t, env.backend.fireOptions, 2)
	require.NotNil(t, env.backend.fireOptions[0].PlacementPriority)
	assert.Equal(t, int32(9), *env.backend.fireOptions[0].PlacementPriority)
	assert.Nil(t, env.backend.fireOptions[1].PlacementPriority, "a fire that names none uses the trigger's")
}

// EnableWorkflow's shared placement_priority reaches every activation's
// definition, and a trigger's override replaces it for that trigger.
func TestWorkflowActivationDefinitionPlacementPriority(t *testing.T) {
	t.Parallel()

	s := &Service{}
	wt := &reliantv1.WorkflowTrigger{Name: "merged"}
	msg := &reliantv1.EnableWorkflowRequest{Workflow: "release", ProjectId: "p", NoMachine: true}

	def, err := s.workflowActivationDefinition(wt, msg, "release · merged", nil)
	require.NoError(t, err)
	assert.Nil(t, def.PlacementPriority, "unset stays unset: an existing activation keeps its own")

	msg.PlacementPriority = proto.Int32(10)
	def, err = s.workflowActivationDefinition(wt, msg, "release · merged", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(10), def.GetPlacementPriority())

	def, err = s.workflowActivationDefinition(wt, msg, "release · merged", &reliantv1.WorkflowTriggerOverride{Trigger: "merged", PlacementPriority: proto.Int32(20)})
	require.NoError(t, err)
	assert.Equal(t, int32(20), def.GetPlacementPriority())

	def, err = s.workflowActivationDefinition(wt, msg, "release · merged", &reliantv1.WorkflowTriggerOverride{Trigger: "merged"})
	require.NoError(t, err)
	assert.Equal(t, int32(10), def.GetPlacementPriority(), "an override without it keeps the shared one")
}
