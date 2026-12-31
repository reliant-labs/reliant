// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// errLetGo is any cause that is not a request to stop: a worker that stops
// ends its activities' contexts with a plain cancel.
var errLetGo = context.Canceled

// endingExecutor ends the call's context while the tool runs, then answers.
type endingExecutor struct {
	end    func() // nil leaves the context alone
	answer func() (*toolexec.ToolResult, error)
	runs   atomic.Int32
}

func (e *endingExecutor) ExecuteTool(context.Context, *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.runs.Add(1)
	if e.end != nil {
		e.end()
	}
	if e.answer == nil {
		return &toolexec.ToolResult{Success: true, Content: "ran"}, nil
	}
	return e.answer()
}

func (e *endingExecutor) Close() error { return nil }

func answers(res toolexec.ToolResult) func() (*toolexec.ToolResult, error) {
	return func() (*toolexec.ToolResult, error) { return &res, nil }
}

// lostAnswer is what the executor returns for a call whose wait its context
// ended.
func lostAnswer() (*toolexec.ToolResult, error) {
	return &toolexec.ToolResult{IsError: true, Content: "Failed to execute tool on daemon: context canceled",
		ErrorMessage: "context canceled", ErrorCode: toolexec.ErrorCodeDaemonUnreached}, nil
}

// singleCall is one call of executeSingleTool under its meter.
type singleCall struct {
	id, tool, input, thread string
	attempt                 int
	executor                *endingExecutor
	store                   ExecuteToolsStore
	calls                   ToolCalls             // nil for the store's
	router                  toolexec.DaemonRouter // nil for none
	// endsDuring ends the context with this cause while the tool runs,
	// endsBefore before the call starts.
	endsDuring, endsBefore error
}

type singleCallOutcome struct {
	result message.ToolResult
	usage  store.ToolCallUsageRecord
}

func (f *durableStatusFixture) runSingleCall(t *testing.T, c singleCall) singleCallOutcome {
	t.Helper()
	if c.input == "" {
		c.input = `{}`
	}
	if c.thread == "" {
		c.thread = f.chatID
	}
	if c.store == nil {
		c.store = rowreads.WithRepo(f.h.Repo())
	}
	if c.calls == nil {
		c.calls = toolCallsOf(f.h.Repo())
	}
	usage := &captureToolUsage{}
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: c.store, Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: c.calls, ToolExecutor: c.executor, Triggers: NewTriggerReads(f.h.Repo().ORM())}).WithToolUsage(usage)
	if c.router != nil {
		a.WithDaemonRouter(c.router)
	}
	run := func(ctx context.Context) (message.ToolResult, error) {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		if c.endsBefore != nil {
			cancel(c.endsBefore)
		}
		if c.endsDuring != nil {
			before := c.executor.end
			c.executor.end = func() {
				if before != nil {
					before()
				}
				cancel(c.endsDuring)
			}
		}
		return newToolUsageMeter(a.usage, a.repo, f.chatID, c.thread).run(ctx, meteredToolCall{name: c.tool, callID: c.id}, func(ctx context.Context) message.ToolResult {
			return a.executeSingleTool(ctx, nil, f.chatID, c.thread, c.tool, c.input, c.id, "act", "run", max(c.attempt, 1), "", nil)
		}), nil
	}
	f.h.env.RegisterActivity(run)
	val, err := f.h.env.ExecuteActivity(run)
	require.NoError(t, err)
	out := singleCallOutcome{usage: usage.byCall(t)[c.id]}
	require.NoError(t, val.Get(&out.result))
	return out
}

// lastToolEvent is the status of the newest live event for toolCallID.
func (f *durableStatusFixture) lastToolEvent(t *testing.T, toolCallID string) string {
	t.Helper()
	rows, err := f.h.DB().QueryContext(context.Background(), `SELECT data FROM chat_updates WHERE chat_id = $1 ORDER BY sequence_number`, f.chatID)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	last := ""
	for rows.Next() {
		var data string
		require.NoError(t, rows.Scan(&data))
		var u db.ToolCallUpdate
		if json.Unmarshal([]byte(data), &u) == nil && u.ToolCallID == toolCallID {
			last = string(u.Status)
		}
	}
	require.NoError(t, rows.Err())
	return last
}

func (f *durableStatusFixture) row(t *testing.T, toolCallID string) *core.ToolCall {
	t.Helper()
	row, err := store.FindToolCall(context.Background(), f.h.Repo().ORM(), toolCallID)
	require.NoError(t, err)
	return row
}

// closeAs records toolCallID ended, as another writer would.
func (f *durableStatusFixture) closeAs(t *testing.T, chatID string, thread *string, toolCallID string, status core.ToolCallStatus, text string) {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	require.NoError(t, store.UpsertToolCall(ctx, f.h.Repo().ORM(), &core.ToolCall{ID: toolCallID, ChatID: chatID, ThreadID: thread, ToolName: "shell", Status: status,
		RequestedAt: now, StartedAt: &now, CompletedAt: &now, CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, store.UpsertToolCallResult(ctx, f.h.Repo().ORM(), chatID, &core.ToolCallResult{ToolCallID: toolCallID, Content: text, IsError: status != core.ToolCallStatusCompleted, CreatedAt: now, UpdatedAt: now}))
}

func newToolCallID() string { return "toolu_" + uuid.NewString() }

// A call whose worker let it go while it ran is not "cancelled": nobody asked
// for it. The agent is told what is known, the row and the live event say
// failed, usage counts an interruption, and the span carries no error status,
// so a release fires no alert on tool errors.
//
// Not parallel: it swaps the global tracer provider (recordHandlerSpans).
func TestReleasedCall_SaysWhatIsKnownOfIt(t *testing.T) {
	spans := recordHandlerSpans(t)
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	for name, tc := range map[string]struct {
		tool   string
		answer func() (*toolexec.ToolResult, error)
		want   string
	}{
		"a wait":                         {tools.ToolShellWait, lostAnswer, releasedWaitContent},
		"a read of a process":            {tools.ToolShellOutput, lostAnswer, releasedReadContent},
		"a list of processes":            {tools.ToolShellList, lostAnswer, releasedReadContent},
		"a read of the code":             {tools.ToolCodeContext, lostAnswer, releasedReadContent},
		"a command":                      {tools.ShellToolName, lostAnswer, releasedMachineContent},
		"a command that was told to end": {tools.ShellToolName, answers(toolexec.ToolResult{IsError: true, Content: "Tool execution cancelled", ErrorCode: daemonCancelledCode, RanOnDaemon: true}), releasedMachineContent},
		"an MCP tool":                    {tools.MCPToolPrefix + "acme__deploy", lostAnswer, releasedMachineContent},
		// It carries the read-only tag, and files a report every time.
		"a bug report":                    {tools.ToolReportBug, answers(toolexec.ToolResult{IsError: true, Content: "Tool execution failed: post: context canceled", ErrorCode: "EXECUTION_ERROR"}), releasedWorkerContent},
		"an edit, failed by the executor": {tools.ToolEdit, func() (*toolexec.ToolResult, error) { return nil, context.Canceled }, releasedWorkerContent},
		"a command that never reached a machine": {tools.ShellToolName, answers(toolexec.ToolResult{IsError: true, Content: "no",
			ErrorCode: toolexec.ErrorCodeDaemonUnreached, NotDispatched: true}), releasedNotRunContent},
	} {
		t.Run(name, func(t *testing.T) {
			id := newToolCallID()
			got := f.runSingleCall(t, singleCall{id: id, tool: tc.tool, executor: &endingExecutor{answer: tc.answer}, endsDuring: errLetGo})

			assert.True(t, got.result.IsError)
			assert.Equal(t, tc.want, got.result.Content)
			row := f.row(t, id)
			require.NotNil(t, row)
			assert.Equal(t, core.ToolCallStatusFailed, row.Status)
			assert.NotNil(t, row.CompletedAt)
			recorded := getToolCallResult(t, f.h, id)
			require.NotNil(t, recorded)
			assert.Equal(t, tc.want, recorded.Content, "history reads the answer from here")
			assert.Equal(t, "failed", f.lastToolEvent(t, id))
			assert.Equal(t, store.ToolOutcomeError, got.usage.Outcome)
			assert.Equal(t, store.ToolErrorInterrupted, got.usage.ErrorClass)
			found := false
			for _, s := range spans.Ended() {
				if attrsOf(s)[telemetry.AttrGenAIToolCallID] == id {
					found = true
					assert.Equal(t, codes.Unset, s.Status().Code, "an error status would count towards the tool error alerts")
				}
			}
			assert.True(t, found, "no span")
		})
	}
}

// A call the user asked to move to the background is BACKGROUNDED before the
// machine has answered. If the wait for it ends first, the command may be
// running on: the row stays for the reconciler to close, and the agent is told
// where to look.
func TestCallMovedToTheBackgroundAsItsWaitEnds(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	stoppedByTheMachine := answers(toolexec.ToolResult{IsError: true, Content: "Tool execution cancelled", ErrorCode: daemonCancelledCode, RanOnDaemon: true})
	neverSent := answers(toolexec.ToolResult{IsError: true, Content: "no", ErrorCode: toolexec.ErrorCodeDaemonUnreached, NotDispatched: true})
	for name, tc := range map[string]struct {
		answer  func() (*toolexec.ToolResult, error)
		ends    error
		want    string
		status  core.ToolCallStatus
		event   string
		outcome string
	}{
		"let go":                 {lostAnswer, errLetGo, movedToBackgroundContent, core.ToolCallStatusBackgrounded, "backgrounded", store.ToolOutcomeError},
		"stopped":                {lostAnswer, temporal.NewCanceledError(), movedToBackgroundContent, core.ToolCallStatusBackgrounded, "backgrounded", store.ToolOutcomeCancelled},
		"stopped by the machine": {stoppedByTheMachine, nil, movedToBackgroundContent, core.ToolCallStatusBackgrounded, "backgrounded", store.ToolOutcomeError},
		// Nothing runs in the background of a call that never got there.
		"never sent": {neverSent, errLetGo, releasedNotRunContent, core.ToolCallStatusFailed, "failed", store.ToolOutcomeError},
	} {
		t.Run(name, func(t *testing.T) {
			id := newToolCallID()
			move := func() { // as the ConvertToBackground rpc does
				ctx, now := context.Background(), time.Now()
				assert.NoError(t, db.EmitToolCallBackgroundedUpdate(ctx, rowreads.WithRepo(f.h.Repo()), f.chatID, db.ToolCallUpdate{ToolCallID: id, ToolName: tools.ShellToolName}))
				assert.NoError(t, db.UpsertToolCallStatus(ctx, rowreads.WithRepo(f.h.Repo()), &core.ToolCall{
					ID: id, ChatID: f.chatID, ToolName: tools.ShellToolName, Status: core.ToolCallStatusBackgrounded, RequestedAt: now, CreatedAt: now, UpdatedAt: now}))
			}
			got := f.runSingleCall(t, singleCall{id: id, tool: tools.ShellToolName, executor: &endingExecutor{end: move, answer: tc.answer}, endsDuring: tc.ends})

			assert.True(t, got.result.IsError)
			assert.Equal(t, tc.want, got.result.Content)
			assert.Equal(t, tc.status, f.row(t, id).Status)
			assert.Equal(t, tc.want, getToolCallResult(t, f.h, id).Content, "history reads the answer from here")
			assert.Equal(t, tc.event, f.lastToolEvent(t, id))
			assert.Equal(t, tc.outcome, got.usage.Outcome)
		})
	}
}

// "Cancelled" is left for a call somebody stopped, or whose run ended.
func TestStoppedCall_IsCancelled(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	id := newToolCallID()
	got := f.runSingleCall(t, singleCall{id: id, tool: tools.ShellToolName, executor: &endingExecutor{answer: lostAnswer}, endsDuring: temporal.NewCanceledError()})

	assert.Equal(t, "Tool execution cancelled: context canceled", got.result.Content)
	assert.Equal(t, core.ToolCallStatusCancelled, f.row(t, id).Status)
	assert.Equal(t, "cancelled", f.lastToolEvent(t, id))
	assert.Equal(t, store.ToolOutcomeCancelled, got.usage.Outcome)
}

// A tool that answered keeps its answer, an error of its own included, however
// the context ended meanwhile.
func TestEndedContext_KeepsTheToolsOwnError(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	for name, cause := range map[string]error{"let go": errLetGo, "stopped": temporal.NewCanceledError()} {
		for where, res := range map[string]toolexec.ToolResult{
			"on the machine": {IsError: true, Content: "exec: context canceled is what my test prints", ErrorCode: "EXECUTION_ERROR", RanOnDaemon: true},
			"in the worker":  {IsError: true, Content: "old_string not found", ErrorCode: "EXECUTION_ERROR"},
		} {
			id := newToolCallID()
			got := f.runSingleCall(t, singleCall{id: id, tool: tools.ToolEdit, executor: &endingExecutor{answer: answers(res)}, endsDuring: cause})
			assert.Equal(t, res.Content, got.result.Content, "%s, %s", name, where)
			assert.Equal(t, core.ToolCallStatusFailed, f.row(t, id).Status, "%s, %s", name, where)
			assert.Equal(t, store.ToolErrorTool, got.usage.ErrorClass, "%s, %s", name, where)
		}
	}
}

// A user's stop is recorded before the tool is told to stop. Whatever ends
// this activity's wait afterwards, the agent gets the text the stop recorded.
func TestUsersStop_KeepsItsRecordedText(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	const stopText = "Tool execution cancelled by user."
	daemonCancelled := answers(toolexec.ToolResult{IsError: true, Content: "Tool execution cancelled", ErrorCode: daemonCancelledCode, RanOnDaemon: true})
	for name, tc := range map[string]struct {
		ends   error
		answer func() (*toolexec.ToolResult, error)
	}{
		"the worker stops too":               {errLetGo, lostAnswer},
		"the stop reaches the activity":      {temporal.NewCanceledError(), lostAnswer},
		"only the machine was told in time":  {nil, daemonCancelled},
		"the machine was told, then the end": {errLetGo, daemonCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			id := newToolCallID()
			executor := &endingExecutor{answer: tc.answer, end: func() {
				f.closeAs(t, f.chatID, &f.chatID, id, core.ToolCallStatusCancelled, stopText)
			}}
			got := f.runSingleCall(t, singleCall{id: id, tool: tools.ShellToolName, executor: executor, endsDuring: tc.ends})

			assert.Equal(t, stopText, got.result.Content)
			assert.Equal(t, core.ToolCallStatusCancelled, f.row(t, id).Status)
			assert.Equal(t, stopText, getToolCallResult(t, f.h, id).Content)
			assert.Equal(t, "cancelled", f.lastToolEvent(t, id))
			assert.Equal(t, store.ToolOutcomeCancelled, got.usage.Outcome)
		})
	}
}

// A call let go before it started is recorded as not run. One that was stopped
// leaves no row, which is how an interrupted turn knows it never ran.
func TestEndedBeforeStart(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	released, stopped := newToolCallID(), newToolCallID()
	executor := &endingExecutor{}
	got := f.runSingleCall(t, singleCall{id: released, tool: tools.ShellToolName, executor: executor, endsBefore: errLetGo})
	assert.Equal(t, releasedNotRunContent, got.result.Content)
	assert.Equal(t, core.ToolCallStatusFailed, f.row(t, released).Status)
	assert.Equal(t, releasedNotRunContent, getToolCallResult(t, f.h, released).Content)
	assert.Equal(t, store.ToolErrorInterrupted, got.usage.ErrorClass)

	got = f.runSingleCall(t, singleCall{id: stopped, tool: tools.ShellToolName, executor: executor, endsBefore: temporal.NewCanceledError()})
	assert.Equal(t, "Cancelled: context canceled", got.result.Content)
	assert.Nil(t, f.row(t, stopped))
	assert.Equal(t, store.ToolOutcomeCancelled, got.usage.Outcome)
	assert.Zero(t, executor.runs.Load())
}

// failingStartStore fails the first `failures` writes of EXECUTING, which find
// the PENDING row.
type failingStartStore struct {
	ExecuteToolsStore
	failures atomic.Int32
}

func (s *failingStartStore) UpdateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	if call.Status == core.ToolCallStatusExecuting && s.failures.Add(-1) >= 0 {
		return errors.New("connection refused")
	}
	return s.ExecuteToolsStore.UpdateToolCallStatus(ctx, call)
}

// No start without a row: a write that recovers starts the call, one that does
// not leaves it unrun, and the agent is told that nothing happened.
func TestCallStartsOnlyOnceItsRowIsWritten(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	for name, tc := range map[string]struct {
		failures int32
		runs     int32
		want     string
		status   core.ToolCallStatus
	}{
		"the write recovers": {int32(len(startRecordBackoff)), 1, "ran", core.ToolCallStatusCompleted},
		"it does not":        {int32(len(startRecordBackoff)) + 1, 0, unrecordedNotRunContent, core.ToolCallStatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			id, executor := newToolCallID(), &endingExecutor{}
			s := &failingStartStore{ExecuteToolsStore: rowreads.WithRepo(f.h.Repo())}
			s.failures.Store(tc.failures)
			got := f.runSingleCall(t, singleCall{id: id, tool: tools.ShellToolName, executor: executor, store: s})
			assert.Equal(t, tc.runs, executor.runs.Load())
			assert.Equal(t, tc.want, got.result.Content)
			assert.Equal(t, tc.status, f.row(t, id).Status)
		})
	}
}

// What the row can do without never keeps a call from starting: an input that
// is JSON but not jsonb, and a thread with no row of its own.
func TestCallStartsWithoutTheColumnsItsRowCannotHold(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	nul, orphan := newToolCallID(), newToolCallID()
	executor := &endingExecutor{}
	got := f.runSingleCall(t, singleCall{id: nul, tool: tools.ShellToolName, input: `{"command":"printf '\u0000'"}`, executor: executor})
	assert.Equal(t, "ran", got.result.Content)
	row := f.row(t, nul)
	require.NotNil(t, row)
	assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
	assert.Nil(t, row.Input)
	assert.Equal(t, &f.chatID, row.ThreadID)

	got = f.runSingleCall(t, singleCall{id: orphan, tool: tools.ShellToolName, thread: uuid.NewString(), executor: executor})
	assert.Equal(t, "ran", got.result.Content)
	row = f.row(t, orphan)
	require.NotNil(t, row)
	assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
	assert.Nil(t, row.ThreadID)
	assert.JSONEq(t, `{}`, string(row.Input))
}

// The provider chooses a call's id and can repeat one, in another chat or in
// another thread of this one. Such a row is a different call's: it does not
// keep this one from starting, a call that ends without an answer leaves it
// alone, and on a retry it is no proof that this call never ran.
func TestIDHeldByAnotherCall(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	ctx := context.Background()

	owner, project, otherChat, otherThread := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.h.CreateTestProject(ctx, project, owner)
	rows := rowreads.Of(f.h.Repo())
	require.NoError(t, rows.CreateChat(ctx, &db.Chat{ID: otherChat, ProjectID: project, UserID: owner}))
	_, err := rows.CreateThread(ctx, &db.Thread{ID: otherChat, ChatID: otherChat})
	require.NoError(t, err)
	f.h.CreateTestThread(ctx, f.chatID, otherThread)

	const theirs = "the other call's output"
	for name, holder := range map[string]struct {
		chat   string
		thread *string
	}{
		"another chat":               {otherChat, &otherChat},
		"another thread of the chat": {f.chatID, &otherThread},
	} {
		for _, tc := range []struct {
			name string
			call singleCall
			runs int32
			want string
		}{
			{"first attempt", singleCall{executor: &endingExecutor{}}, 1, "ran"},
			{"let go while it ran", singleCall{executor: &endingExecutor{answer: lostAnswer}, endsDuring: errLetGo}, 1, releasedMachineContent},
			{"retry", singleCall{executor: &endingExecutor{}, attempt: 2}, 0, InterruptedToolResultContent},
		} {
			t.Run(name+", "+tc.name, func(t *testing.T) {
				id := newToolCallID()
				f.closeAs(t, holder.chat, holder.thread, id, core.ToolCallStatusCompleted, theirs)
				tc.call.id, tc.call.tool = id, tools.ShellToolName
				got := f.runSingleCall(t, tc.call)

				assert.Equal(t, tc.runs, tc.call.executor.runs.Load())
				assert.Equal(t, tc.want, got.result.Content)
				if tc.name != "first attempt" {
					row := f.row(t, id)
					assert.Equal(t, holder.chat, row.ChatID)
					assert.Equal(t, holder.thread, row.ThreadID)
					assert.Equal(t, theirs, getToolCallResult(t, f.h, id).Content, "the other call keeps its own output")
				}
			})
		}
	}
}

// The same holds for a turn the user interrupted: a foreign row does not prove
// that the call "did nothing".
func TestInterruptedTurn_AnIDHeldByAnotherThreadIsOfUnknownEffect(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	otherThread, id := uuid.NewString(), newToolCallID()
	f.h.CreateTestThread(context.Background(), f.chatID, otherThread)
	f.closeAs(t, f.chatID, &otherThread, id, core.ToolCallStatusCompleted, "theirs")

	executor := &endingExecutor{}
	input := ExecuteToolsInput{ChatID: f.chatID, Thread: f.chatID, ToolCalls: []message.ToolCall{{ID: id, Name: tools.ShellToolName, Input: `{}`}}}.V3()
	input.Runtime.InterruptedTurn = true
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())}).Execute, input, &output))

	assert.Zero(t, executor.runs.Load())
	require.Len(t, output.ToolResults, 1)
	assert.Equal(t, CancelledByInterruptToolResultContent, output.ToolResults[0].GetContent())
	assert.Equal(t, "theirs", getToolCallResult(t, f.h, id).Content)
}
