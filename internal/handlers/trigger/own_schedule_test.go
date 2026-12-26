// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// update sends what `change` makes of the trigger's own definition.
func (e *triggerTestEnv) update(t *testing.T, got *reliantv1.Trigger, change func(*reliantv1.TriggerDefinition)) (*reliantv1.Trigger, error) {
	t.Helper()
	def := triggers.StoredDefinition(got)
	change(def)
	resp, err := e.svc.UpdateTrigger(e.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: got.GetId(), Trigger: def}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetTrigger(), nil
}

func (e *triggerTestEnv) storedTrigger(t *testing.T, id string) *core.Trigger {
	t.Helper()
	stored, err := store.GetTrigger(e.ctx, e.repo.ORM(), id)
	require.NoError(t, err)
	return stored
}

func TestActivationOwnSchedule(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	got := env.create(t, env.activation("nightly", nil))
	assert.Nil(t, got.GetOwnSchedule())
	assert.Nil(t, got.GetDeclaredSchedule())

	// Set: a time only. The zone stays the one it ran in.
	moved, err := env.update(t, got, func(d *reliantv1.TriggerDefinition) {
		d.OwnSchedule = &reliantv1.ActivationSchedule{Cron: []string{"0 7 * * 1"}}
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, moved.GetOwnSchedule().GetCron())
	assert.Equal(t, "America/New_York", moved.GetOwnSchedule().GetTimezone())
	assert.Equal(t, []string{"0 7 * * 1"}, moved.GetSchedule().GetCron(), "the source is what it runs on")
	assert.Equal(t, []string{"0 9 * * *"}, moved.GetDeclaredSchedule().GetCron())
	stored := env.storedTrigger(t, got.GetId())
	assert.JSONEq(t, `{"cron":["0 9 * * *"],"timezone":"America/New_York","overlap":"skip"}`, string(stored.Config),
		"config stays the declaration's, which is what a release without own_schedule runs")
	effective, err := stored.ScheduleConfig()
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, effective.Cron)
	assert.Equal(t, 2, env.backend.syncCount())
	history, err := store.TriggerChanges(env.ctx, env.repo.ORM(), env.userID, got.GetId())
	require.NoError(t, err)
	assert.Contains(t, history[0].AfterState, `"0 7 * * 1"`, "the change is in the history")
	assert.NotContains(t, history[0].BeforeState, "own_schedule")

	// An update that does not mention it (an older client's) keeps it.
	renamed, err := env.update(t, moved, func(d *reliantv1.TriggerDefinition) { d.Name = "renamed" })
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, renamed.GetSchedule().GetCron())

	// Paused and resumed, it keeps it.
	for _, enabled := range []bool{false, true} {
		resp, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: got.GetId(), Enabled: enabled}))
		require.NoError(t, err)
		assert.Equal(t, []string{"0 7 * * 1"}, resp.Msg.GetTrigger().GetSchedule().GetCron())
	}

	// Enabling the workflow again, the other way its settings change, keeps it.
	enabled := env.enable(t, env.enableRequest(func(r *reliantv1.EnableWorkflowRequest) { r.Triggers = []string{"nightly"} }))
	require.True(t, enabled.GetEnabled(), "%v", enabled.GetResults())
	assert.Equal(t, []string{"0 7 * * 1"}, enabled.GetResults()[0].GetActivation().GetSchedule().GetCron())

	// The declaration is edited: the row's projection follows it, the own
	// schedule does not move.
	env.saveWorkflow(t, "triage", `name: triage
triggers:
  - name: nightly
    schedule: {cron: "0 22 * * *", timezone: Europe/Paris}
    prompt: x
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`)
	reconciler := triggers.NewReconciler(triggers.NewStores(env.repo),
		triggers.LaunchWorkflows{Repo: env.deps.Repo}, env.backend)
	_, err = reconciler.ReconcileAll(env.ctx)
	require.NoError(t, err)
	stored = env.storedTrigger(t, got.GetId())
	assert.Contains(t, string(stored.Config), "0 22 * * *")
	effective, err = stored.ScheduleConfig()
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, effective.Cron)
	assert.Equal(t, "America/New_York", effective.Timezone)

	// Cleared, it follows the declaration as it now is.
	current, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: got.GetId()}))
	require.NoError(t, err)
	cleared, err := env.update(t, current.Msg.GetTrigger(), func(d *reliantv1.TriggerDefinition) { d.ClearOwnSchedule = true })
	require.NoError(t, err)
	assert.Nil(t, cleared.GetOwnSchedule())
	assert.Nil(t, cleared.GetDeclaredSchedule())
	assert.Equal(t, []string{"0 22 * * *"}, cleared.GetSchedule().GetCron())
	assert.Equal(t, "Europe/Paris", cleared.GetSchedule().GetTimezone())
}

func TestActivationOwnScheduleRefusals(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env, _ := setupInboundTriggerTest(t)
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	scheduled := env.create(t, env.activation("nightly", nil))
	hook := env.create(t, env.activation("hook", nil))
	inline := env.create(t, env.definition(nil))
	own := func(s *reliantv1.ActivationSchedule) func(*reliantv1.TriggerDefinition) {
		return func(d *reliantv1.TriggerDefinition) { d.OwnSchedule = s }
	}
	daily := &reliantv1.ActivationSchedule{Cron: []string{"0 7 * * *"}}

	for name, tc := range map[string]struct {
		trigger *reliantv1.Trigger
		change  func(*reliantv1.TriggerDefinition)
		want    string
	}{
		"not a schedule":  {hook, own(daily), "only to an activation of a workflow's declared schedule trigger"},
		"clear a webhook": {hook, func(d *reliantv1.TriggerDefinition) { d.ClearOwnSchedule = true }, "only to an activation"},
		"declares none":   {inline, own(daily), "only to an activation of a workflow's declared schedule trigger"},
		"invalid cron":    {scheduled, own(&reliantv1.ActivationSchedule{Cron: []string{"0 25 * * *"}}), "cron: invalid expression"},
		"six fields":      {scheduled, own(&reliantv1.ActivationSchedule{Cron: []string{"0 0 7 * * *"}}), "cron: want 5 fields"},
		"too often": {scheduled, own(&reliantv1.ActivationSchedule{Interval: proto.String("5s")}),
			"interval: must be at least 1m0s"},
		"unknown zone": {scheduled, own(&reliantv1.ActivationSchedule{Cron: daily.Cron, Timezone: "Mars/Olympus"}), "timezone: unknown IANA time zone"},
		"empty":        {scheduled, own(&reliantv1.ActivationSchedule{}), "at least one cron expression or an interval"},
		"set and clear": {scheduled, func(d *reliantv1.TriggerDefinition) { d.OwnSchedule, d.ClearOwnSchedule = daily, true },
			"mutually exclusive"},
	} {
		_, err := env.update(t, tc.trigger, tc.change)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(svcerr.ToConnect(err)), name)
		assert.Nil(t, env.storedTrigger(t, tc.trigger.GetId()).OwnSchedule, name)
	}
}

// The agent's tool: a new time or other days needs no card under the default
// policy, unattended included; running more often than now and more than
// daily does.
func TestAgentActivationOwnScheduleApproval(t *testing.T) {
	testkit.Slow(t, "DB-backed activation approval policy")
	t.Parallel()

	env := setupTriggerTest(t)
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	env.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
	machine, message := env.daemonID, "Run nightly checks"
	created, err := env.svc.ManageActivation(env.ctx, env.userID, tools.ToolCreateTriggerActivation, tools.ActivationParams{
		Name: "nightly", Workflow: "triage", WorkflowTrigger: "nightly", ProjectID: env.projectID, MachineID: &machine, Message: &message}, "")
	require.NoError(t, err)
	require.NotNil(t, created.Schedule)
	assert.False(t, created.HasOwnSchedule)
	env.setApprovalMode(t, nil, automationpolicy.ApprovalOnCapabilityChange)

	set := func(cron ...string) tools.ActivationParams {
		return tools.ActivationParams{TriggerID: created.ID, OwnSchedule: &tools.ActivationScheduleParams{Cron: cron}}
	}
	unattended := automationpolicy.WithExecution(env.ctx, automationpolicy.Execution{Unattended: true})
	for _, cron := range []string{"0 7 * * *", "0 7 * * 1", "30 18 * * 1-5"} {
		summary, err := env.svc.ManageActivation(unattended, env.userID, tools.ToolUpdateTriggerActivation, set(cron), "")
		require.NoError(t, err, cron)
		assert.True(t, summary.HasOwnSchedule)
		assert.Equal(t, []string{cron}, summary.Schedule.Cron)
		assert.Equal(t, "America/New_York", summary.Schedule.Timezone)
		assert.Equal(t, []string{"0 9 * * *"}, summary.DeclaredSchedule.Cron)
	}

	hourly := set("0 * * * *")
	card, err := env.svc.PrepareActivation(env.ctx, env.userID, tools.ToolUpdateTriggerActivation, hourly)
	require.NoError(t, err)
	require.True(t, card.CardRequired)
	assert.Contains(t, card.Reason, "frequency:up to 168 runs a week")
	assert.Contains(t, card.Title, "0 * * * *")
	_, err = env.svc.ManageActivation(env.ctx, env.userID, tools.ToolUpdateTriggerActivation, hourly, "")
	require.ErrorContains(t, err, tools.ApprovalRequiredMessage)
	_, err = env.svc.ManageActivation(env.ctx, env.userID, tools.ToolUpdateTriggerActivation, hourly, card.Hash)
	require.NoError(t, err)

	// Slower, and then back to the declaration (daily), need none.
	for _, p := range []tools.ActivationParams{set("0 */2 * * *"), {TriggerID: created.ID, ClearOwnSchedule: true}} {
		summary, err := env.svc.ManageActivation(unattended, env.userID, tools.ToolUpdateTriggerActivation, p, "")
		require.NoError(t, err)
		assert.Equal(t, p.OwnSchedule != nil, summary.HasOwnSchedule)
	}

	// Pausing takes no schedule change with it.
	_, err = env.svc.PrepareActivation(env.ctx, env.userID, tools.ToolPauseTrigger, set("0 7 * * *"))
	require.ErrorContains(t, err, "only accepts trigger_id")
}
