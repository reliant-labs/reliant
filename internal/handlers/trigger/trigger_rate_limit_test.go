// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A trigger's own rate_limit is a patch: stored on create and returned on
// read; on update absent keeps it, the zero value clears it, a limit replaces
// it, and a limit out of bounds is refused. A schedule cannot carry one.
func TestTriggerRateLimitWriteSemantics(t *testing.T) {
	t.Parallel()

	env, _ := setupInboundTriggerTest(t)
	created := env.create(t, webhookDefinition(env, func(d *reliantv1.TriggerDefinition) {
		d.RateLimit = &reliantv1.TriggerRateLimit{Runs: 6, Per: "60m"}
	}))
	assert.Equal(t, &reliantv1.TriggerRateLimit{Runs: 6, Per: "1h"}, stripped(created.GetRateLimit()), "stored, and returned as an author writes it")

	update := func(mutate func(*reliantv1.TriggerDefinition)) (*reliantv1.Trigger, error) {
		t.Helper()
		resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: created.GetId(), Trigger: webhookDefinition(env, mutate)}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetTrigger(), nil
	}
	kept, err := update(func(d *reliantv1.TriggerDefinition) { d.Message = "edited by a client that predates rate_limit" })
	require.NoError(t, err)
	assert.Equal(t, int32(6), kept.GetRateLimit().GetRuns(), "absent keeps the stored limit")

	widened, err := update(func(d *reliantv1.TriggerDefinition) { d.RateLimit = &reliantv1.TriggerRateLimit{Runs: 20, Per: "24h"} })
	require.NoError(t, err)
	assert.Equal(t, &reliantv1.TriggerRateLimit{Runs: 20, Per: "24h"}, stripped(widened.GetRateLimit()))

	for _, bad := range []*reliantv1.TriggerRateLimit{{Runs: 1001, Per: "1h"}, {Runs: 3}, {Runs: 3, Per: "10s"}, {Per: "1h"}} {
		_, err = update(func(d *reliantv1.TriggerDefinition) { d.RateLimit = bad })
		require.Error(t, err, "%v", bad)
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), err.Error())
	}

	cleared, err := update(func(d *reliantv1.TriggerDefinition) { d.RateLimit = &reliantv1.TriggerRateLimit{} })
	require.NoError(t, err)
	assert.Nil(t, cleared.GetRateLimit(), "the zero value clears it back to the declaration's")

	got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)
	assert.Nil(t, got.Msg.GetTrigger().GetRateLimit())

	_, err = env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Name = "limited schedule"
		d.RateLimit = &reliantv1.TriggerRateLimit{Runs: 1, Per: "1h"}
	})}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), err.Error())
}

// EnableWorkflow's per-trigger override carries a rate_limit into that
// activation's definition; absent leaves it unset, so an existing
// activation keeps its own.
func TestWorkflowActivationDefinitionRateLimit(t *testing.T) {
	t.Parallel()

	s := &Service{}
	wt := &reliantv1.WorkflowTrigger{Name: "issue-new"}
	msg := &reliantv1.EnableWorkflowRequest{Workflow: "investigate", ProjectId: "p", NoMachine: true}

	def, err := s.workflowActivationDefinition(wt, msg, "investigate · issue-new", nil)
	require.NoError(t, err)
	assert.Nil(t, def.RateLimit)

	def, err = s.workflowActivationDefinition(wt, msg, "investigate · issue-new", &reliantv1.WorkflowTriggerOverride{
		Trigger: "issue-new", RateLimit: &reliantv1.TriggerRateLimit{Runs: 2, Per: "1h"},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), def.GetRateLimit().GetRuns())
	assert.Equal(t, "1h", def.GetRateLimit().GetPer())
}

// stripped is a TriggerRateLimit without proto internals, for assert.Equal.
func stripped(rl *reliantv1.TriggerRateLimit) *reliantv1.TriggerRateLimit {
	if rl == nil {
		return nil
	}
	return &reliantv1.TriggerRateLimit{Runs: rl.GetRuns(), Per: rl.GetPer()}
}
