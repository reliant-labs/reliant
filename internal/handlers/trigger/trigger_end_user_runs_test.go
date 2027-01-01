// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// A stored row with its own source that takes end users' runs and names a
// machine, which no save writes, is not switched on either.
func TestEndUserRunsAreNotSwitchedOnWithAMachine(t *testing.T) {
	t.Parallel()
	env := setupTriggerTest(t)
	now := time.Now().UTC()

	stored := func(config, daemonID string, noMachine bool) string {
		id := uuid.NewString()
		require.NoError(t, triggertest.Create(env.ctx, env.repo, &core.Trigger{
			ID: id, UserID: env.userID, ProjectID: env.projectID, Name: "react " + id,
			Kind: core.TriggerKindWorkflowEvent, Workflow: "builtin://agent", Message: "look at that run",
			DaemonID: daemonID, NoMachine: noMachine, Config: []byte(config), CreatedAt: now, UpdatedAt: now,
		}))
		return id
	}
	enable := func(id string) error {
		_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: id, Enabled: true}))
		return err
	}

	err := enable(stored(`{"end_user_runs": true}`, env.daemonID, false))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Contains(t, err.Error(), runevents.EndUserRunsHaveNoMachine)

	require.NoError(t, enable(stored(`{"end_user_runs": true}`, "", true)), "no machine")
	require.NoError(t, enable(stored(`{}`, env.daemonID, false)), "the owner's own runs only")
}

// endUserWatchYAML declares one workflow_event trigger, with end_user_runs as
// given.
func endUserWatchYAML(endUserRuns bool) string {
	return fmt.Sprintf(`name: triage
triggers:
  - name: after-run
    workflow_event: {outcomes: [failed], end_user_runs: %t}
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`, endUserRuns)
}

const plainWorkflowYAML = `name: plain
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

func onNoMachine(d *reliantv1.TriggerDefinition) { d.DaemonId, d.NoMachine = "", true }

func requireRefusedForItsMachine(t *testing.T, err error) {
	t.Helper()
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Contains(t, err.Error(), runevents.EndUserRunsHaveNoMachine)
}

// An automation that takes end users' runs, whether a workflow file says so or
// its own source does, is saved only with No machine: such a run has none.
func TestEndUserRunsAreSavedOnlyWithNoMachine(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	sources := map[string]func(e *triggerTestEnv) *reliantv1.TriggerDefinition{
		"declared in a workflow file": func(e *triggerTestEnv) *reliantv1.TriggerDefinition {
			return e.activation("after-run", nil)
		},
		"its own source": func(e *triggerTestEnv) *reliantv1.TriggerDefinition {
			return e.definition(func(d *reliantv1.TriggerDefinition) {
				d.Workflow = "plain"
				d.Source = &reliantv1.TriggerDefinition_WorkflowEvent{WorkflowEvent: &reliantv1.WorkflowEventSource{EndUserRuns: true}}
			})
		},
	}
	for name, definition := range sources {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env, _ := setupInboundTriggerTest(t)
			env.saveWorkflow(t, "triage", endUserWatchYAML(true))
			env.saveWorkflow(t, "plain", plainWorkflowYAML)
			pool := env.addPool(t, "ci", env.daemonID)
			create := func(mutate func(*reliantv1.TriggerDefinition)) (*reliantv1.Trigger, error) {
				def := definition(env)
				mutate(def)
				resp, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: def}))
				if err != nil {
					return nil, err
				}
				return resp.Msg.GetTrigger(), nil
			}

			_, err := create(func(*reliantv1.TriggerDefinition) {})
			requireRefusedForItsMachine(t, err)
			_, err = create(func(d *reliantv1.TriggerDefinition) { d.DaemonId, d.MachinePoolId = "", pool.ID })
			requireRefusedForItsMachine(t, err)

			saved, err := create(onNoMachine)
			require.NoError(t, err)
			assert.True(t, saved.GetWorkflowEvent().GetEndUserRuns(), "the saved automation says it takes them")

			_, err = env.update(t, saved, func(d *reliantv1.TriggerDefinition) {
				d.DaemonId, d.NoMachine = env.daemonID, false
			})
			requireRefusedForItsMachine(t, err)
			assert.True(t, env.storedTrigger(t, saved.GetId()).NoMachine, "the refused update wrote nothing")

			for _, on := range []bool{false, true} {
				_, err = env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: saved.GetId(), Enabled: on}))
				require.NoError(t, err, "enabled = %t", on)
			}
		})
	}
}

// Enabling the whole workflow refuses the same way.
func TestEnableWorkflowWithEndUserRunsNeedsNoMachine(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env, _ := setupInboundTriggerTest(t)
	env.saveWorkflow(t, "triage", endUserWatchYAML(true))

	refused := env.enable(t, &reliantv1.EnableWorkflowRequest{Workflow: "triage", ProjectId: env.projectID, DaemonId: env.daemonID})
	require.False(t, refused.GetEnabled(), "%v", refused.GetResults())
	require.Len(t, refused.GetResults(), 1)
	assert.Contains(t, refused.GetResults()[0].GetMessage(), runevents.EndUserRunsHaveNoMachine)

	enabled := env.enable(t, &reliantv1.EnableWorkflowRequest{Workflow: "triage", ProjectId: env.projectID, NoMachine: true})
	assert.True(t, enabled.GetEnabled(), "%v", enabled.GetResults())
}

// An automation saved on a machine is not switched back on once its workflow
// file has gained end_user_runs.
func TestAWorkflowThatGainsEndUserRunsIsNotSwitchedOnWithAMachine(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env, _ := setupInboundTriggerTest(t)
	env.saveWorkflow(t, "triage", endUserWatchYAML(false))
	saved := env.create(t, env.activation("after-run", nil))
	enable := func(on bool) error {
		_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: saved.GetId(), Enabled: on}))
		return err
	}
	require.NoError(t, enable(false))
	require.NoError(t, enable(true), "the owner's own runs only")
	require.NoError(t, enable(false))

	env.saveWorkflow(t, "triage", endUserWatchYAML(true))

	requireRefusedForItsMachine(t, enable(true))
	assert.False(t, env.storedTrigger(t, saved.GetId()).Enabled)
}
