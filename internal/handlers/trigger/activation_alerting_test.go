// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// agentAlertingEnv is an owner whose agent turns an alerting automation on and
// off with the activation tools, no card asked for.
type agentAlertingEnv struct {
	*triggerTestEnv
	alerting *fakeAlerting
	cp       *fakeControlPlaneClient
}

func newAgentAlertingEnv(t *testing.T) *agentAlertingEnv {
	t.Helper()
	testkit.Slow(t, "DB-backed activation changes")
	env, fa := setupAlertingTest(t)
	cp := &fakeControlPlaneClient{}
	env.configure(t, func(d *Deps) { d.ControlPlane = cp })
	require.NoError(t, store.NewSettingExtStore(env.repo.ORM()).UpsertSetting(env.ctx, &db.Setting{
		ID: uuid.NewString(), UserID: env.userID, Key: automationpolicy.ApprovalSettingKey, Value: string(automationpolicy.ApprovalNever)}))
	auth.SetUserJWT(env.userID, "session")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	return &agentAlertingEnv{triggerTestEnv: env, alerting: fa, cp: cp}
}

func (e *agentAlertingEnv) act(operation string, p tools.ActivationParams) (tools.TriggerSummary, error) {
	return e.svc.ManageActivation(e.ctx, e.userID, operation, p, "")
}

func (e *agentAlertingEnv) create() (tools.TriggerSummary, error) {
	return e.act(tools.ToolCreateTriggerActivation, tools.ActivationParams{Name: "oncall", Workflow: "oncall", WorkflowTrigger: "alerts",
		ProjectID: e.projectID, MachineID: &e.daemonID})
}

func (e *agentAlertingEnv) stored(t *testing.T, id string) *core.Trigger {
	t.Helper()
	got, err := store.GetTrigger(e.ctx, e.repo.ORM(), id)
	require.NoError(t, err)
	return got
}

func (e *agentAlertingEnv) tokenHeld(t *testing.T) bool {
	t.Helper()
	return e.tokenHeldFor(t, e.daemonID)
}

func (e *agentAlertingEnv) tokenHeldFor(t *testing.T, daemonID string) bool {
	t.Helper()
	token, err := e.tokens.GetAutomationToken(e.ctx, e.userID, daemonID)
	if svcerr.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return token != ""
}

// said is what the agent reads about a change that did not finish.
func said(t *testing.T, err error) string {
	t.Helper()
	var outcome *tools.ActivationOutcome
	require.ErrorAs(t, err, &outcome)
	assert.NotContains(t, outcome.Text, "control plane down", "the cause stays server-side")
	return outcome.Text
}

// What triggers.Alerting.Provision returns when the control plane is away.
var errNotConnected = svcerr.WithCause(svcerr.Unavailable("could not connect your organization's alerts right now; try again"), errors.New("control plane down"))

func TestAgentTurningAnAlertingAutomationOnAndOffConnectsAtOnce(t *testing.T) {
	e := newAgentAlertingEnv(t)
	created, err := e.create()
	require.NoError(t, err)
	assert.Equal(t, []string{created.ID}, e.alerting.provisioned)
	id := tools.ActivationParams{TriggerID: created.ID}

	_, err = e.act(tools.ToolPauseTrigger, id)
	require.NoError(t, err)
	assert.Equal(t, []string{created.ID}, e.alerting.retired)

	got, err := e.act(tools.ToolEnableTrigger, id)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Equal(t, []string{created.ID, created.ID}, e.alerting.provisioned)
}

func TestAgentResumeThatCannotConnectIsSwitchedOffAgain(t *testing.T) {
	e := newAgentAlertingEnv(t)
	created, err := e.create()
	require.NoError(t, err)
	id := tools.ActivationParams{TriggerID: created.ID}
	_, err = e.act(tools.ToolPauseTrigger, id)
	require.NoError(t, err)
	require.False(t, e.tokenHeld(t))

	e.alerting.err, e.cp.mints, e.cp.revokes = errNotConnected, nil, nil
	_, err = e.act(tools.ToolEnableTrigger, id)
	assert.Equal(t, "The automation was switched off again because it could not be connected to your alerts: "+
		"could not connect your organization's alerts right now; try again.", said(t, err))
	assert.False(t, e.stored(t, created.ID).Enabled)
	assert.Len(t, e.cp.mints, 1, "the wake token's step ran")
	assert.Equal(t, []string{e.daemonID}, e.cp.revokes, "and was given back")
	assert.False(t, e.tokenHeld(t))
	changes, err := store.TriggerChanges(e.ctx, e.repo.ORM(), e.userID, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "pause", changes[0].Operation, "the history shows it")
}

// failingUndo refuses to switch a trigger off outside the change's own
// transaction, as a database that went away would.
type failingUndo struct{ TriggerWrites }

func (f failingUndo) EnableTrigger(ctx context.Context, id string, enabled bool) error {
	if !enabled {
		return errors.New("database went away")
	}
	return f.TriggerWrites.EnableTrigger(ctx, id, enabled)
}

func TestAgentResumeThatCannotBeUndoneAsksForAPerson(t *testing.T) {
	e := newAgentAlertingEnv(t)
	created, err := e.create()
	require.NoError(t, err)
	id := tools.ActivationParams{TriggerID: created.ID}
	_, err = e.act(tools.ToolPauseTrigger, id)
	require.NoError(t, err)

	e.alerting.err = errNotConnected
	e.configure(t, func(d *Deps) { d.TriggerWrites = failingUndo{d.TriggerWrites} })
	_, err = e.act(tools.ToolEnableTrigger, id)
	text := said(t, err)
	assert.Contains(t, text, "The automation is on but not connected to your alerts, and it could not be switched off again")
	assert.Contains(t, text, "ask a person to check")
	assert.NotContains(t, text, "database went away")
	assert.True(t, e.stored(t, created.ID).Enabled)
	assert.True(t, e.tokenHeld(t), "a trigger that is on keeps its wake token")
}

func TestAgentCreateThatCannotConnectLeavesNothing(t *testing.T) {
	e := newAgentAlertingEnv(t)
	e.alerting.err = errNotConnected
	_, err := e.create()
	assert.Contains(t, said(t, err), "The automation was not created because it could not be connected to your alerts")
	assert.Empty(t, e.storedTriggers(t))
	assert.False(t, e.tokenHeld(t))
}

// poolOfTwo is a pool of the env's machine and a second cloud machine, and the
// activation that runs on it.
func (e *agentAlertingEnv) poolOfTwo(t *testing.T) (second string, p tools.ActivationParams) {
	t.Helper()
	second = uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).UpsertDaemon(e.ctx, &db.Daemon{ID: second, UserID: e.userID, DaemonType: ptr.Of("managed")}))
	pool := e.addPool(t, "pipeline", e.daemonID, second)
	return second, tools.ActivationParams{Name: "oncall-pool", Workflow: "oncall", WorkflowTrigger: "alerts",
		ProjectID: e.projectID, MachinePoolID: &pool.ID}
}

// A pool activation has a wake token per member, so each is given back.
func TestAgentPoolCreateThatCannotConnectGivesBackEveryMembersToken(t *testing.T) {
	e := newAgentAlertingEnv(t)
	second, p := e.poolOfTwo(t)

	e.alerting.err = errNotConnected
	_, err := e.act(tools.ToolCreateTriggerActivation, p)
	assert.Contains(t, said(t, err), "The automation was not created")
	assert.Empty(t, e.storedTriggers(t))
	assert.Len(t, e.cp.mints, 2, "every member's token was minted")
	assert.ElementsMatch(t, []string{e.daemonID, second}, e.cp.revokes)
	assert.False(t, e.tokenHeld(t))
	assert.False(t, e.tokenHeldFor(t, second))
}

func TestAgentPoolResumeThatCannotConnectGivesBackUnusedTokens(t *testing.T) {
	e := newAgentAlertingEnv(t)
	second, p := e.poolOfTwo(t)
	created, err := e.act(tools.ToolCreateTriggerActivation, p)
	require.NoError(t, err)
	id := tools.ActivationParams{TriggerID: created.ID}
	_, err = e.act(tools.ToolPauseTrigger, id)
	require.NoError(t, err)
	// Another automation that is on uses the first member.
	_, err = e.create()
	require.NoError(t, err)

	e.alerting.err, e.cp.mints, e.cp.revokes = errNotConnected, nil, nil
	_, err = e.act(tools.ToolEnableTrigger, id)
	assert.Contains(t, said(t, err), "The automation was switched off again")
	assert.False(t, e.stored(t, created.ID).Enabled)
	assert.Len(t, e.cp.mints, 2)
	assert.Equal(t, []string{second}, e.cp.revokes)
	assert.False(t, e.tokenHeldFor(t, second))
	assert.True(t, e.tokenHeld(t), "the other automation still needs it")
}

// An edit of an automation that is on: like the app's, it is kept and the
// automation stays on. What became of its connection is not known, so the
// answer promises nothing about it.
func TestAgentEditThatCannotReconnectStaysOn(t *testing.T) {
	e := newAgentAlertingEnv(t)
	created, err := e.create()
	require.NoError(t, err)

	e.alerting.err = errNotConnected
	message := "Triage it well."
	_, err = e.act(tools.ToolUpdateTriggerActivation, tools.ActivationParams{TriggerID: created.ID, Message: &message})
	assert.Equal(t, "The change was saved and the automation is still on, but its connection to your alerts could not be updated: "+
		"could not connect your organization's alerts right now; try again. "+
		"Until that works it may get no alerts, or alerts as they were set before. Update the automation again to retry.", said(t, err))
	got := e.stored(t, created.ID)
	assert.True(t, got.Enabled)
	assert.Equal(t, message, got.Message)
	assert.Empty(t, e.alerting.retired)
	assert.True(t, e.tokenHeld(t))
}

// Every effect runs, whatever fails before it, and connecting runs last.
func TestActivationEffectsAllRun(t *testing.T) {
	var ran []string
	step := func(name string, err error) func(context.Context) error {
		return func(context.Context) error { ran = append(ran, name); return err }
	}
	e := &activationEffects{pending: []func(context.Context) error{step("sync", errors.New("temporal is away")), step("token", nil)}, connect: step("connect", nil)}
	require.ErrorContains(t, e.run(t.Context()), "external reconciliation failed")
	assert.Equal(t, []string{"sync", "token", "connect"}, ran)

	ran, e.connect = nil, step("connect", errNotConnected)
	require.ErrorIs(t, e.run(t.Context()), errNotConnected)
	assert.Equal(t, []string{"sync", "token", "connect"}, ran)
}
