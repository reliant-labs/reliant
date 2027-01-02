// Copyright (c) 2027 Reliant Labs
//
//go:build e2e

package stories

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/reconciliation"
)

// startedGate holds the run's first status report, "started", until opened.
type startedGate struct {
	interceptor.WorkerInterceptorBase
	once    sync.Once
	reached chan struct{}
	open    chan struct{}
}

func newStartedGate() *startedGate {
	return &startedGate{reached: make(chan struct{}), open: make(chan struct{})}
}

func (g *startedGate) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	i := &startedGateInbound{gate: g}
	i.Next = next
	return i
}

type startedGateInbound struct {
	interceptor.ActivityInboundInterceptorBase
	gate *startedGate
}

func (a *startedGateInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).ActivityType.Name == "WorkflowStatus" {
		first := false
		a.gate.once.Do(func() { first = true })
		if first {
			close(a.gate.reached)
			select {
			case <-a.gate.open:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return a.Next.ExecuteActivity(ctx, in)
}

// startingMachine is a machine still coming up until up is set.
type startingMachine struct {
	toolexec.DaemonRouter
	asked atomic.Bool
	up    atomic.Bool
}

func (m *startingMachine) IsDaemonOnline(context.Context, string, *toolexec.DaemonSelector) (bool, error) {
	m.asked.Store(true)
	return m.up.Load(), nil
}

func (m *startingMachine) EnsureAwake(context.Context, string, *toolexec.DaemonSelector) (string, error) {
	if m.up.Load() {
		return "e2e-machine", nil
	}
	return "e2e-machine", fmt.Errorf("your machine is still starting: %w", toolexec.ErrDaemonPending)
}

func (h *Harness) pauseChat(chatID string) {
	h.T.Helper()
	_, err := h.ChatSvc.PauseChat(h.Ctx, connect.NewRequest(&reliantv1.PauseChatRequest{ChatId: chatID}))
	require.NoError(h.T, err, "PauseChat%s", serverCause(err))
}

func (h *Harness) resumeChat(chatID string) {
	h.T.Helper()
	_, err := h.ChatSvc.ResumeChat(h.Ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: chatID}))
	require.NoError(h.T, err, "ResumeChat%s", serverCause(err))
}

// waitStandingStill waits until the run is open with nothing in flight. A
// signal it has not handled yet is a pending workflow task.
func (h *Harness) waitStandingStill(workflowID string) {
	h.T.Helper()
	h.eventually("the run to stand still", func() (bool, string) {
		d, err := temporal.DescribeExecution(h.Ctx, h.Stack.Temporal, workflowID, "")
		if err != nil {
			return false, err.Error()
		}
		still := d.GetWorkflowExecutionInfo().GetCloseTime() == nil && d.GetPendingWorkflowTask() == nil && len(d.GetPendingActivities()) == 0
		return still, fmt.Sprintf("task=%v activities=%v", d.GetPendingWorkflowTask(), d.GetPendingActivities())
	})
}

func (h *Harness) run(workflowID string) *db.Workflow {
	h.T.Helper()
	wf, err := store.LoadWorkflow(h.Ctx, h.Stack.Repo.ORM(), workflowID)
	require.NoError(h.T, err)
	return wf
}

// reconciler is the production reconciler with every recovery on and no wait
// before it acts.
func (h *Harness) reconciler() *reconciliation.Reconciler {
	h.T.Helper()
	repo := h.Stack.Repo
	cfg := reconciliation.DefaultConfig()
	cfg.Namespace = temporalNamespace
	cfg.TaskQueue = h.Stack.Temporal.(storyTemporalClient).taskQueue
	cfg.ProgressStallPasses, cfg.ProgressStallWindow = 1, time.Nanosecond
	cfg.Interventions = true
	mail := store.NewAgentMessageExtStore(repo.ORM())
	return reconciliation.New(reconciliation.Deps{
		Store: catalogpintest.Repo(h.T, repo), Messages: messagewrite.Over(repo),
		Chats: store.NewChatsWithActivityExtStore(repo.ORM()), PendingApprovals: store.NewApprovalExtStore(repo.ORM()),
		ToolCalls: store.NewToolCallExtStore(repo.ORM()), RunEvents: runevents.NewStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Daemons: store.NewDaemonExtStore(repo.ORM()), Temporal: h.Stack.Temporal, Config: cfg,
		Mailbox: agentmailbox.New(agentmailbox.Deps{Store: mail, Announcer: chatupdates.Over(repo)}), Orphans: mail,
	})
}

// Story 17: a chat is paused before its run has reported that it started. The
// run keeps the pause and stops before its first step, but its own report then
// puts the row back to running. Pausing again makes the row right.
func TestStory17_PausedBeforeItStarted(t *testing.T) {
	t.Parallel()

	// start returns a chat whose run stands still with its row reading running.
	start := func(t *testing.T) (*Harness, string, string) {
		gate := newStartedGate()
		h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithWorkerInterceptor(gate))
		created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
		chatID, workflowID := created.Chat.Id, created.WorkflowId
		h.eventually("the run to report that it started", func() (bool, string) {
			select {
			case <-gate.reached:
				return true, ""
			default:
				return false, "not yet"
			}
		})
		h.pauseChat(chatID)
		require.Equal(t, db.Paused(), h.run(workflowID).Status)
		close(gate.open)
		h.waitStandingStill(workflowID)
		require.Empty(t, h.LLM.StreamCalls(), "the run stopped before its first step")
		require.Equal(t, db.Active(), h.run(workflowID).Status, "its own report put the row back to running")
		return h, chatID, workflowID
	}

	t.Run("pausing again makes the row right", func(t *testing.T) {
		t.Parallel()
		h, chatID, workflowID := start(t)

		// A row that reads running is only woken, not resumed.
		h.resumeChat(chatID)
		h.waitStandingStill(workflowID)
		require.Empty(t, h.LLM.StreamCalls(), "Resume does not reach the pause")

		h.pauseChat(chatID)
		h.waitStandingStill(workflowID)
		require.Equal(t, db.Paused(), h.run(workflowID).Status)
		rec := h.reconciler()
		for range 5 {
			res := rec.ReconcileWorkflow(h.Ctx, h.run(workflowID))
			require.NoError(t, res.Error)
			require.False(t, res.WasStale)
		}
		require.Equal(t, db.Paused(), h.run(workflowID).Status)

		// Paused twice, one resume is enough.
		h.resumeChat(chatID)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		assert.Len(t, h.LLM.StreamCalls(), 1)
	})

	t.Run("left alone, the run is taken for a stalled one", func(t *testing.T) {
		t.Parallel()
		h, _, workflowID := start(t)
		rec := h.reconciler()
		stalled := false
		for i := 0; i < 5 && !stalled; i++ {
			res := rec.ReconcileWorkflow(h.Ctx, h.run(workflowID))
			require.NoError(t, res.Error)
			stalled = res.ProgressStalled
		}
		assert.True(t, stalled)
		assert.Equal(t, db.Failed(), h.run(workflowID).Status)
	})
}

// A run that waits for its machine has reported that it started, so its row
// stays paused, and it stops once the machine is there.
func TestStory17_PausedWhileWaitingForItsMachine(t *testing.T) {
	t.Parallel()
	machine := &startingMachine{}
	h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithToolExecutor(toolexec.NewRemoteExecutor(machine)))
	created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
	chatID, workflowID := created.Chat.Id, created.WorkflowId
	h.eventually("the run to ask for its machine", func() (bool, string) { return machine.asked.Load(), "not asked" })

	h.pauseChat(chatID)
	machine.up.Store(true)
	h.waitStandingStill(workflowID)
	require.Empty(t, h.LLM.StreamCalls(), "the run stopped before its first step")
	require.Equal(t, db.Paused(), h.run(workflowID).Status)

	h.resumeChat(chatID)
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.Len(t, h.LLM.StreamCalls(), 1)
}
