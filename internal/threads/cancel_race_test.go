// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// cancelerFunc runs in the place of each stop sent to a machine.
type cancelerFunc func(machine, callID string) error

func (f cancelerFunc) SendToolExecutionCancel(ctx context.Context, _, callID, _ string) error {
	return f(callmachine.FromContext(ctx), callID)
}

// cancelRace is a thread with running calls, whose worker writes while they
// are being stopped.
type cancelRace struct {
	t    *testing.T
	repo *db.TestDB
	fx   interruptFixture
}

func newCancelRace(t *testing.T) cancelRace {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	return cancelRace{t: t, repo: repo, fx: newInterruptFixture(t, repo, "test-user")}
}

func (r cancelRace) running(machine string) string {
	r.t.Helper()
	id := "toolu_" + uuid.NewString()
	r.write(id, core.ToolCallStatusExecuting, machine)
	return id
}

// write records the call as the worker does.
func (r cancelRace) write(id string, status core.ToolCallStatus, machine string) {
	r.t.Helper()
	now := time.Now().UTC()
	call := &db.ToolCall{ID: id, ChatID: r.fx.chatID, ThreadID: &r.fx.rootThreadID, ToolName: "shell",
		Status: status, RequestedAt: now, StartedAt: &now, CreatedAt: now, UpdatedAt: now}
	if machine != "" {
		call.DaemonID = &machine
	}
	if status.IsTerminal() {
		call.CompletedAt = &now
	}
	require.NoError(r.t, db.UpsertToolCallStatus(context.Background(), rowreads.WithRepo(r.repo), call))
}

func (r cancelRace) answer(id, content string) {
	r.t.Helper()
	now := time.Now().UTC()
	require.NoError(r.t, store.UpsertToolCallResult(context.Background(), r.repo.ORM(), r.fx.chatID,
		&db.ToolCallResult{ToolCallID: id, Content: content, CreatedAt: now, UpdatedAt: now}))
}

func (r cancelRace) read(id string) (*db.ToolCall, *db.ToolCallResult) {
	r.t.Helper()
	call, err := rowreads.Of(r.repo).GetToolCall(context.Background(), id)
	require.NoError(r.t, err)
	result, err := store.FindToolCallResult(context.Background(), r.repo.ORM(), id)
	require.NoError(r.t, err)
	return call, result
}

func (r cancelRace) interrupt(signaler TemporalSignaler, canceler ToolCanceler) InterruptThreadResult {
	r.t.Helper()
	svc := New(Deps{
		Repo:         rowreads.WithRepo(r.repo),
		Chats:        chataccess.NewFromORM(r.repo.ORM()),
		Messages:     store.NewMessageExtStore(r.repo.ORM()),
		Senders:      store.NewThreadExtStore(r.repo.ORM()),
		Signaler:     signaler,
		ToolCanceler: canceler,
	})
	result, err := svc.InterruptThread(context.Background(), InterruptThreadOpts{UserID: r.fx.userID, ChatID: r.fx.chatID, ThreadID: r.fx.rootThreadID})
	require.NoError(r.t, err)
	return result
}

// The calls to stop are listed once and stopped one after another. One that
// ends while the calls before it are being stopped has its real outcome, and
// one that moved to the background runs on: neither is stopped any more.
func TestInterruptThread_KeepsWhatACallRecordedSinceItWasListed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status core.ToolCallStatus
		answer string
	}{
		"it ended":                   {core.ToolCallStatusCompleted, "the real output"},
		"it moved to the background": {core.ToolCallStatusBackgrounded, "runs in the background"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCancelRace(t)
			a, b := r.running("ci-box"), r.running("ci-box")
			var stopped []string
			var other string
			var before *db.ToolCall
			result := r.interrupt(&recordingThreadInterruptSignaler{}, cancelerFunc(func(_, id string) error {
				if stopped = append(stopped, id); len(stopped) == 1 {
					if other = a; id == a {
						other = b
					}
					r.write(other, tc.status, "ci-box")
					r.answer(other, tc.answer)
					before, _ = r.read(other)
				}
				return nil
			}))

			call, got := r.read(other)
			assert.Equal(t, before, call, "the row")
			require.NotNil(t, got)
			assert.Equal(t, tc.answer, got.Content)
			assert.NotContains(t, stopped, other, "a stop was sent for a call that no longer waits")
			assert.Equal(t, 1, result.CancelledToolCalls)
			assert.Empty(t, result.UndeliverableToolCalls)
		})
	}
}

// The machine can be recorded after the calls were listed.
func TestInterruptThread_StopsACallOnTheMachineItsRowNamesNow(t *testing.T) {
	t.Parallel()
	r := newCancelRace(t)
	a, b := r.running(""), r.running("")
	asked := map[string]string{}
	var other string
	r.interrupt(&recordingThreadInterruptSignaler{}, cancelerFunc(func(machine, id string) error {
		if asked[id] = machine; len(asked) == 1 {
			if other = a; id == a {
				other = b
			}
			r.write(other, core.ToolCallStatusExecuting, "ci-box")
		}
		return nil
	}))
	assert.Equal(t, "ci-box", asked[other])
}

// The machine comes back and the tool answers before the undelivered stop is
// recorded. The row stays as the stop closed it (the first end wins), and the
// result is the tool's: nothing says that the command may still be running.
func TestInterruptThread_AnUndeliveredStopLeavesARealAnswerAlone(t *testing.T) {
	t.Parallel()
	r := newCancelRace(t)
	id := r.running("laptop")
	var before *db.ToolCall
	result := r.interrupt(&recordingThreadInterruptSignaler{}, cancelerFunc(func(string, string) error {
		r.write(id, core.ToolCallStatusCompleted, "laptop")
		r.answer(id, "the real output")
		before, _ = r.read(id)
		return callmachine.ErrNotConnected
	}))

	call, got := r.read(id)
	assert.Equal(t, before, call)
	assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
	require.NotNil(t, call.ErrorMessage)
	assert.Equal(t, "user interrupted the agent", *call.ErrorMessage)
	require.NotNil(t, got)
	assert.Equal(t, "the real output", got.Content)
	assert.Equal(t, []string{id}, result.UndeliverableToolCalls)
}

// signalerFunc runs in the place of the signal to the workflow.
type signalerFunc func()

func (f signalerFunc) SignalWorkflow(context.Context, string, string, string, interface{}) error {
	f()
	return nil
}

// The signal lets the workflow go on to the LLM call that reads the result.
func TestInterruptThread_RecordsAnUndeliveredStopBeforeItSignals(t *testing.T) {
	t.Parallel()
	r := newCancelRace(t)
	id := r.running("laptop")
	atSignal := ""
	r.interrupt(signalerFunc(func() {
		if _, result := r.read(id); result != nil {
			atSignal = result.Content
		}
	}), cancelerFunc(func(string, string) error { return callmachine.ErrNotConnected }))
	assert.Equal(t, UndeliveredStopResultContent, atSignal)
}
