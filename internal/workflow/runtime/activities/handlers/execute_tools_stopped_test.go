// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

const (
	movedProcess = "5f0c7f0e-8f5e-4f57-9c1c-0f5f3f0f7a11"
	movedAnswer  = `{"process_id":"` + movedProcess + `","backgrounded":true}`
)

// killRouter plays the machine for exec.bg_kill and keeps what it was sent.
type killRouter struct {
	toolexectest.Recorder
	err   error
	kills []sentKill
}

type sentKill struct {
	User, Daemon, Process, Chat string
	ContextEnded                bool
}

// ResolveDaemonID names the machine the fixture's project is checked out on.
func (r *killRouter) ResolveDaemonID(context.Context, string) (string, error) {
	return testMachine, nil
}

func (r *killRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, command string, payload []byte, _ int32) ([]byte, error) {
	if command != "exec.bg_kill" {
		return nil, errors.New("unexpected command " + command)
	}
	var req struct {
		ProcessID string `json:"process_id"`
		Scope     struct {
			ChatID string `json:"chat_id"`
		} `json:"process_scope"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.kills = append(r.kills, sentKill{User: userID, Daemon: daemonID, Process: req.ProcessID, Chat: req.Scope.ChatID, ContextEnded: ctx.Err() != nil})
	return []byte(`{}`), r.err
}

// movedCall is a shell call whose machine answers that the command runs in the
// background. closed runs between the read and the write of the BACKGROUNDED
// status.
func (f *durableStatusFixture) movedCall(t *testing.T, id string, router toolexec.DaemonRouter, closed func()) singleCall {
	t.Helper()
	if closed == nil {
		closed = func() {}
	}
	// Only the first read after the machine has answered counts.
	rows := &endedMeanwhileStore{ExecuteToolsStore: rowreads.WithRepo(f.h.Repo()), between: closed, reads: 1}
	return singleCall{id: id, tool: tools.ShellToolName, store: rows, router: router, executor: &endingExecutor{
		end: func() { rows.reads = 0 },
		answer: answers(toolexec.ToolResult{Success: true, Backgrounded: true, RanOnDaemon: true, DaemonID: "ci-box",
			Content: movedAnswer, Metadata: `{"process_id":"` + movedProcess + `"}`}),
	}}
}

// closeWith ends the call as another writer does: its status and message, and
// a result only if it records one.
func (f *durableStatusFixture) closeWith(t *testing.T, id string, status core.ToolCallStatus, message, result string) {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	call := &core.ToolCall{ID: id, ChatID: f.chatID, ToolName: tools.ShellToolName, Status: status, CompletedAt: &now, RequestedAt: now, CreatedAt: now, UpdatedAt: now}
	if message != "" {
		call.ErrorMessage = &message
	}
	require.NoError(t, db.UpsertToolCallStatus(ctx, rowreads.WithRepo(f.h.Repo()), call))
	if result != "" {
		require.NoError(t, store.UpsertToolCallResult(ctx, f.h.Repo().ORM(), f.chatID, &core.ToolCallResult{ToolCallID: id, Content: result, IsError: true, CreatedAt: now, UpdatedAt: now}))
	}
}

// A user's stop that lands while the machine's "it runs in the background" is
// being recorded ends the process: the row stays cancelled, so nothing else
// would ever look at it again.
func TestStoppedAsItMoved_TheProcessIsEnded(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	ended := fmt.Sprintf(stoppedProcessEndedFormat, movedProcess)
	endedByHold := "This call was stopped because the chat was put on hold as its command went to the background. The command (process " + movedProcess + ") is no longer running. Its effects are unknown, so verify before re-running it."
	const textOfTheStop = "text of the stop"
	for name, tc := range map[string]struct {
		message, recorded string // what the stop writes
		endsTheWait       bool   // it has also ended this activity's context
		beforeTheRead     bool   // rather than between the read and the write
		want              string
	}{
		"this call":                   {message: "user cancelled tool call", want: ended},
		"this call, before the read":  {message: "user cancelled tool call", beforeTheRead: true, want: ended},
		"an interrupt":                {message: "user interrupted the agent", recorded: textOfTheStop, want: textOfTheStop},
		"a pause":                     {message: "user paused the agent", recorded: textOfTheStop, want: textOfTheStop},
		"a pause that ended the wait": {message: "user paused the agent", recorded: textOfTheStop, endsTheWait: true, want: textOfTheStop},
		"a pause that ended the wait, before the read": {message: "user paused the agent", recorded: textOfTheStop, endsTheWait: true, beforeTheRead: true, want: textOfTheStop},
		"a hold":                             {message: callmachine.ChatHeld, want: endedByHold},
		"the call's machine was away for it": {message: callmachine.NotConnectedMessage, want: ended},
	} {
		t.Run(name, func(t *testing.T) {
			id, router := newToolCallID(), &killRouter{}
			stop := func() { f.closeWith(t, id, core.ToolCallStatusCancelled, tc.message, tc.recorded) }
			call := f.movedCall(t, id, router, stop)
			if tc.beforeTheRead {
				call = f.movedCall(t, id, router, nil)
				call.executor.end = stop
			}
			if tc.endsTheWait {
				call.endsDuring = temporal.NewCanceledError()
			}
			got := f.runSingleCall(t, call)

			require.Len(t, router.kills, 1)
			assert.Equal(t, sentKill{User: router.kills[0].User, Daemon: "ci-box", Process: movedProcess, Chat: f.chatID}, router.kills[0])
			assert.NotEmpty(t, router.kills[0].User)
			assert.True(t, got.result.IsError)
			assert.Equal(t, tc.want, got.result.Content)
			assert.Equal(t, tc.want, getToolCallResult(t, f.h, id).Content, "the record and the agent's text agree")
			row := f.row(t, id)
			assert.Equal(t, core.ToolCallStatusCancelled, row.Status)
			assert.Equal(t, &tc.message, row.ErrorMessage)
			assert.Equal(t, "cancelled", f.lastToolEvent(t, id))
			assert.Equal(t, store.ToolOutcomeCancelled, got.usage.Outcome)
		})
	}
}

// assertFollowed asserts that the reconciler asks ci-box about the process of a
// call, however the call ended.
func (f *durableStatusFixture) assertFollowed(t *testing.T, id string) {
	t.Helper()
	calls, err := store.ListBackgroundedProcessToolCalls(context.Background(), f.h.Repo().ORM())
	require.NoError(t, err)
	for _, call := range calls {
		if call.ToolCallID == id {
			assert.Equal(t, ptr.Of(movedProcess), call.BackgroundProcessID)
			assert.Equal(t, ptr.Of("ci-box"), call.DaemonID)
			return
		}
	}
	assert.Fail(t, "nothing follows the process")
}

// Nobody asked for these commands to end. The process runs on, so the
// reconciler must still ask its machine about it.
func TestMovedCall_TheProcessGoesOn(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	cancelled := func(message string) func(*testing.T, string) {
		return func(t *testing.T, id string) { f.closeWith(t, id, core.ToolCallStatusCancelled, message, "") }
	}
	for name, tc := range map[string]struct {
		closed func(*testing.T, string)
		status core.ToolCallStatus
	}{
		"nobody closed the call":              {nil, core.ToolCallStatusBackgrounded},
		"a clean-up, without a message":       {cancelled(""), core.ToolCallStatusCancelled},
		"the sweep: the process is gone":      {cancelled("background process is no longer running on its machine; it was stopped when the daemon restarted or was removed"), core.ToolCallStatusCancelled},
		"the sweep: the process was killed":   {cancelled("background process was killed"), core.ToolCallStatusCancelled},
		"another attempt, its context ended":  {cancelled("context canceled"), core.ToolCallStatusCancelled},
		"a message this server does not know": {cancelled("stopped by a newer server"), core.ToolCallStatusCancelled},
		"a second attempt failed it": {func(t *testing.T, id string) {
			f.closeWith(t, id, core.ToolCallStatusFailed, InterruptedToolResultContent, InterruptedToolResultContent)
		}, core.ToolCallStatusFailed},
		"completed, with a user's reason": {func(t *testing.T, id string) {
			f.closeWith(t, id, core.ToolCallStatusCompleted, "user cancelled tool call", "")
		}, core.ToolCallStatusCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			id, router := newToolCallID(), &killRouter{}
			got := f.runSingleCall(t, f.movedCall(t, id, router, func() {
				if tc.closed != nil {
					tc.closed(t, id)
				}
			}))

			assert.Empty(t, router.kills)
			assert.False(t, got.result.IsError)
			assert.Equal(t, movedAnswer, got.result.Content)
			assert.Equal(t, tc.status, f.row(t, id).Status)

			f.assertFollowed(t, id)
		})
	}
}

// A worker that stops ends the wait. The process goes on, and the row must
// still say where, or the reconciler never asks about it.
func TestMovedCall_IsRecordedAfterItsWaitEnded(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	id, router := newToolCallID(), &killRouter{}
	call := f.movedCall(t, id, router, nil)
	call.endsDuring = errLetGo

	got := f.runSingleCall(t, call)

	assert.Empty(t, router.kills)
	assert.Equal(t, movedAnswer, got.result.Content)
	row := f.row(t, id)
	assert.Equal(t, core.ToolCallStatusBackgrounded, row.Status)
	assert.Equal(t, ptr.Of(movedProcess), row.BackgroundProcessID)
	assert.Equal(t, ptr.Of("ci-box"), row.DaemonID)
}

// A provider can give two calls one id. The user stopped the other one.
func TestMovedCall_AnotherCallsStopEndsNothing(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	owner, project, otherChat, otherThread := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.h.CreateTestProject(context.Background(), project, owner)
	rows := rowreads.Of(f.h.Repo())
	require.NoError(t, rows.CreateChat(context.Background(), &db.Chat{ID: otherChat, ProjectID: project, UserID: owner}))
	_, err := rows.CreateThread(context.Background(), &db.Thread{ID: otherChat, ChatID: otherChat})
	require.NoError(t, err)
	f.h.CreateTestThread(context.Background(), f.chatID, otherThread)

	for name, holder := range map[string]struct{ chat, thread string }{
		"another chat":               {otherChat, otherChat},
		"another thread of the chat": {f.chatID, otherThread},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, now := context.Background(), time.Now()
			id, router := newToolCallID(), &killRouter{}
			require.NoError(t, store.UpsertToolCall(ctx, f.h.Repo().ORM(), &core.ToolCall{ID: id, ChatID: holder.chat, ThreadID: &holder.thread, ToolName: tools.ShellToolName,
				Status: core.ToolCallStatusCancelled, ErrorMessage: ptr.Of("user cancelled tool call"), RequestedAt: now, CompletedAt: &now, CreatedAt: now, UpdatedAt: now}))

			got := f.runSingleCall(t, f.movedCall(t, id, router, nil))

			assert.Empty(t, router.kills)
			assert.False(t, got.result.IsError)
			assert.Equal(t, movedAnswer, got.result.Content)
		})
	}
}

// unreadableCalls fails the reads of a call's row while broken.
type unreadableCalls struct {
	ToolCalls
	broken bool
}

func (c *unreadableCalls) FindToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	if c.broken {
		return nil, errors.New("the database is away")
	}
	return c.ToolCalls.FindToolCall(ctx, id)
}

// A database that does not answer is no stop: the command goes on, and the
// agent gets the machine's answer, which names the process.
func TestMovedCall_AnUnreadableRowEndsNothing(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	id, router := newToolCallID(), &killRouter{}
	calls := &unreadableCalls{ToolCalls: toolCallsOf(f.h.Repo())}
	call := f.movedCall(t, id, router, func() { calls.broken = true })
	call.calls = calls

	got := f.runSingleCall(t, call)

	assert.True(t, calls.broken)
	assert.Empty(t, router.kills)
	assert.False(t, got.result.IsError)
	assert.Contains(t, got.result.Content, movedProcess)
	assert.Equal(t, core.ToolCallStatusBackgrounded, f.row(t, id).Status)
}

// A replay after an input pause runs under the row the pause closed. Its
// command that moves to the background is followed as well.
func TestMovedCall_AReplayUnderAClosedRowIsFollowed(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	id := newToolCallID()
	f.closeWith(t, id, core.ToolCallStatusFailed, "waits for input", "")
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo())})

	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{id: {}})
	require.NoError(t, a.writeToolCall(ctx, &toolExecutionContext{chatID: f.chatID, thread: f.chatID, toolCallID: id, toolName: tools.ShellToolName},
		core.ToolCallStatusBackgrounded, toolCallUpsertOpts{backgroundProcessID: movedProcess, daemonID: "ci-box"}))

	assert.Equal(t, core.ToolCallStatusFailed, f.row(t, id).Status)
	f.assertFollowed(t, id)
}

// A row that is another call's says nothing about this one, and neither does
// the row of the pause a replay continues after.
func TestMovedCall_ARowThatIsNotAboutThisRun(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo())})
	res := &toolexec.ToolResult{Backgrounded: true, DaemonID: "ci-box", Metadata: `{"process_id":"` + movedProcess + `"}`}
	id := newToolCallID()
	f.closeWith(t, id, core.ToolCallStatusCancelled, "user cancelled tool call", "")
	resumed := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{id: {}})

	for name, tc := range map[string]struct {
		ctx  context.Context
		chat string
	}{
		"another chat's": {context.Background(), "another-chat"},
		"a replay":       {resumed, f.chatID},
	} {
		router := &killRouter{}
		a.WithDaemonRouter(router)
		_, stopped := a.endStoppedProcess(tc.ctx, &toolExecutionContext{chatID: tc.chat, thread: tc.chat, toolCallID: id}, res)
		assert.False(t, stopped, name)
		assert.Empty(t, router.kills, name)
	}
}

// The agent reads that the command ended only once the machine has said so.
func TestStoppedAsItMoved_SaysWhatIsKnownOfTheProcess(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	ended, unknown := fmt.Sprintf(stoppedProcessEndedFormat, movedProcess), fmt.Sprintf(stoppedProcessUnknownFormat, movedProcess)
	reported := func(text string) toolexec.DaemonRouter {
		return &killRouter{err: toolexec.DaemonReportedFailure("exec.bg_kill", text)}
	}
	for name, tc := range map[string]struct {
		router           toolexec.DaemonRouter
		daemon, metadata string
		want             string
	}{
		"it had ended by itself":         {router: reported("kill process: process " + movedProcess + " is not running (status: completed)"), want: ended},
		"the machine does not know it":   {router: reported("process " + movedProcess + " not found"), want: unknown},
		"it survives the kill":           {router: reported("kill process: process " + movedProcess + " did not die on SIGKILL"), want: unknown},
		"another process is not running": {router: reported("process 1 is not running (status: completed)"), want: unknown},
		"the machine cannot be reached":  {router: &killRouter{err: callmachine.ErrNotConnected}, want: unknown},
		"no router":                      {want: unknown},
		"the answer names no machine":    {router: &killRouter{}, daemon: "-", want: unknown},
		"the answer names no process":    {router: &killRouter{}, metadata: `{}`, want: stoppedProcessUnnamed},
	} {
		t.Run(name, func(t *testing.T) {
			id := newToolCallID()
			call := f.movedCall(t, id, tc.router, func() { f.closeWith(t, id, core.ToolCallStatusCancelled, "user cancelled tool call", "") })
			answer, _ := call.executor.answer()
			if tc.daemon != "" {
				answer.DaemonID = ""
			}
			if tc.metadata != "" {
				answer.Metadata = tc.metadata
			}
			call.executor.answer = answers(*answer)
			got := f.runSingleCall(t, call)

			assert.Equal(t, tc.want, got.result.Content)
			assert.Equal(t, tc.want, getToolCallResult(t, f.h, id).Content)
			// Whatever became of the kill, the machine is asked again.
			if tc.daemon == "" && tc.metadata == "" {
				f.assertFollowed(t, id)
			}
			if tc.want != ended {
				assert.NotContains(t, got.result.Content, "no longer running")
			}
		})
	}
}
