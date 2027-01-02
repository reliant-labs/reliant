// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// runRow is the run's row as the checks read it.
type runRow struct {
	status core.WorkflowStatus
	err    error
}

func (r *runRow) LoadWorkflow(_ context.Context, id string) (*core.Workflow, error) {
	if r.err != nil {
		return nil, r.err
	}
	return &core.Workflow{ID: id, Status: r.status}, nil
}

// pausingRouter pauses the run while the check asks whether its machine is up.
type pausingRouter struct {
	*machineStateRouter
	run *runRow
}

func (r *pausingRouter) IsDaemonOnline(ctx context.Context, userID string, sel *toolexec.DaemonSelector) (bool, error) {
	r.run.status = db.Paused()
	return r.machineStateRouter.IsDaemonOnline(ctx, userID, sel)
}

// A paused run's check wakes no machine, does not say the chat waits for one,
// and does not end the run over it.
func TestPreflightDaemonCheck_WhilePaused(t *testing.T) {
	t.Parallel()
	up := toolexec.MachineState{DaemonID: "d1", Exists: true}
	check := func(t *testing.T, router toolexec.DaemonRouter, run *runRow, in PreflightDaemonCheckInput) (PreflightDaemonCheckOutput, *markerRepo, error) {
		a, repo, chatID := newWaitFixture(t, false, router)
		in.ChatID = chatID
		out, err := runPreflight(t, a.WithRuns(run), in)
		return out, repo, err
	}
	newRouter := func(state toolexec.MachineState) *machineStateRouter {
		return &machineStateRouter{waitFakeRouter: &waitFakeRouter{wakeErr: toolexec.ErrDaemonPending}, state: state}
	}

	for name, tc := range map[string]struct {
		state   toolexec.MachineState
		in      PreflightDaemonCheckInput
		waiting bool
	}{
		"machine off":      {state: up, in: PreflightDaemonCheckInput{WaitSeconds: 60}, waiting: true},
		"machine removed":  {in: PreflightDaemonCheckInput{WaitSeconds: 60}, waiting: true},
		"wait used up":     {state: up, in: PreflightDaemonCheckInput{WaitSeconds: 60, Final: true, WaitBudgetSeconds: 600}},
		"continuing a run": {state: up, in: PreflightDaemonCheckInput{WaitSeconds: 60, RunResume: true}, waiting: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			router := newRouter(tc.state)
			out, repo, err := check(t, router, &runRow{status: db.Paused()}, tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.waiting, out.Waiting)
			assert.Equal(t, !tc.waiting, out.WithoutMachine)
			assert.False(t, out.DaemonAvailable)
			assert.Zero(t, router.wakeCalls.Load())
			assert.NotContains(t, repo.got(), true)
		})
	}

	t.Run("paused while it looked", func(t *testing.T) {
		t.Parallel()
		run := &runRow{status: db.Active()}
		router := &pausingRouter{machineStateRouter: newRouter(up), run: run}
		out, _, err := check(t, router, run, PreflightDaemonCheckInput{WaitSeconds: 60})
		require.NoError(t, err)
		assert.True(t, out.Waiting)
		assert.Zero(t, router.wakeCalls.Load())
	})
	t.Run("machine up", func(t *testing.T) {
		t.Parallel()
		router := newRouter(up)
		router.online.Store(true)
		out, _, err := check(t, router, &runRow{status: db.Paused()}, PreflightDaemonCheckInput{WaitSeconds: 60})
		require.NoError(t, err)
		assert.True(t, out.DaemonAvailable)
	})
	t.Run("not paused, it wakes", func(t *testing.T) {
		t.Parallel()
		router := newRouter(up)
		out, repo, err := check(t, router, &runRow{status: db.Active()}, PreflightDaemonCheckInput{})
		require.NoError(t, err)
		assert.True(t, out.Waiting)
		assert.EqualValues(t, 1, router.wakeCalls.Load())
		assert.Equal(t, []bool{true}, repo.got())
	})
	t.Run("a row that cannot be read wakes nothing", func(t *testing.T) {
		t.Parallel()
		router := newRouter(up)
		_, _, err := check(t, router, &runRow{err: errors.New("down")}, PreflightDaemonCheckInput{})
		require.Error(t, err)
		assert.Zero(t, router.wakeCalls.Load())
	})
}

// A paused run's requirements are checked without its absent machine, and its
// connections as ever.
func TestPreflightRequirements_WhilePaused(t *testing.T) {
	t.Parallel()
	away := &toolexec.TransportError{Code: "DAEMON_EXECUTION_ERROR", NotDispatched: true, DaemonID: "d1", Detail: "restarting"}
	in := func(final bool, integrations ...string) PreflightRequirementsInput {
		return PreflightRequirementsInput{ChatID: "chat1", WorkflowID: "run", Tools: []string{"git"}, Integrations: integrations, MachineWait: true, Final: final,
			DaemonSelector: &toolexec.DaemonSelector{ID: "d1"}}
	}
	for name, final := range map[string]bool{"first look": false, "wait used up": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var marks machineMarks
			a := newRequirementsActivity(requirementsStore{}, &fakeProbeMachine{err: away}, nil).
				WithDaemonRouter(&awayRouter{}).WithMachineMarker(&marks).WithRuns(&runRow{status: db.Paused()})
			out, err := a.Execute(context.Background(), in(final))
			require.NoError(t, err)
			assert.False(t, out.Waiting)
			assert.NotContains(t, marks, true)
		})
	}
	t.Run("a missing connection still fails it", func(t *testing.T) {
		t.Parallel()
		a := newRequirementsActivity(requirementsStore{}, &fakeProbeMachine{err: away}, &fakeConnections{}).
			WithDaemonRouter(&awayRouter{}).WithRuns(&runRow{status: db.Paused()})
		_, err := a.Execute(context.Background(), in(false, "slack"))
		require.ErrorContains(t, err, "slack")
	})
}
