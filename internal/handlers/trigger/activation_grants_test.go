// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// ownSessionEnv is an owner whose approvals setting asks for no card, signed in
// elsewhere: this process holds a session of theirs that is not the run's.
type ownSessionEnv struct {
	*triggerTestEnv
	cp  *fakeControlPlaneClient
	run context.Context // an unattended run with no session of its own
	p   tools.ActivationParams
}

func newOwnSessionEnv(t *testing.T) *ownSessionEnv {
	t.Helper()
	e, p := securityActivation(t)
	cp := &fakeControlPlaneClient{}
	e.configure(t, func(d *Deps) { d.ControlPlane = cp })
	require.NoError(t, store.NewSettingExtStore(e.repo.ORM()).UpsertSetting(e.ctx, &db.Setting{
		ID: uuid.NewString(), UserID: e.userID, Key: automationpolicy.ApprovalSettingKey, Value: string(automationpolicy.ApprovalNever)}))
	auth.SetUserJWT(e.userID, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(e.userID, "") })
	run := automationpolicy.WithExecution(auth.WithRunSession(e.ctx, e.userID, ""), automationpolicy.Execution{Unattended: true})
	return &ownSessionEnv{triggerTestEnv: e, cp: cp, run: run, p: p}
}

func (e *ownSessionEnv) create(t *testing.T, ctx context.Context) (tools.TriggerSummary, error) {
	t.Helper()
	e.p.Name = uuid.NewString() // unique in its project
	return e.svc.ManageActivation(ctx, e.userID, tools.ToolCreateTriggerActivation, e.p, "")
}

func (e *ownSessionEnv) machine(t *testing.T, kind string) string {
	t.Helper()
	id := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).UpsertDaemon(e.ctx, &db.Daemon{ID: id, UserID: e.userID, DaemonType: ptr.Of(kind)}))
	return id
}

func (e *ownSessionEnv) hasToken(t *testing.T, daemonID string) bool {
	t.Helper()
	token, err := e.tokens.GetAutomationToken(e.ctx, e.userID, daemonID)
	if svcerr.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return token != ""
}

// A create that needs a token is refused whole, though the owner is signed in
// elsewhere. With a token already held, or on a machine that needs none, or
// with a session of the run's own, it applies.
func TestUnattendedActivationNeverUsesAnotherRunsSession(t *testing.T) {
	testkit.Slow(t, "DB-backed activation changes")
	e := newOwnSessionEnv(t)

	_, err := e.create(t, e.run)
	require.ErrorContains(t, err, "has no wake token yet")
	require.Empty(t, e.cp.mints)
	rows, err := store.ListTriggersForUser(e.ctx, e.repo.ORM(), core.TriggerFilters{UserID: e.userID})
	require.NoError(t, err)
	require.Empty(t, rows, "refused before anything is written")

	require.NoError(t, e.tokens.SetAutomationToken(e.ctx, e.userID, e.daemonID, "held"))
	_, err = e.create(t, e.run)
	require.NoError(t, err)
	require.Empty(t, e.cp.mints)

	local := e.machine(t, "self_hosted")
	e.p.MachineID = &local
	_, err = e.create(t, e.run)
	require.NoError(t, err)

	cloud := e.machine(t, "managed")
	e.p.MachineID = &cloud
	_, err = e.create(t, e.run)
	require.ErrorContains(t, err, cloud)
	own := automationpolicy.WithExecution(auth.WithRunSession(e.ctx, e.userID, "its-own"), automationpolicy.Execution{Unattended: true})
	_, err = e.create(t, own)
	require.NoError(t, err)
	require.Len(t, e.cp.mints, 1)
	require.Equal(t, "its-own", e.cp.mints[0].JWT)
}

// A pool needs a token for every member: placement may wake any of them.
func TestUnattendedPoolActivationNeedsATokenPerMember(t *testing.T) {
	testkit.Slow(t, "DB-backed activation changes")
	e := newOwnSessionEnv(t)
	second := e.machine(t, "managed")
	pool := e.addPool(t, "pipeline", e.daemonID, second)
	e.p.MachineID, e.p.MachinePoolID = nil, &pool.ID
	require.NoError(t, e.tokens.SetAutomationToken(e.ctx, e.userID, e.daemonID, "held"))

	_, err := e.create(t, e.run)
	require.ErrorContains(t, err, second)
	require.ErrorContains(t, err, "has no wake token yet")
	rows, err := store.ListTriggersForUser(e.ctx, e.repo.ORM(), core.TriggerFilters{UserID: e.userID})
	require.NoError(t, err)
	require.Empty(t, rows)

	require.NoError(t, e.tokens.SetAutomationToken(e.ctx, e.userID, second, "held-too"))
	_, err = e.create(t, e.run)
	require.NoError(t, err)
	require.Empty(t, e.cp.mints)
}

// Moving a trigger off the machine whose token only it uses would leave the
// token live, so it is refused; with another trigger there it applies.
func TestUnattendedMoveThatLeavesATokenIsRefused(t *testing.T) {
	testkit.Slow(t, "DB-backed activation changes")
	e := newOwnSessionEnv(t)
	created, err := e.create(t, e.ctx)
	require.NoError(t, err)
	local := e.machine(t, "self_hosted")
	move := tools.ActivationParams{TriggerID: created.ID, MachineID: &local}

	_, err = e.svc.ManageActivation(e.run, e.userID, tools.ToolUpdateTriggerActivation, move, "")
	require.ErrorContains(t, err, "ends the use of the wake token")
	saved, err := store.GetTrigger(e.ctx, e.repo.ORM(), created.ID)
	require.NoError(t, err)
	require.Equal(t, e.daemonID, saved.DaemonID)
	require.True(t, e.hasToken(t, e.daemonID))

	_, err = e.create(t, e.ctx)
	require.NoError(t, err)
	_, err = e.svc.ManageActivation(e.run, e.userID, tools.ToolUpdateTriggerActivation, move, "")
	require.NoError(t, err)
	require.True(t, e.hasToken(t, e.daemonID), "the other trigger still uses it")
	require.Empty(t, e.cp.revokes)
}

// A pause always applies. It forgets the token here and says that it is still
// valid at the control plane; the owner's own pause revokes it and says
// nothing.
func TestUnattendedPauseAppliesAndNamesTheTokenLeft(t *testing.T) {
	testkit.Slow(t, "DB-backed activation changes")
	e := newOwnSessionEnv(t)
	created, err := e.create(t, e.ctx)
	require.NoError(t, err)
	p := tools.ActivationParams{TriggerID: created.ID}

	paused, err := e.svc.ManageActivation(e.run, e.userID, tools.ToolPauseTrigger, p, "")
	require.NoError(t, err)
	require.False(t, paused.Enabled)
	require.Contains(t, paused.Notice, e.daemonID)
	require.Contains(t, paused.Notice, "Settings > Access tokens")
	require.Empty(t, e.cp.revokes)
	require.False(t, e.hasToken(t, e.daemonID))

	// Editing it while paused touches no token, whoever left one.
	require.NoError(t, e.tokens.SetAutomationToken(e.ctx, e.userID, e.daemonID, "left"))
	message := "changed"
	_, err = e.svc.ManageActivation(e.run, e.userID, tools.ToolUpdateTriggerActivation, tools.ActivationParams{TriggerID: created.ID, Message: &message}, "")
	require.NoError(t, err)

	// Enabling it again needs a new token.
	require.NoError(t, e.tokens.DeleteAutomationToken(e.ctx, e.userID, e.daemonID))
	_, err = e.svc.ManageActivation(e.run, e.userID, tools.ToolEnableTrigger, p, "")
	require.ErrorContains(t, err, "has no wake token yet")

	_, err = e.svc.ManageActivation(e.ctx, e.userID, tools.ToolEnableTrigger, p, "")
	require.NoError(t, err)
	paused, err = e.svc.ManageActivation(e.ctx, e.userID, tools.ToolPauseTrigger, p, "")
	require.NoError(t, err)
	require.Empty(t, paused.Notice)
	require.Equal(t, []string{e.daemonID}, e.cp.revokes)
}
