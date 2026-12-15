// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// A trigger's concurrency overrides are a per-field patch: stored on create
// and returned on read; on update an absent message, or an unset field,
// keeps the stored value, 0 clears it back to the workflow's and above 0
// sets it; a cap beyond the stored range is refused.
func TestTriggerConcurrencyWriteSemantics(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Concurrency = &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(4), PerMember: proto.Uint32(0)}
	}))
	require.NotNil(t, created.GetConcurrency())
	assert.Equal(t, uint32(4), created.GetConcurrency().GetMaxRunning())
	assert.Nil(t, created.GetConcurrency().PerMember, "0 on create is no override")

	update := func(mutate func(*reliantv1.TriggerDefinition)) (*reliantv1.Trigger, error) {
		t.Helper()
		resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: created.GetId(), Trigger: env.definition(mutate)}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetTrigger(), nil
	}
	kept, err := update(func(d *reliantv1.TriggerDefinition) { d.Message = "edited by a client that predates concurrency" })
	require.NoError(t, err)
	assert.Equal(t, uint32(4), kept.GetConcurrency().GetMaxRunning(), "absent keeps the stored caps")

	patched, err := update(func(d *reliantv1.TriggerDefinition) {
		d.Concurrency = &reliantv1.TriggerConcurrency{MaxRunningPerKey: proto.Uint32(1)}
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(4), patched.GetConcurrency().GetMaxRunning(), "an unset field keeps its stored value")
	assert.Equal(t, uint32(1), patched.GetConcurrency().GetMaxRunningPerKey())

	cleared, err := update(func(d *reliantv1.TriggerDefinition) {
		d.Concurrency = &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(0)}
	})
	require.NoError(t, err)
	assert.Nil(t, cleared.GetConcurrency().MaxRunning, "0 clears it back to the workflow's")
	assert.Equal(t, uint32(1), cleared.GetConcurrency().GetMaxRunningPerKey())

	none, err := update(func(d *reliantv1.TriggerDefinition) {
		d.Concurrency = &reliantv1.TriggerConcurrency{MaxRunningPerKey: proto.Uint32(0)}
	})
	require.NoError(t, err)
	assert.Nil(t, none.GetConcurrency(), "with every cap cleared it overrides nothing")

	_, err = update(func(d *reliantv1.TriggerDefinition) {
		d.Concurrency = &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(1 << 31)}
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), err.Error())

	got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)
	assert.Nil(t, got.Msg.GetTrigger().GetConcurrency())
}

// EnableWorkflow's shared caps reach every activation's definition, and a
// trigger's override wins field by field.
func TestWorkflowActivationDefinitionConcurrency(t *testing.T) {
	t.Parallel()

	s := &Service{}
	wt := &reliantv1.WorkflowTrigger{Name: "pr-forge"}
	msg := &reliantv1.EnableWorkflowRequest{Workflow: "pr", ProjectId: "p", NoMachine: true}

	def, err := s.workflowActivationDefinition(wt, msg, "pr · pr-forge", nil)
	require.NoError(t, err)
	assert.Nil(t, def.Concurrency, "unset stays unset: an existing activation keeps its own")

	msg.Concurrency = &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(12), PerMember: proto.Uint32(2)}
	def, err = s.workflowActivationDefinition(wt, msg, "pr · pr-forge", &reliantv1.WorkflowTriggerOverride{
		Trigger: "pr-forge", Concurrency: &reliantv1.TriggerConcurrency{MaxRunning: proto.Uint32(4)},
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(4), def.GetConcurrency().GetMaxRunning())
	assert.Equal(t, uint32(2), def.GetConcurrency().GetPerMember())
}

// The agent's max_running / max_running_per_key / per_member become the
// same patch: omitted stays unset, 0 clears, a negative is refused.
func TestAgentConcurrency(t *testing.T) {
	t.Parallel()

	got, err := agentConcurrency(tools.ActivationParams{})
	require.NoError(t, err)
	assert.Nil(t, got)

	four, zero := 4, 0
	got, err = agentConcurrency(tools.ActivationParams{MaxRunning: &four, PerMember: &zero})
	require.NoError(t, err)
	assert.Equal(t, uint32(4), got.GetMaxRunning())
	require.NotNil(t, got.PerMember)
	assert.Zero(t, got.GetPerMember())
	assert.Nil(t, got.MaxRunningPerKey)
	assert.True(t, hasEdits(tools.ActivationParams{MaxRunning: &four}), "a cap alone is an edit")

	negative := -1
	_, err = agentConcurrency(tools.ActivationParams{MaxRunningPerKey: &negative})
	require.Error(t, err)
}
