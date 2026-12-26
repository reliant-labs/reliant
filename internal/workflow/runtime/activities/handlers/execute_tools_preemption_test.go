// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	dbstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// waitingExecutor stands in for the real executor. A call the activity armed
// for preemption parks — as shell_wait does — until its preemption fires, then
// answers with onPreempt; past budget it gives up as if its wait ran out. Any
// other call returns at once.
type waitingExecutor struct {
	budget    time.Duration
	onPreempt func() (*toolexec.ToolResult, error)

	mu    sync.Mutex
	armed map[string]bool
	// started closes when the first armed call is parked.
	started   chan struct{}
	startOnce sync.Once
	// entered records executor dispatch for deterministic batch scheduling tests.
	entered chan string
}

// longBudget is the wait budget of a test whose wait must be ended early. It is
// only reached when that fails, and the answer then says so ("waited out its
// budget"), so no test here has to time the call.
const longBudget = time.Minute

func newWaitingExecutor(budget time.Duration) *waitingExecutor {
	return &waitingExecutor{
		budget: budget,
		onPreempt: func() (*toolexec.ToolResult, error) {
			return &toolexec.ToolResult{Success: true, Content: "Stopped waiting on process p1 after 1s. It is STILL RUNNING and has not been killed."}, nil
		},
		armed:   map[string]bool{},
		started: make(chan struct{}),
	}
}

func (e *waitingExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	preempt := tools.PreemptionFrom(ctx)
	e.mu.Lock()
	e.armed[req.ToolCallID] = preempt != nil
	e.mu.Unlock()
	if e.entered != nil {
		e.entered <- req.ToolCallID
	}
	if preempt == nil {
		return &toolexec.ToolResult{Success: true, Content: "ran to completion"}, nil
	}

	e.startOnce.Do(func() { close(e.started) })
	select {
	case <-preempt:
		return e.onPreempt()
	case <-time.After(e.budget):
		return &toolexec.ToolResult{Success: true, Content: "waited out its budget"}, nil
	}
}

func (e *waitingExecutor) Close() error { return nil }

func (e *waitingExecutor) wasArmed(toolCallID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.armed[toolCallID]
}

// testPreemptionPoll stands in for preemptionPollInterval (1s), which would
// make every preempted wait here cost a second of nothing.
const testPreemptionPoll = 50 * time.Millisecond

func newPreemptionTestActivity(store ExecuteToolsStore, rows WorkspaceRows, toolCalls ToolCalls, preemption MailboxPreempter, executor toolexec.ToolExecutor) *ExecuteToolsActivity {
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: store, Rows: rows, ToolCalls: toolCalls, ToolExecutor: executor, Preemption: preemption})
	a.preemptionPoll = testPreemptionPoll
	return a
}

func (f *durableStatusFixture) runBatch(t *testing.T, executor toolexec.ToolExecutor, calls ...message.ToolCall) *ExecuteToolsOutput {
	t.Helper()
	var output ExecuteToolsOutput
	err := f.h.ExecuteActivity(newPreemptionTestActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), dbstore.NewAgentMessageExtStore(f.h.Repo().ORM()), executor).Execute, ExecuteToolsInput{
		ChatID:    f.chatID,
		Thread:    f.chatID,
		ToolCalls: calls,
	}, &output)
	require.NoError(t, err)
	return &output
}

// queueMessage puts a message in the thread's mailbox, the way every sender
// does — SendMessage to a live run, SendAgentMessage, spawn_send, a sub-agent's
// report.
func (f *durableStatusFixture) queueMessage(t *testing.T) string {
	t.Helper()
	id := uuid.New().String()
	require.NoError(t, dbstore.EnqueueAgentMessage(context.Background(), f.h.Repo().ORM(), &core.AgentMessage{
		ID:           id,
		ChatID:       f.chatID,
		FromThreadID: f.chatID,
		ToThreadID:   f.chatID,
		Kind:         core.AgentMessageKindHumanMessage,
		Body:         "stop waiting and look at this",
		Status:       core.AgentMessageStatusQueued,
		CreatedAt:    time.Now(),
	}))
	return id
}

func waitCall() message.ToolCall {
	return message.ToolCall{ID: "toolu_" + uuid.New().String(), Name: tools.ToolShellWait, Input: `{"process_id":"p1"}`}
}

// THE FEATURE. A message that arrives while the thread waits ends the wait
// within a poll, and the tool's own answer comes back as a completed result
// saying why it came early. The message itself is left queued: delivering it
// is the next turn's job, not preemption's.
func TestPreemption_AMessageEndsAWaitEarly(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	ctx := context.Background()

	executor := newWaitingExecutor(longBudget)
	call := waitCall()
	// The id comes back on a channel: the batch sees the queued message
	// through the database, which gives the race detector no happens-before
	// edge to the goroutine's write.
	messageIDs := make(chan string, 1)
	go func() {
		<-executor.started
		messageIDs <- f.queueMessage(t)
	}()

	output := f.runBatch(t, executor, call)

	require.Len(t, output.ToolResults, 1)
	got := output.ToolResults[0]
	assert.False(t, got.GetIsError(), "being preempted is not a failure: %s", got.GetContent())
	assert.Contains(t, got.GetContent(), "STILL RUNNING", "the tool's own answer is kept")
	assert.Contains(t, got.GetContent(), preemptedNote, "and says why it came early")

	row, err := rowreads.Of(f.h.Repo()).GetToolCall(ctx, call.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
	result := getToolCallResult(t, f.h, call.ID)
	require.NotNil(t, result)
	assert.Equal(t, got.GetContent(), result.Content, "the durable result is what the agent saw")

	msg, err := dbstore.GetAgentMessage(ctx, f.h.Repo().ORM(), <-messageIDs)
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusQueued, msg.Status, "preemption must not consume the message; the next turn delivers it")
}

// A preempted call whose answer was lost — a daemon too old to send it back,
// one that never answered — still reports a SUCCESSFUL stopped-early result.
// The call did what it promised; an error would tell the agent its wait failed.
func TestPreemption_ALostAnswerIsStillAStoppedEarlyResult(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	executor := newWaitingExecutor(longBudget)
	executor.onPreempt = func() (*toolexec.ToolResult, error) {
		return &toolexec.ToolResult{Success: false, IsError: true, Content: "Tool execution cancelled", ErrorCode: "CANCELLED"}, nil
	}
	call := waitCall()
	go func() {
		<-executor.started
		f.queueMessage(t)
	}()

	output := f.runBatch(t, executor, call)

	require.Len(t, output.ToolResults, 1)
	assert.False(t, output.ToolResults[0].GetIsError())
	assert.Equal(t, preemptedResultContent, output.ToolResults[0].GetContent())
	row, err := rowreads.Of(f.h.Repo()).GetToolCall(context.Background(), call.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
}

// preemptionBarrierStore controls scheduling at the existing store boundary,
// without slowing down the executor or changing production's poll interval.
type preemptionBarrierStore struct {
	ExecuteToolsStore
	MailboxPreempter
	beforeExecuting func(*core.ToolCall)
	beforePoll      func()
}

func (s *preemptionBarrierStore) UpdateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	if call.Status == core.ToolCallStatusExecuting && s.beforeExecuting != nil {
		s.beforeExecuting(call)
	}
	return s.ExecuteToolsStore.UpdateToolCallStatus(ctx, call)
}

func (s *preemptionBarrierStore) MarkQueuedAgentMessagesPreempting(ctx context.Context, thread string, at time.Time) (int64, error) {
	s.beforePoll()
	return s.MailboxPreempter.MarkQueuedAgentMessagesPreempting(ctx, thread, at)
}

// One message ends EVERY wait, including a sibling still preparing to execute.
// Both schedules are legal: running waits retain their own answer; a wait not
// yet dispatched reports the successful stopped-early fallback without running.
func TestPreemption_OneMessageEndsEveryWaitInTheBatch(t *testing.T) {
	t.Parallel()

	for _, lateSibling := range []bool{false, true} {
		name := "both already running"
		if lateSibling {
			name = "sibling not yet dispatched"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupDurableStatusFixture(t)
			defer f.h.Cleanup()

			f.queueMessage(t)
			executor := newWaitingExecutor(longBudget)
			executor.entered = make(chan string, 2)
			first, second := waitCall(), waitCall()
			ready := make(chan struct{})
			store := &preemptionBarrierStore{ExecuteToolsStore: rowreads.WithRepo(f.h.Repo()), MailboxPreempter: dbstore.NewAgentMessageExtStore(f.h.Repo().ORM()), beforePoll: func() { <-ready }}
			if lateSibling {
				preempted := make(chan struct{})
				answer := executor.onPreempt
				executor.onPreempt = func() (*toolexec.ToolResult, error) {
					close(preempted)
					return answer()
				}
				store.beforeExecuting = func(call *core.ToolCall) {
					if call.ID == second.ID {
						close(ready)
						// Only the first call observing preemption releases the
						// sibling's executing upsert, before its batch.fired check.
						<-preempted
					}
				}
			} else {
				go func() {
					<-executor.entered
					<-executor.entered
					close(ready)
				}()
			}

			var output ExecuteToolsOutput
			err := f.h.ExecuteActivity(newPreemptionTestActivity(store, workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), store, executor).Execute, ExecuteToolsInput{
				ChatID: f.chatID, Thread: f.chatID, ToolCalls: []message.ToolCall{first, second},
			}, &output)
			require.NoError(t, err)
			require.Len(t, output.ToolResults, 2)
			seen := make(map[string]bool)
			for _, got := range output.ToolResults {
				id := got.GetToolCallId()
				assert.Contains(t, []string{first.ID, second.ID}, id)
				assert.False(t, seen[id], "each batch wait must return exactly once")
				seen[id] = true
				want := "Stopped waiting on process p1 after 1s. It is STILL RUNNING and has not been killed." + preemptedNote
				if lateSibling && id == second.ID {
					want = preemptedResultContent
					assert.False(t, executor.wasArmed(id), "a sibling must not dispatch after preemption")
				} else {
					assert.True(t, executor.wasArmed(id), "the running wait must observe preemption")
				}
				assert.False(t, got.GetIsError(), "preemption is successful: %s", id)
				assert.Equal(t, want, got.GetContent(), "call %s", id)
				row, err := rowreads.Of(f.h.Repo()).GetToolCall(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
				result := getToolCallResult(t, f.h, id)
				require.NotNil(t, result)
				assert.Equal(t, want, result.Content, "durable result must match the batch answer")
				assert.False(t, result.IsError)
			}
		})
	}
}

// Only preemptable tools are armed. Preempting anything else would cut short
// work that has effects — a `shell` command stopped halfway.
func TestPreemption_OnlyPreemptableToolsAreArmed(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	executor := newWaitingExecutor(0)
	wait := waitCall()
	view := message.ToolCall{ID: "toolu_" + uuid.New().String(), Name: tools.ToolView, Input: `{"file_path":"/tmp/x"}`}

	f.runBatch(t, executor, wait, view)

	assert.True(t, executor.wasArmed(wait.ID), "shell_wait is preemptable")
	assert.False(t, executor.wasArmed(view.ID), "view is not")
}

// A message preempts once. One the drain cannot deliver stays queued, and if
// its presence alone ended every wait, the agent would loop on one-second
// waits and LLM turns for as long as it stayed. Already spent, it lets the
// wait run.
func TestPreemption_AMessagePreemptsOnlyOnce(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	ctx := context.Background()

	f.queueMessage(t)
	marked, err := dbstore.MarkQueuedAgentMessagesPreempting(ctx, f.h.Repo().ORM(), f.chatID, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 1, marked)

	// Ten mailbox checks: a spent message that still preempted would be seen.
	executor := newWaitingExecutor(10 * testPreemptionPoll)
	output := f.runBatch(t, executor, waitCall())

	require.Len(t, output.ToolResults, 1)
	assert.Equal(t, "waited out its budget", output.ToolResults[0].GetContent(),
		"a message that already preempted one wait must not preempt another")
}

func TestPreemptedOutcome(t *testing.T) {
	t.Parallel()

	t.Run("keeps a clean answer and says why it came early", func(t *testing.T) {
		got := preemptedOutcome(&toolexec.ToolResult{Success: true, Content: "still running", Metadata: `{"process_id":"p1"}`}, nil)
		assert.True(t, got.Success)
		assert.Equal(t, "still running"+preemptedNote, got.Content)
		assert.JSONEq(t, `{"process_id":"p1","preempted":true}`, got.Metadata)
	})

	t.Run("stands in for a lost answer", func(t *testing.T) {
		for name, res := range map[string]*toolexec.ToolResult{
			"cancelled":  {Success: false, IsError: true, Content: "Tool execution cancelled"},
			"tool error": {Success: true, IsError: true, Content: "Failed to list processes: context canceled"},
			"no result":  nil,
		} {
			got := preemptedOutcome(res, nil)
			assert.True(t, got.Success, name)
			assert.False(t, got.IsError, name)
			assert.Equal(t, preemptedResultContent, got.Content, name)
			var meta map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.Metadata), &meta), name)
			assert.Equal(t, true, meta["preempted"], name)
		}
	})

	t.Run("leaves metadata that is not an object alone", func(t *testing.T) {
		assert.Equal(t, "not json", withPreemptedMetadata("not json"))
	})
}

// releaseBatch runs calls with release as the thread's recorded wait release
// key, the way the workflow leaves it (runtime/wait_release.go).
func (f *durableStatusFixture) releaseBatch(t *testing.T, release string, executor toolexec.ToolExecutor, calls ...message.ToolCall) *ExecuteToolsOutput {
	t.Helper()
	threads := dbstore.NewThreadExtStore(f.h.Repo().ORM())
	_, err := NewReleaseThreadWaitsActivity(ReleaseThreadWaitsDeps{Waits: threads}).Execute(context.Background(),
		ReleaseThreadWaitsInput{ChatID: f.chatID, Thread: f.chatID, Key: release})
	require.NoError(t, err)
	a := newPreemptionTestActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), dbstore.NewAgentMessageExtStore(f.h.Repo().ORM()), executor)
	a.releases = threads
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(a.Execute, ExecuteToolsInput{ChatID: f.chatID, Thread: f.chatID, ToolCalls: calls}, &output))
	return &output
}

// releaseKeyOf is the key the workflow records for a test batch: the test
// environment's run id, and no step or loop.
func releaseKeyOf(call message.ToolCall) string {
	return types.WaitReleaseKey("default-test-run-id", "", 0, call.ID)
}

// A release for a continue-as-new handoff ends the wait, keeps the tool's own
// answer and succeeds, and says no message arrived.
func TestPreemption_AHandoffReleaseEndsAWaitEarly(t *testing.T) {
	t.Parallel()

	for name, lost := range map[string]bool{"answered": false, "answer lost": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupDurableStatusFixture(t)
			defer f.h.Cleanup()

			executor := newWaitingExecutor(longBudget)
			want := "Stopped waiting on process p1 after 1s. It is STILL RUNNING and has not been killed." + releasedNote
			if lost {
				executor.onPreempt = func() (*toolexec.ToolResult, error) {
					return &toolexec.ToolResult{Success: false, IsError: true, Content: "Tool execution cancelled"}, nil
				}
				want = releasedResultContent
			}
			call := waitCall()

			output := f.releaseBatch(t, releaseKeyOf(call), executor, call)

			require.Len(t, output.ToolResults, 1)
			got := output.ToolResults[0]
			assert.False(t, got.GetIsError(), "a release is not a failure: %s", got.GetContent())
			assert.Equal(t, want, got.GetContent())
			assert.NotContains(t, got.GetContent(), "message", "no message arrived")
			row, err := rowreads.Of(f.h.Repo()).GetToolCall(context.Background(), call.ID)
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusCompleted, row.Status)
			result := getToolCallResult(t, f.h, call.ID)
			require.NotNil(t, result)
			assert.Equal(t, want, result.Content)
		})
	}
}

// The release names one dispatch. One left by an earlier batch must not end
// this batch's wait, or the thread could never wait again.
func TestPreemption_AnEarlierBatchsReleaseEndsNothing(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	executor := newWaitingExecutor(10 * testPreemptionPoll)
	output := f.releaseBatch(t, releaseKeyOf(waitCall()), executor, waitCall())

	require.Len(t, output.ToolResults, 1)
	assert.Equal(t, "waited out its budget", output.ToolResults[0].GetContent())
}

// A release ends the batch's waits only: a call with effects runs to its end.
func TestPreemption_AReleaseLeavesOtherCallsRunning(t *testing.T) {
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()

	executor := newWaitingExecutor(longBudget)
	wait := waitCall()
	shell := message.ToolCall{ID: "toolu_" + uuid.New().String(), Name: tools.ShellToolName, Input: `{"command":"make"}`}

	output := f.releaseBatch(t, releaseKeyOf(wait), executor, shell, wait)

	assert.False(t, executor.wasArmed(shell.ID), "a foreground command is never ended")
	require.Len(t, output.ToolResults, 2)
	for _, got := range output.ToolResults {
		if got.GetToolCallId() == shell.ID {
			assert.Equal(t, "ran to completion", got.GetContent())
		} else {
			assert.Contains(t, got.GetContent(), releasedNote)
		}
	}
}

// The workflow releases by name (types.IsWaitTool) what the activity can end
// (tools.IsPreemptable): a tool in one and not the other would be released and
// keep waiting, or be endable and never released.
func TestWaitToolsAreThePreemptableTools(t *testing.T) {
	t.Parallel()

	for _, def := range tools.GetToolRegistry() {
		assert.Equal(t, def.Preemptable, types.IsWaitTool(def.Name), "tool %s", def.Name)
	}
}
