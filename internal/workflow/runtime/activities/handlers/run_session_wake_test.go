// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ownSession is what the control plane of these tests accepts from a run.
const ownSession = "its-own"

// newAPIRunHarness is newAutomationHarness for a run started through the API
// without a message, while another run of its owner left a session in this
// process. The control plane accepts the run's own session only.
func newAPIRunHarness(t *testing.T) *automationHarness {
	t.Helper()
	h := newAutomationHarnessWithChat(t, core.TriggerEventKindAgentStartRun, func(c *db.Chat) {
		c.LaunchKind = string(core.TriggerEventKindAgentStartRun)
	})
	h.cp.token = ownSession
	auth.SetUserJWT(h.userID, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(h.userID, "") })
	return h
}

// The run's start already asked for its machine, but the machine is not
// attached yet, and its record may still say it sleeps. The check then asks
// again, with the session the run holds, and waits.
func TestPreflight_AnAPIRunWaitsForTheMachineItsStartWoke(t *testing.T) {
	t.Parallel()
	for name, mirrored := range map[string]bool{"the record still says asleep": false, "the record says up, not attached": true} {
		t.Run(name, func(t *testing.T) {
			h := newAPIRunHarness(t)
			if mirrored {
				h.markReady(t)
			}

			out, err := h.check(t, PreflightDaemonCheckInput{UserJWT: ownSession})
			require.NoError(t, err)
			assert.True(t, out.Waiting)
			assert.Equal(t, []string{ownSession}, h.cp.presented())

			if !mirrored {
				h.markReady(t)
			}
			h.attach(t)
			out, err = h.check(t, PreflightDaemonCheckInput{UserJWT: ownSession})
			require.NoError(t, err)
			assert.True(t, out.DaemonAvailable)
			assert.Len(t, h.cp.presented(), 1, "a machine that is up is not woken")
		})
	}
}

// Without a session the control plane takes, such a run cannot wake its
// machine. It says what to do about it, names neither a token nor a trigger,
// and waits for the machine: its chat is queued.
func TestPreflight_AnAPIRunWithoutAUsableSessionSaysWhatToDo(t *testing.T) {
	t.Parallel()
	expired := hydrationJWT("owner", time.Now().Add(-time.Minute))
	for name, tc := range map[string]struct {
		session   string
		presented []string
	}{
		"none":    {"", nil},
		"expired": {expired, nil},
		"refused": {"revoked", []string{"revoked"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newAPIRunHarness(t)

			_, err := h.check(t, PreflightDaemonCheckInput{UserJWT: tc.session})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "This run's machine is asleep and could not be woken for it. "+
				"Wake it on the machines page. This run starts again by itself as soon as your machine connects, so don't start it a second time")
			for _, wrong := range []string{"token", "trigger", "message", "daemon start"} {
				assert.NotContains(t, err.Error(), wrong)
			}
			assert.Equal(t, tc.presented, h.cp.presented())
			queued, err := store.ListChatsQueuedForMachine(context.Background(), h.repo.ORM(), h.userID, 10)
			require.NoError(t, err)
			require.Len(t, queued, 1)
			assert.Equal(t, h.chatID, queued[0].ChatID)
		})
	}
}

// What a chat's ended wait says comes next: its message is sent, or, for one
// that may hold none, its run starts again.
func TestQueuedNoteByWhatStartedTheChat(t *testing.T) {
	t.Parallel()
	for kind, want := range map[core.TriggerEventKind]string{
		"":                                 queuedForMachineNote,
		core.TriggerEventKindChatStart:     queuedForMachineNote,
		core.TriggerEventKindAgentStartRun: queuedRunNote,
		core.TriggerEventKindCLIRun:        queuedRunNote,
		core.TriggerEventKindManualRun:     queuedRunNote,
		core.TriggerEventKindBuilderTest:   queuedRunNote,
	} {
		assert.Equal(t, want, queuedNote(&db.Chat{LaunchKind: string(kind)}), kind)
	}
}

// A trigger's run wakes its machine with the token made for it, whatever
// session it holds.
func TestPreflight_ATriggersRunKeepsItsTokenFirst(t *testing.T) {
	t.Parallel()
	h := newAutomationHarness(t, core.TriggerEventKindSchedule)

	out, err := h.check(t, PreflightDaemonCheckInput{UserJWT: ownSession})
	require.NoError(t, err)
	assert.True(t, out.Waiting)
	assert.Equal(t, []string{"rlat_stored"}, h.cp.presented())
}

// workerDoor is the run-resume door as this worker finds it.
type workerDoor struct {
	err   error
	calls int
}

func (d *workerDoor) ResumeDaemonForRun(context.Context, string, string) (bool, error) {
	d.calls++
	return d.err == nil, d.err
}

// A run that goes on wakes its machine with the worker's own identity. Only
// where that is not possible does it use what a run at its start would: a
// trigger's token, else the session it holds.
func TestRunThatGoesOnUsesItsSessionOnlyWithoutTheWorkersIdentity(t *testing.T) {
	t.Parallel()
	unsupported := toolexec.ErrRunResumeUnsupported
	for name, tc := range map[string]struct {
		automation bool
		door       error
		session    string
		presented  []string
		woken      bool
	}{
		"the worker can":                      {session: ownSession, woken: true},
		"the worker cannot":                   {door: unsupported, session: ownSession, presented: []string{ownSession}, woken: true},
		"the worker cannot, no session":       {door: unsupported},
		"the worker cannot, a trigger's run":  {automation: true, door: unsupported, session: ownSession, presented: []string{"rlat_stored"}, woken: true},
		"the worker can, a trigger's run too": {automation: true, session: ownSession, woken: true},
	} {
		for _, activity := range []string{"resume wake", "preflight"} {
			t.Run(name+", "+activity, func(t *testing.T) {
				h := newAutomationHarness(t, core.TriggerEventKindSchedule)
				if !tc.automation {
					h = newAPIRunHarness(t)
				}
				door := &workerDoor{err: tc.door}
				router := toolexec.NewNATSDaemonRouter(h.nc, append(h.routerOpts, toolexec.WithRunResumer(door))...)

				var refused string
				if activity == "preflight" {
					h.activity = newFastPollPreflight(h.repo, router)
					if _, err := h.check(t, PreflightDaemonCheckInput{RunResume: true, UserJWT: tc.session}); err != nil {
						refused = err.Error()
					}
				} else {
					a := NewMachineResumeWakeActivity(rowreads.WithRepo(h.repo), NewTriggerReads(h.repo.ORM()), workspaceRowsOf(h.repo), toolexec.NewRemoteExecutor(router))
					env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
					env.RegisterActivity(a.Execute)
					val, err := env.ExecuteActivity(a.Execute, MachineResumeWakeInput{
						ChatID: h.chatID, DaemonSelector: &activitytypes.DaemonSelector{ID: h.daemonID}, UserJWT: tc.session,
					})
					require.NoError(t, err)
					var out MachineResumeWakeOutput
					require.NoError(t, val.Get(&out))
					refused = out.NotComing
					assert.Equal(t, tc.woken, out.Woke)
				}

				assert.Equal(t, 1, door.calls, "the worker's own identity is asked first")
				assert.Equal(t, tc.presented, h.cp.presented())
				if tc.woken {
					assert.Empty(t, refused)
				} else {
					assert.Contains(t, refused, "This run's machine is asleep and could not be woken for it")
				}
			})
		}
	}
}
