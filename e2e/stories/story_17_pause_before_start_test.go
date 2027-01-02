// Copyright (c) 2027 Reliant Labs
//
//go:build e2e

package stories

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	tlog "go.temporal.io/sdk/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/reliant-labs/reliant/internal/workflow/reconciliation"
)

// startedGate holds the run's first activity of one kind until opened: its
// first status report, "started", unless another is named.
type startedGate struct {
	interceptor.WorkerInterceptorBase
	activity string
	once     sync.Once
	reached  chan struct{}
	open     chan struct{}
}

func newStartedGate() *startedGate { return newGateAt("WorkflowStatus") }

func newGateAt(activity string) *startedGate {
	return &startedGate{activity: activity, reached: make(chan struct{}), open: make(chan struct{})}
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
	if activity.GetInfo(ctx).ActivityType.Name == a.gate.activity {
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
		if d.GetWorkflowExecutionInfo().GetCloseTime() != nil {
			h.T.Fatalf("the run ended instead of standing still: %v (row %s)", h.awaitWorkflow(workflowID, nil), h.run(workflowID).Status)
		}
		still := d.GetPendingWorkflowTask() == nil && len(d.GetPendingActivities()) == 0
		return still, fmt.Sprintf("execution=%s row=%s task=%v activities=%v", d.GetWorkflowExecutionInfo().GetStatus(), h.run(workflowID).Status,
			d.GetPendingWorkflowTask(), d.GetPendingActivities())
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

// waitReached waits until the run is at the gate.
func (g *startedGate) waitReached(h *Harness) {
	h.T.Helper()
	h.eventually("the run to reach "+g.activity, func() (bool, string) {
		select {
		case <-g.reached:
			return true, ""
		default:
			return false, "not yet"
		}
	})
}

// startUpdates counts the "started" notices the chat's clients were sent.
func (h *Harness) startUpdates(chatID string) (n int) {
	h.T.Helper()
	require.NoError(h.T, h.Stack.Repo.ORM().Bun().NewRaw(
		`SELECT count(*) FROM chat_updates WHERE chat_id = ? AND data LIKE '%"status":"started"%'`, chatID).Scan(h.Ctx, &n))
	return n
}

// Story 17: a chat is paused or stopped before its run has reported that it
// started. The report does not take the pause back.
func TestStory17_StoppedBeforeItStarted(t *testing.T) {
	t.Parallel()

	start := func(t *testing.T) (h *Harness, gate *startedGate, chatID, workflowID string) {
		gate = newStartedGate()
		h = newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithWorkerInterceptor(gate))
		created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
		gate.waitReached(h)
		return h, gate, created.Chat.Id, created.WorkflowId
	}
	// paused is start with the chat paused first and the run standing still.
	paused := func(t *testing.T) (h *Harness, chatID, workflowID string) {
		h, gate, chatID, workflowID := start(t)
		h.pauseChat(chatID)
		close(gate.open)
		h.waitStandingStill(workflowID)
		require.Empty(t, h.LLM.StreamCalls(), "the run stopped before its first step")
		require.Equal(t, db.Paused(), h.run(workflowID).Status)
		require.Equal(t, 1, h.startUpdates(chatID), "the start is still announced")
		require.NotEmpty(t, *h.Chat(chatID).RunID)
		return h, chatID, workflowID
	}

	t.Run("one resume finishes it", func(t *testing.T) {
		t.Parallel()
		h, chatID, workflowID := paused(t)
		rec := h.reconciler()
		for range 5 {
			res := rec.ReconcileWorkflow(h.Ctx, h.run(workflowID))
			require.NoError(t, res.Error)
			require.False(t, res.WasStale)
		}
		require.Equal(t, db.Paused(), h.run(workflowID).Status)

		h.resumeChat(chatID)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		assert.Len(t, h.LLM.StreamCalls(), 1)
	})

	t.Run("even before its definition was loaded", func(t *testing.T) {
		t.Parallel()
		gate := newGateAt("ActivityLoadWorkflow")
		h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithWorkerInterceptor(gate))
		created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
		chatID, workflowID := created.Chat.Id, created.WorkflowId
		gate.waitReached(h)
		h.pauseChat(chatID)
		close(gate.open)
		h.waitStandingStill(workflowID)
		require.Equal(t, db.Paused(), h.run(workflowID).Status)

		h.resumeChat(chatID)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
	})

	// Of pauses and resumes the run has not read yet, the last one stands.
	t.Run("resumed and paused again, it stays paused", func(t *testing.T) {
		t.Parallel()
		h, gate, chatID, workflowID := start(t)
		h.pauseChat(chatID)
		h.resumeChat(chatID)
		h.pauseChat(chatID)
		close(gate.open)
		h.staysPausedUntilOneResume(chatID, workflowID)
	})

	t.Run("paused twice and resumed, it runs", func(t *testing.T) {
		t.Parallel()
		h, gate, chatID, workflowID := start(t)
		h.pauseChat(chatID)
		h.pauseChat(chatID)
		h.resumeChat(chatID)
		close(gate.open)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		assert.Len(t, h.LLM.StreamCalls(), 1)
	})

	t.Run("a new message resumes it", func(t *testing.T) {
		t.Parallel()
		h, chatID, workflowID := paused(t)
		h.SendMessage(chatID, "And this")
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		calls := h.LLM.StreamCalls()
		require.Len(t, calls, 1, "one turn answers both messages")
	})

	t.Run("cancelled, it ends cancelled", func(t *testing.T) {
		t.Parallel()
		h, gate, _, workflowID := start(t)
		require.NoError(t, h.Stack.Temporal.CancelWorkflow(h.Ctx, workflowID, ""))
		close(gate.open)
		require.Error(t, h.awaitWorkflow(workflowID, nil))
		h.WaitWorkflowStatus(workflowID, db.Cancelled())
		assert.Empty(t, h.LLM.StreamCalls())
	})

	t.Run("neither, it runs", func(t *testing.T) {
		t.Parallel()
		h, gate, chatID, workflowID := start(t)
		close(gate.open)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		assert.Len(t, h.LLM.StreamCalls(), 1)
		assert.Equal(t, 1, h.startUpdates(chatID))
	})
}

// noHistoryClient is a Temporal client that reaches everything but the
// histories of runs; reads counts the tries.
func noHistoryClient(t *testing.T, reads *atomic.Int64) temporalclient.Client {
	t.Helper()
	requireStack(t)
	c, err := temporalclient.Dial(temporalclient.Options{
		HostPort: temporalDev.hostPort, Namespace: temporalNamespace, DataConverter: temporal.NewFlexibleDataConverter(),
		Logger: tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		ConnectionOptions: temporalclient.ConnectionOptions{DialOptions: []grpc.DialOption{grpc.WithChainUnaryInterceptor(
			func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
				if strings.HasSuffix(method, "/GetWorkflowExecutionHistory") {
					reads.Add(1)
					return status.Error(codes.Unavailable, "unreachable")
				}
				return invoke(ctx, method, req, reply, cc, opts...)
			})}},
	})
	require.NoError(t, err)
	t.Cleanup(c.Close)
	return c
}

// A start report that never learns whether its run was stopped leaves the row
// paused. One resume gets the run going, whether it was paused or not.
func TestStory17_ResumedWhenItsHistoryCouldNotBeRead(t *testing.T) {
	t.Parallel()
	for name, paused := range map[string]bool{
		"paused":                           true,
		"over the pause of an earlier run": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int64
			gate := newStartedGate()
			h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithWorkerInterceptor(gate), WithWorkerClient(noHistoryClient(t, &reads)))
			created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
			chatID, workflowID := created.Chat.Id, created.WorkflowId
			gate.waitReached(h)
			if paused {
				h.pauseChat(chatID)
			} else {
				require.NoError(t, store.UpdateWorkflowStatus(h.Ctx, h.Stack.Repo.ORM(), workflowID, db.Paused()))
			}
			close(gate.open)
			h.eventually("the start to be reported", func() (bool, string) { return h.startUpdates(chatID) == 1, "not yet" })
			require.Equal(t, db.Paused(), h.run(workflowID).Status)
			require.GreaterOrEqual(t, reads.Load(), int64(3))
			require.Empty(t, h.LLM.StreamCalls())

			h.resumeChat(chatID)
			h.WaitTemporalWorkflowDone(workflowID)
			h.WaitWorkflowStatus(workflowID, db.Completed())
			assert.Len(t, h.LLM.StreamCalls(), 1)
		})
	}
}

// requireNoStepAsked checks that the run never asked for its first step. That
// the model was not called says less: a step of a run whose row reads paused is
// refused, also when the run itself went on.
func (h *Harness) requireNoStepAsked(workflowID string) {
	h.T.Helper()
	events := h.Stack.Temporal.GetWorkflowHistory(h.Ctx, workflowID, "", false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for events.HasNext() {
		event, err := events.Next()
		require.NoError(h.T, err)
		require.NotEqual(h.T, "CallLLM", event.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName(), "the run went past its pause")
	}
}

// staysPausedUntilOneResume checks that the run and its row are both paused with
// no step started, and that one resume finishes the run.
func (h *Harness) staysPausedUntilOneResume(chatID, workflowID string) {
	h.T.Helper()
	h.waitStandingStill(workflowID)
	require.Equal(h.T, db.Paused(), h.run(workflowID).Status)
	h.requireNoStepAsked(workflowID)

	h.resumeChat(chatID)
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.Len(h.T, h.LLM.StreamCalls(), 1)
}

// The last of several pauses and resumes stands also when they come while the
// run waits for its machine, which can take days.
func TestStory17_PausedAndResumedWhileWaitingForItsMachine(t *testing.T) {
	t.Parallel()
	wait := func(t *testing.T) (h *Harness, machine *startingMachine, chatID, workflowID string) {
		machine = &startingMachine{}
		h = newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithToolExecutor(toolexec.NewRemoteExecutor(machine)))
		created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
		h.eventually("the run to ask for its machine", func() (bool, string) { return machine.asked.Load(), "not asked" })
		return h, machine, created.Chat.Id, created.WorkflowId
	}

	t.Run("paused again, it stays paused", func(t *testing.T) {
		t.Parallel()
		h, machine, chatID, workflowID := wait(t)
		h.pauseChat(chatID)
		h.resumeChat(chatID)
		h.pauseChat(chatID)
		machine.up.Store(true)
		h.staysPausedUntilOneResume(chatID, workflowID)
	})

	t.Run("resumed last, it runs", func(t *testing.T) {
		t.Parallel()
		h, machine, chatID, workflowID := wait(t)
		h.pauseChat(chatID)
		h.pauseChat(chatID)
		h.resumeChat(chatID)
		machine.up.Store(true)
		h.WaitTemporalWorkflowDone(workflowID)
		h.WaitWorkflowStatus(workflowID, db.Completed())
		assert.Len(t, h.LLM.StreamCalls(), 1)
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

// The same after the first minute of the wait, when each further look at the
// machine is a new activity.
func TestStory17_PausedLongIntoTheWaitForItsMachine(t *testing.T) {
	t.Parallel()
	machine := &startingMachine{}
	h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is the answer."}), WithToolExecutor(toolexec.NewRemoteExecutor(machine)))
	created := h.StartChat("builtin://agent", "Answer this", map[string]any{"mode": "auto"})
	chatID, workflowID := created.Chat.Id, created.WorkflowId
	h.eventually("the run to ask for its machine", func() (bool, string) { return machine.asked.Load(), "not asked" })
	// The first look lasts a minute, longer than a story may go without an
	// activity (stallTimeout), so this wait has a clock of its own.
	require.Eventually(t, func() bool {
		d, err := temporal.DescribeExecution(h.Ctx, h.Stack.Temporal, workflowID, "")
		return err == nil && d.GetPendingWorkflowTask() == nil && len(d.GetPendingActivities()) == 0
	}, 2*time.Minute, time.Second, "the first look ends and the run sleeps")

	h.pauseChat(chatID)
	machine.up.Store(true)
	require.NoError(t, h.Stack.Temporal.SignalWorkflow(h.Ctx, workflowID, "", machinewait.SignalName, machinewait.Signal{Reason: machinewait.ReasonMachineConnected}))
	h.waitStandingStill(workflowID)
	require.Equal(t, db.Paused(), h.run(workflowID).Status)
	require.Empty(t, h.LLM.StreamCalls())

	h.resumeChat(chatID)
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.Len(t, h.LLM.StreamCalls(), 1)
}
