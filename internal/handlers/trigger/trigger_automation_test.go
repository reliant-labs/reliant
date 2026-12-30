// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

func (e *triggerTestEnv) createNamed(t *testing.T, name string) string {
	t.Helper()
	resp, err := e.svc.CreateTrigger(e.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{
		Trigger: e.definition(func(d *reliantv1.TriggerDefinition) { d.Name = name }),
	}))
	require.NoError(t, err)
	return resp.Msg.GetTrigger().GetId()
}

func (e *triggerTestEnv) stored(t *testing.T) (string, error) {
	return e.tokens.GetAutomationToken(e.ctx, e.userID, e.daemonID)
}

func TestTriggerCreateMintsDaemonBoundResumeToken(t *testing.T) {
	env := setupTriggerTest(t)
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	cp := &fakeControlPlaneClient{}
	env.configure(t, func(d *Deps) { d.ControlPlane = cp })

	env.createNamed(t, "a")

	require.Len(t, cp.mints, 1)
	assert.Equal(t, mintCall{JWT: "jwt-1", DaemonID: env.daemonID, Name: automationcred.KeyName(env.daemonID)}, cp.mints[0])
	got, err := env.stored(t)
	require.NoError(t, err)
	assert.Equal(t, "rlat_resume_"+env.daemonID, got)

	// Never visible as a provider credential.
	all, err := db.TestAccounts(t, env.repo).ListProviderAccounts(env.ctx, env.userID)
	require.NoError(t, err)
	assert.Empty(t, all)
}

// Two machines' tokens never share a name: the control plane rotates by name,
// so the second mint would revoke the first machine's token.
func TestTriggerCreateMintsEachMachineItsOwnTokenName(t *testing.T) {
	env := setupTriggerTest(t)
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	cp := &fakeControlPlaneClient{}
	env.configure(t, func(d *Deps) { d.ControlPlane = cp })
	second := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(env.ctx, &db.Daemon{ID: second, UserID: env.userID}))

	env.createNamed(t, "a")
	env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Name, d.DaemonId = "b", second }))
	// Saving again on the first machine replaces that machine's token only.
	env.createNamed(t, "c")

	require.Len(t, cp.mints, 3)
	assert.Equal(t, []string{env.daemonID, second, env.daemonID}, []string{cp.mints[0].DaemonID, cp.mints[1].DaemonID, cp.mints[2].DaemonID})
	assert.NotEqual(t, cp.mints[0].Name, cp.mints[1].Name)
	assert.Equal(t, cp.mints[0].Name, cp.mints[2].Name)
}

// A self-hosted machine is never asleep and cannot be woken, so it gets no
// token; one whose type is not known yet gets one.
func TestTriggerCreateMintsOnlyForAMachineATokenCanWake(t *testing.T) {
	for name, tc := range map[string]struct {
		daemonType *string
		mints      int
	}{
		"cloud":       {ptr.Of("managed"), 1},
		"self-hosted": {ptr.Of("self_hosted"), 0},
		"external":    {ptr.Of("external"), 0},
		"unknown":     {nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			env := setupTriggerTest(t)
			auth.SetUserJWT(env.userID, "jwt-1")
			t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
			cp := &fakeControlPlaneClient{}
			env.configure(t, func(d *Deps) { d.ControlPlane = cp })
			require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(env.ctx, &db.Daemon{ID: env.daemonID, UserID: env.userID, DaemonType: tc.daemonType}))
			env.createNamed(t, "a")
			assert.Len(t, cp.mints, tc.mints)
		})
	}
}

func TestTriggerCreateSelfHostedMintsNothing(t *testing.T) {
	env := setupTriggerTest(t) // no control-plane client
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	env.createNamed(t, "a")
	_, err := env.stored(t)
	assert.Error(t, err, "no token is stored without a control plane")
}

func TestTriggerCreateSurvivesMintFailure(t *testing.T) {
	env := setupTriggerTest(t)
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	env.configure(t, func(d *Deps) { d.ControlPlane = &fakeControlPlaneClient{mintErr: errors.New("unknown scope")} })
	id := env.createNamed(t, "a") // must not fail
	tr, err := store.GetTrigger(env.ctx, env.repo.ORM(), id)
	require.NoError(t, err)
	assert.True(t, tr.Enabled)
}

func TestTriggerRevokesOnlyWhenNoEnabledTriggerRemains(t *testing.T) {
	env := setupTriggerTest(t)
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	cp := &fakeControlPlaneClient{}
	env.configure(t, func(d *Deps) { d.ControlPlane = cp })

	first := env.createNamed(t, "a")
	second := env.createNamed(t, "b")

	_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: first, Enabled: false}))
	require.NoError(t, err)
	assert.Empty(t, cp.revokes, "another enabled trigger still names the daemon")

	_, err = env.svc.DeleteTrigger(env.ctx, connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: second}))
	require.NoError(t, err)
	assert.Equal(t, []string{env.daemonID}, cp.revokes)
	_, err = env.stored(t)
	assert.Error(t, err, "the stored token is forgotten with the revoke")
}

func TestTriggerDisableRevokes(t *testing.T) {
	env := setupTriggerTest(t)
	auth.SetUserJWT(env.userID, "jwt-1")
	t.Cleanup(func() { auth.SetUserJWT(env.userID, "") })
	cp := &fakeControlPlaneClient{}
	env.configure(t, func(d *Deps) { d.ControlPlane = cp })
	id := env.createNamed(t, "a")

	_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: id, Enabled: false}))
	require.NoError(t, err)
	assert.Equal(t, []string{env.daemonID}, cp.revokes)

	_, err = env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: id, Enabled: true}))
	require.NoError(t, err)
	assert.Len(t, cp.mints, 2, "re-enabling mints again")
	_ = core.TriggerKindSchedule
}
