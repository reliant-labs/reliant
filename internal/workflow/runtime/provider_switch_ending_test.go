// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// A whole-chat revival looks up the chat's stopped agents durably. When the
// run is already ending, that lookup is still in flight as the end-of-run
// check starts, and what it finds is only known after the check has already
// snapshotted its candidates. A sibling discovered that way must be resumed
// or carried by the successor — never dropped because the run was ending.

// endingRunWithDurableSibling runs a root with nothing to do while a stopped
// sibling sits in the database, and rings `ring` at the moment the root writes
// its own "completed" status (the run has left its graph and is ending).
func endingRunWithDurableSibling(t *testing.T, chatID string, ring func(e *subAgentResumeEnv)) (successor WorkflowInput, e *subAgentResumeEnv, completedNormally bool) {
	t.Helper()
	return endingBotRunWithDurableSibling(t, chatID, nil, ring)
}

// endingBotRunWithDurableSibling is endingRunWithDurableSibling for a run that
// also has the inputs in extra.
func endingBotRunWithDurableSibling(t *testing.T, chatID string, extra map[string]interface{}, ring func(e *subAgentResumeEnv)) (successor WorkflowInput, e *subAgentResumeEnv, completedNormally bool) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(20 * time.Second)
	e = newSubAgentResumeEnv(t, env, false)

	input := spawnE2EWorkflowInput(chatID)
	input.ExecContext.ThreadMode = model.ThreadModeInherit
	maps.Copy(input.Inputs, extra)
	e.durableStopped["sibling"] = stoppedBefore(chatID, "sibling", "tc-sibling", 1)
	e.parentToolCalls[1] = func(string) []map[string]interface{} { return nil }
	e.onRootFinishing = func(string) { ring(e) }
	e.mu.Lock()
	e.parentThread = input.ExecContext.Thread
	e.mu.Unlock()

	env.ExecuteWorkflow(DynamicWorkflow, input)
	require.True(t, env.IsWorkflowCompleted())

	var contErr *workflow.ContinueAsNewError
	if !errors.As(env.GetWorkflowError(), &contErr) {
		require.NoError(t, env.GetWorkflowError())
		return WorkflowInput{}, e, true
	}
	require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &successor))
	return successor, e, false
}

func requireSiblingKept(t *testing.T, successor WorkflowInput) {
	t.Helper()
	require.NotNil(t, successor.Resume, "the successor must resume the chat, not start it over and forget the sibling")
	var carried []string
	for _, h := range successor.Resume.ResumeStopped {
		carried = append(carried, h.ChildThread)
	}
	for _, h := range successor.Resume.StoppedSpawns {
		carried = append(carried, h.ChildThread)
	}
	require.Contains(t, carried, "sibling", "the revived sibling was dropped as the run ended: resume=%v remembered=%v",
		successor.Resume.ResumeStopped, successor.Resume.StoppedSpawns)
}

// A capacity wake that resumes everything (the Resume button) lands while the
// root is ending. Nobody woke the root, so without the sibling the run would
// simply complete.
func TestEndingRunKeepsSiblingRevivedByAllStoppedCapacityWake(t *testing.T) {
	t.Parallel()
	successor, e, completed := endingRunWithDurableSibling(t, "chat-ending-capacity-wake", func(e *subAgentResumeEnv) {
		e.env.SignalWorkflow(CapacityWakeSignalName, CapacityWakeSignal{AllStopped: true})
	})
	require.False(t, completed, "STRANDED: the run completed and dropped the sibling its own lookup revived")
	requireSiblingKept(t, successor)
	require.Zero(t, countTurns(e, "sibling"), "the ending run must not start the sibling itself")
}

// A user message to the root while it ends also rings the whole-chat revival.
// The root's own late wake already forces a successor, and that successor must
// still carry the sibling the revival found.
func TestEndingRunKeepsSiblingRevivedByUserMessage(t *testing.T) {
	t.Parallel()
	successor, e, completed := endingRunWithDurableSibling(t, "chat-ending-user-message", func(e *subAgentResumeEnv) {
		e.env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{
			Thread: "thread-chat-ending-user-message", Reason: threadwake.ReasonUserMessage, FromUser: true,
		})
	})
	require.False(t, completed, "STRANDED: the run completed with a user message and a stopped sibling waiting")
	requireSiblingKept(t, successor)
	require.Zero(t, countTurns(e, "sibling"), "the ending run must not start the sibling itself")
}

// Control: with no revival at the end, the run completes and a sibling that
// stayed stopped is left alone. Pins that the tests above discriminate on the
// revival, not on the sibling merely existing in the database.
func TestEndingRunWithoutRevivalCompletesAndLeavesStoppedSiblingAlone(t *testing.T) {
	t.Parallel()
	_, e, completed := endingRunWithDurableSibling(t, "chat-ending-no-revival", func(*subAgentResumeEnv) {})
	require.True(t, completed, "a run nobody woke must complete")
	require.Zero(t, countTurns(e, "sibling"))
}

// Who the successor acts as when the sibling was revived as the run ended: the
// run it follows, when only another run asked for it (control_run); the owner
// as soon as a person did, in whichever order the two arrived.
func TestEndingRunRevivedByAnotherRunKeepsItsIdentity(t *testing.T) {
	t.Parallel()
	person := map[string]interface{}{"all_stopped": true}
	run := map[string]interface{}{"all_stopped": true, "keeps_run_identity": true}
	for _, tc := range []struct {
		name    string
		resumes []map[string]interface{}
		keeps   bool
	}{
		{"a run", []map[string]interface{}{run}, true},
		{"two runs", []map[string]interface{}{run, run}, true},
		{"a person, or a sender from before the mark", []map[string]interface{}{person}, false},
		{"a person, then a run", []map[string]interface{}{person, run}, false},
		{"a run, then a person", []map[string]interface{}{run, person}, false},
		{"a run, a person, a run", []map[string]interface{}{run, person, run}, false},
		{"two runs, then a person", []map[string]interface{}{run, run, person}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bot := map[string]interface{}{InputKeyActingIdentity: "app", InputKeyAutomation: "nightly"}
			successor, _, completed := endingBotRunWithDurableSibling(t, "chat-ending-identity", bot, func(e *subAgentResumeEnv) {
				for _, resume := range tc.resumes {
					e.env.SignalWorkflow(CapacityWakeSignalName, resume)
				}
			})
			require.False(t, completed)
			requireSiblingKept(t, successor)
			if tc.keeps {
				require.Equal(t, "app", ActingIdentity(successor.Inputs), "no person asked for this run")
				require.Equal(t, "nightly", successor.Inputs[InputKeyAutomation])
				return
			}
			require.NotContains(t, successor.Inputs, InputKeyActingIdentity, "a person's resume is answered as the owner")
			require.NotContains(t, successor.Inputs, InputKeyAutomation)
		})
	}
}

// A run whose history predates the asynchronous lookup looks up inline. Who
// asked decides there too.
func TestEndingRunWithAnOlderHistoryAnswersAPersonAsTheOwner(t *testing.T) {
	t.Parallel()
	for keeps, resume := range map[bool]map[string]interface{}{
		false: {"all_stopped": true},
		true:  {"all_stopped": true, "keeps_run_identity": true},
	} {
		bot := map[string]interface{}{InputKeyActingIdentity: "app"}
		successor, _, completed := endingBotRunWithDurableSibling(t, "chat-ending-older-history", bot, func(e *subAgentResumeEnv) {
			e.env.OnGetVersion(providerSwitchChangeID+"/async-stopped-lookup", workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
			e.env.SignalWorkflow(CapacityWakeSignalName, resume)
		})
		require.False(t, completed)
		requireSiblingKept(t, successor)
		require.Equal(t, keeps, ActingIdentity(successor.Inputs) == "app")
	}
}

func countTurns(e *subAgentResumeEnv, thread string) int {
	turns, _ := e.threadTurns(thread)
	return turns
}

// Whether the successor is attended when Resume was pressed as an unattended
// run ended: when the owner is there for one of the resumes, in whichever
// order they arrived.
func TestEndingRunResumedByItsOwnerContinuesAttended(t *testing.T) {
	t.Parallel()
	owner := map[string]interface{}{"all_stopped": true, "owner_present": true}
	other := map[string]interface{}{"all_stopped": true}
	run := map[string]interface{}{"all_stopped": true, "keeps_run_identity": true}
	capacity := map[string]interface{}{}
	for _, tc := range []struct {
		name     string
		resumes  []map[string]interface{}
		attended bool
	}{
		{"the owner", []map[string]interface{}{owner}, true},
		{"someone else, or a sender from before the mark", []map[string]interface{}{other}, false},
		{"another run", []map[string]interface{}{run}, false},
		{"the owner, then another run", []map[string]interface{}{owner, run}, true},
		{"another run, then the owner", []map[string]interface{}{run, owner}, true},
		{"someone else, then the owner", []map[string]interface{}{other, owner}, true},
		{"another run, the owner, another run", []map[string]interface{}{run, owner, run}, true},
		{"another run, someone else, another run", []map[string]interface{}{run, other, run}, false},
		{"another run, then an account with capacity", []map[string]interface{}{run, capacity}, false},
	} {
		for _, inline := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, inline lookup %v", tc.name, inline), func(t *testing.T) {
				t.Parallel()
				inputs := map[string]interface{}{InputKeyUnattended: true}
				successor, _, completed := endingBotRunWithDurableSibling(t, "chat-ending-attended", inputs, func(e *subAgentResumeEnv) {
					if inline {
						e.env.OnGetVersion(providerSwitchChangeID+"/async-stopped-lookup", workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
					}
					for _, resume := range tc.resumes {
						e.env.SignalWorkflow(CapacityWakeSignalName, resume)
					}
				})
				require.False(t, completed)
				requireSiblingKept(t, successor)
				require.Equal(t, !tc.attended, IsUnattended(successor.Inputs))
			})
		}
	}
}

// An agent another run's resume rang first is resumed for the owner too, once
// they press Resume, without the lookup finding it again. One nobody rang is
// not woken by that.
func TestStoppedWakesBecomeTheOwners(t *testing.T) {
	t.Parallel()
	for _, ownerPresent := range []bool{true, false} {
		tracker := &ChildWorkflowTracker{}
		tracker.seedStoppedSpawns(nil, []SpawnHandoff{{ToolCallID: "tc-rung", ChildThread: "rung", ParentThread: "root"}, {ToolCallID: "tc-left", ChildThread: "left", ParentThread: "root"}})
		tracker.recordThreadWake(ThreadWakeSignal{Thread: "rung", KeepsRunIdentity: true})

		tracker.stoppedWakesAreAPersons(ownerPresent)

		require.Equal(t, ownerPresent, tracker.unreadOwnerWake("rung"))
		require.False(t, tracker.unreadOwnerWake("left"))
		require.False(t, tracker.wakeSinceLastTurn("left"))
	}
}
