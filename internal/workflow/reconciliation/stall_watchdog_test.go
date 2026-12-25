// Copyright (c) 2026 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"testing"
	"time"

	activitypb "go.temporal.io/api/activity/v1"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	sdkpb "go.temporal.io/api/sdk/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// fakeTerminator records the executions the watchdog stops, and answers
// with err.
type fakeTerminator struct {
	mu    sync.Mutex
	calls [][3]string
	err   error
}

func (f *fakeTerminator) TerminateExecution(_ context.Context, chatID, workflowID, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [3]string{chatID, workflowID, runID})
	return f.err
}

// fakeStallRecorder keeps the durable records, converging on a repeat of the
// same (workflow, step, node path, source) as the unique index does.
type fakeStallRecorder struct {
	mu   sync.Mutex
	rows []*db.NodeObservation
	seen map[string]bool
}

func (f *fakeStallRecorder) InsertNodeObservation(_ context.Context, obs *db.NodeObservation, _ int) (db.NodeObservationWrite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := obs.WorkflowID + "|" + obs.StepID + "|" + obs.NodePath + "|" + obs.Source
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[key] {
		return db.NodeObservationDuplicate, nil
	}
	f.seen[key] = true
	f.rows = append(f.rows, obs)
	return db.NodeObservationStored, nil
}

// countingQuestions counts the watchdog's user-input reads.
type countingQuestions struct {
	*mockRepo
	calls int
}

func (c *countingQuestions) ListPendingQuestionsByChat(ctx context.Context, chatID string) ([]*db.Question, error) {
	c.calls++
	return c.mockRepo.ListPendingQuestionsByChat(ctx, chatID)
}

type stallHarness struct {
	r         *Reconciler
	repo      *mockRepo
	questions *countingQuestions
	temporal  *mockReconcilerTemporalClient
	runs      *fakeTerminator
	records   *fakeStallRecorder
	deps      Deps
	wf        *db.Workflow
	now       time.Time
}

const (
	stallChat = "chat-stall"
	stallWF   = "wf-stall"
	stallRun  = "run-1"
)

func newStallHarness(t *testing.T, mode StallWatchdogMode) *stallHarness {
	t.Helper()
	return newStallHarnessRecordingTo(t, mode, nil)
}

// newStallHarnessRecordingTo is newStallHarness whose records go to rec (nil:
// the harness's fakeStallRecorder).
func newStallHarnessRecordingTo(t *testing.T, mode StallWatchdogMode, rec StallRecorder) *stallHarness {
	t.Helper()
	repo := newMockRepo()
	running := int(reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING)
	repo.chats[stallChat] = &db.Chat{ID: stallChat, UserID: "u-1", Activity: &running}
	tc := &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{}}
	tc.setPollersActive(true)
	h := &stallHarness{
		repo:      repo,
		questions: &countingQuestions{mockRepo: repo},
		temporal:  tc,
		runs:      &fakeTerminator{},
		records:   &fakeStallRecorder{},
		wf:        &db.Workflow{ID: stallWF, ChatID: stallChat, Thread: "main", WorkflowName: "pr-fix", Status: db.Active()},
		now:       time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	cfg := DefaultConfig()
	cfg.StallWatchdog = mode
	if rec == nil {
		rec = h.records
	}
	h.deps = Deps{
		Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo,
		Questions: h.questions, Temporal: tc, Config: cfg, Mailbox: repo, Orphans: repo,
		Runs: h.runs, Observations: rec,
	}
	h.restart()
	h.describe(stallRun, 42)
	h.started(t, stallRun, freshInput())
	return h
}

// restart is a new api server: nothing the last one held in memory, over the
// same database and Temporal.
func (h *stallHarness) restart() {
	h.r = New(h.deps)
	h.r.clock = func() time.Time { return h.now }
}

// freshInput is the start input of a fresh run of the workflow: no resume,
// nothing carried.
func freshInput() wfruntime.WorkflowInput {
	return wfruntime.WorkflowInput{ChatID: stallChat, WorkflowName: "pr-fix", ExecContext: &wfruntime.ExecutionContext{Thread: "main"}}
}

// startedEvent is the start event of an execution started with input,
// encoded as the Temporal client encodes it.
func startedEvent(t *testing.T, input wfruntime.WorkflowInput) *historypb.HistoryEvent {
	t.Helper()
	payloads, err := rtemporal.NewFlexibleDataConverter().ToPayloads(input)
	require.NoError(t, err)
	return &historypb.HistoryEvent{
		EventId:   1,
		EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{Input: payloads},
		},
	}
}

// started sets the history of execution runID: its start event, for input,
// then the events given, all as of now.
func (h *stallHarness) started(t *testing.T, runID string, input wfruntime.WorkflowInput, then ...*historypb.HistoryEvent) {
	t.Helper()
	h.temporal.mu.Lock()
	defer h.temporal.mu.Unlock()
	if h.temporal.historyByRun == nil {
		h.temporal.historyByRun = map[string][]*historypb.HistoryEvent{}
	}
	events := append([]*historypb.HistoryEvent{startedEvent(t, input)}, then...)
	for _, ev := range events {
		ev.EventTime = timestamppb.New(h.now)
	}
	h.temporal.historyByRun[runID] = events
}

// describe sets what Temporal reports for the run: running, at historyLength
// events, with nothing pending.
func (h *stallHarness) describe(runID string, historyLength int64) *workflowservice.DescribeWorkflowExecutionResponse {
	resp := makeRunningDescribeResp(runID)
	resp.WorkflowExecutionInfo.HistoryLength = historyLength
	h.temporal.mu.Lock()
	h.temporal.describeResponses[stallWF] = mockDescribeResponse{resp: resp}
	h.temporal.mu.Unlock()
	return resp
}

// pass runs one reconcile of the run at now.
func (h *stallHarness) pass(t *testing.T) *ReconciliationResult {
	t.Helper()
	return h.r.ReconcileWorkflow(context.Background(), h.wf)
}

// stallAfter runs a pass that starts the streak, then the poll loop's passes
// over the last stretch before d has passed, and one when it has. It returns
// the pass that stopped the run, else the last.
func (h *stallHarness) stallAfter(t *testing.T, d time.Duration) *ReconciliationResult {
	t.Helper()
	h.pass(t)
	end := h.now.Add(d)
	h.now = end.Add(-2 * StallSettle)
	for ; h.now.Before(end); h.now = h.now.Add(30 * time.Second) {
		if res := h.pass(t); res.StallTerminated {
			return res
		}
	}
	return h.pass(t)
}

func TestParseStallWatchdogMode(t *testing.T) {
	for in, want := range map[string]StallWatchdogMode{"": StallWatchdogOff, "off": StallWatchdogOff, " report ": StallWatchdogReport, "enforce": StallWatchdogEnforce} {
		got, err := ParseStallWatchdogMode(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"on", "true", "Enforce", "audit"} {
		got, err := ParseStallWatchdogMode(bad)
		require.Error(t, err, bad)
		assert.Equal(t, StallWatchdogOff, got, "an unknown mode never turns the watchdog on")
	}
}

func TestStallWatchdog_DefaultsOff(t *testing.T) {
	assert.Equal(t, StallWatchdogMode(""), DefaultConfig().StallWatchdog)
	withConfig := func(cfg *ReconcilerConfig) *Reconciler {
		repo := newMockRepo()
		return New(Deps{
			Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo,
			Questions: repo, Mailbox: repo, Orphans: repo, Config: cfg,
			Temporal: &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{}},
		})
	}
	r := withConfig(DefaultConfig())
	assert.Equal(t, StallWatchdogOff, r.stallMode)

	// An unknown value stays off; enforce with nothing to stop runs through
	// reports instead of failing open or panicking.
	r = withConfig(&ReconcilerConfig{StallWatchdog: "kill"})
	assert.Equal(t, StallWatchdogOff, r.stallMode)
	r = withConfig(&ReconcilerConfig{StallWatchdog: StallWatchdogEnforce})
	assert.Equal(t, StallWatchdogReport, r.stallMode)
}

// Off, a run that would be stalled costs nothing: no streak, no census, no
// chat, question, poller or history read, no record and no stop.
func TestStallWatchdog_OffDoesNoWork(t *testing.T) {
	h := newStallHarness(t, StallWatchdogOff)
	before := anomalyCount(anomalyStallDetected)
	res := h.stallAfter(t, 24*time.Hour)

	assert.False(t, res.StallTerminated)
	assert.Empty(t, h.r.stallObservations, "off keeps no streak")
	assert.Zero(t, h.questions.calls, "off reads no user-input wait")
	assert.Zero(t, h.temporal.describeTaskQueueCnt, "off checks no pollers")
	assert.Zero(t, h.temporal.getWorkflowHistoryCnt, "off reads no history")
	assert.Empty(t, h.runs.calls)
	assert.Empty(t, h.records.rows)
	assert.Equal(t, before, anomalyCount(anomalyStallDetected))

	state, err := h.r.getTemporalWorkflowState(context.Background(), stallWF)
	require.NoError(t, err)
	assert.Nil(t, state.PendingActivities, "off takes no pending-activity census")
}

func TestStallWatchdog_ReportRecordsAndChangesNothing(t *testing.T) {
	h := newStallHarness(t, StallWatchdogReport)
	before := anomalyCount(anomalyStallDetected)

	// Within the idle ceiling: nothing.
	h.stallAfter(t, DefaultStallMaxIdle-time.Minute)
	assert.Empty(t, h.records.rows)

	h.now = h.now.Add(2 * time.Minute)
	res := h.pass(t)
	assert.False(t, res.StallTerminated)
	assert.Empty(t, h.runs.calls, "report stops nothing")
	assert.Empty(t, h.repo.savedMessages, "report tells the chat nothing")
	assert.Empty(t, h.repo.updatedStatuses, "report writes no status")
	require.Len(t, h.records.rows, 1)
	row := h.records.rows[0]
	assert.Equal(t, db.NodeObservationSourceReconciler, row.Source)
	assert.Equal(t, stallRecordStepID, row.StepID)
	assert.Equal(t, stallWF, row.WorkflowID)
	assert.Equal(t, stallRun, row.RunID, "a fresh run's id is its Temporal run id, as its node observations carry")
	assert.Equal(t, stallChat, row.ChatID)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Attributes), &attrs))
	assert.Equal(t, "detected", attrs["reliant.stall.outcome"])
	assert.Equal(t, "stalled: no node in flight for 2h1m0s", attrs["reliant.stall.reason"])
	assert.Equal(t, stallRun, attrs["reliant.stall.temporal_run_id"])
	assert.Equal(t, before+1, anomalyCount(anomalyStallDetected))

	// Idempotent: later passes of the same streak report nothing more.
	for i := 0; i < 3; i++ {
		h.now = h.now.Add(time.Hour)
		h.pass(t)
	}
	assert.Len(t, h.records.rows, 1)
	assert.Equal(t, before+1, anomalyCount(anomalyStallDetected))
}

func TestStallWatchdog_EnforceStopsTheExactExecutionOnce(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	before := anomalyCount(anomalyStallTerminated)

	res := h.stallAfter(t, DefaultStallMaxIdle)
	require.True(t, res.StallTerminated)
	require.Equal(t, [][3]string{{stallChat, stallWF, stallRun}}, h.runs.calls, "stops exactly the execution the streak watched")
	require.Len(t, h.repo.savedMessages, 1)
	assert.Contains(t, h.repo.savedMessages[0].content, "stalled: no node in flight for 2h0m0s")
	require.Len(t, h.records.rows, 1)
	assert.Contains(t, h.records.rows[0].Attributes, `"reliant.stall.outcome":"terminated"`)
	assert.Equal(t, before+1, anomalyCount(anomalyStallTerminated))

	// Temporal still says running on the next pass (the cancel is on its
	// way): the same streak is never stopped twice.
	h.now = h.now.Add(time.Minute)
	assert.False(t, h.pass(t).StallTerminated)
	assert.Len(t, h.runs.calls, 1)
	assert.Len(t, h.records.rows, 1)
}

// A newer execution replaced the stalled one (a person's turn, a later
// chain): TerminateExecution refuses it, and nothing is recorded or said.
func TestStallWatchdog_EnforceLeavesANewerExecutionAlone(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	h.runs.err = runs.ErrExecutionNotCurrent

	res := h.stallAfter(t, DefaultStallMaxIdle)
	assert.False(t, res.StallTerminated)
	require.Len(t, h.runs.calls, 1)
	assert.Equal(t, stallRun, h.runs.calls[0][2])
	assert.Empty(t, h.records.rows)
	assert.Empty(t, h.repo.savedMessages)
	h.now = h.now.Add(StallSettle)
	h.pass(t)
	assert.Len(t, h.runs.calls, 1, "and it is not tried again")

	// The newer execution starts its own streak; it is not judged by the
	// old one's idle time.
	h.runs.err = nil
	h.describe("run-2", 7)
	h.now = h.now.Add(time.Minute)
	assert.False(t, h.pass(t).StallTerminated)
	assert.Len(t, h.runs.calls, 1)
}

func TestStallWatchdog_EnforceRetriesAFailedStop(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	h.runs.err = errors.New("temporal unavailable")
	assert.False(t, h.stallAfter(t, DefaultStallMaxIdle).StallTerminated)
	assert.Empty(t, h.records.rows)

	h.runs.err = nil
	h.now = h.now.Add(30 * time.Second)
	assert.True(t, h.pass(t).StallTerminated)
	assert.Len(t, h.runs.calls, 2)
}

func TestStallWatchdog_ProgressRestartsTheStreak(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	h.pass(t)
	h.now = h.now.Add(DefaultStallMaxIdle - time.Minute)
	h.describe(stallRun, 43) // a node finished
	h.pass(t)
	h.now = h.now.Add(10 * time.Minute)
	assert.False(t, h.pass(t).StallTerminated, "idle is measured from the last progress")
	assert.Empty(t, h.runs.calls)
}

// A run parked on a person, its machine or a usage limit is never stalled.
func TestStallWatchdog_ParkedRunsAreNeverStopped(t *testing.T) {
	for _, tc := range []struct {
		name string
		park func(h *stallHarness)
	}{
		{"approval", func(h *stallHarness) {
			h.repo.pendingApprovals[stallChat] = []*db.Approval{{ID: "a-1"}}
		}},
		{"question", func(h *stallHarness) {
			h.repo.pendingQuestions[stallChat] = &db.Question{ID: "q-1"}
		}},
		{"awaiting input", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_AWAITING_INPUT)},
		{"waiting for its machine", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_DAEMON)},
		{"queued for a machine", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE)},
		{"usage-limit timer", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT)},
		{"paused row", func(h *stallHarness) {
			h.repo.workflowsByChat[stallChat] = []*db.Workflow{{ID: "child", ChatID: stallChat, Status: db.Paused()}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newStallHarness(t, StallWatchdogEnforce)
			tc.park(h)
			assert.False(t, h.stallAfter(t, 48*time.Hour).StallTerminated)
			assert.Empty(t, h.runs.calls)
			assert.Empty(t, h.records.rows)
		})
	}
}

func chatActivity(a reliantv1.ChatActivity) func(h *stallHarness) {
	return func(h *stallHarness) {
		v := int(a)
		h.repo.chats[stallChat].Activity = &v
	}
}

// In-flight work that is not an activity parks the run while it is pending:
// a child workflow, a nexus operation, a workflow task being processed.
func TestStallWatchdog_PendingChildOrTaskParksTheRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(resp *workflowservice.DescribeWorkflowExecutionResponse)
	}{
		{"child", func(resp *workflowservice.DescribeWorkflowExecutionResponse) {
			resp.PendingChildren = []*workflowpb.PendingChildExecutionInfo{{WorkflowId: "child-1"}}
		}},
		{"nexus", func(resp *workflowservice.DescribeWorkflowExecutionResponse) {
			resp.PendingNexusOperations = []*workflowpb.PendingNexusOperationInfo{{Operation: "op"}}
		}},
		{"workflow task", func(resp *workflowservice.DescribeWorkflowExecutionResponse) {
			resp.PendingWorkflowTask = &workflowpb.PendingWorkflowTaskInfo{State: enums.PENDING_WORKFLOW_TASK_STATE_STARTED, Attempt: 1}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newStallHarness(t, StallWatchdogEnforce)
			tc.set(h.describe(stallRun, 42))
			assert.False(t, h.stallAfter(t, 48*time.Hour).StallTerminated)
			assert.Empty(t, h.runs.calls)
		})
	}
}

// A pending node activity parks the run until its own timeout plus grace:
// the threshold is max(idle ceiling, the in-flight node's timeout + grace).
func TestStallWatchdog_InFlightNodeTimeoutRaisesTheThreshold(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fromHistory bool
	}{{"timeout from the describe", false}, {"timeout from the history", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newStallHarness(t, StallWatchdogEnforce)
			started := h.now
			pa := &workflowpb.PendingActivityInfo{
				ActivityId:      "7",
				ActivityType:    &commonpb.ActivityType{Name: "ExecuteRunStep"},
				State:           enums.PENDING_ACTIVITY_STATE_STARTED,
				ScheduledTime:   timestamppb.New(started),
				LastStartedTime: timestamppb.New(started),
			}
			if tc.fromHistory {
				h.started(t, stallRun, freshInput(), &historypb.HistoryEvent{
					EventType: enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
					Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{
						ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
							ActivityId: "7", StartToCloseTimeout: durationpb.New(3 * time.Hour),
						},
					},
				})
			} else {
				pa.ActivityOptions = &activitypb.ActivityOptions{StartToCloseTimeout: durationpb.New(3 * time.Hour)}
			}
			resp := h.describe(stallRun, 42)
			resp.PendingActivities = []*workflowpb.PendingActivityInfo{pa}

			// Past the idle ceiling, inside the node's 3h + grace.
			assert.False(t, h.stallAfter(t, 3*time.Hour+StallNodeGrace-time.Minute).StallTerminated)
			assert.Empty(t, h.runs.calls)

			h.now = started.Add(3*time.Hour + StallNodeGrace + time.Minute)
			assert.True(t, h.pass(t).StallTerminated, "past the node's timeout + grace")
			// Once per streak: for the timeouts and the run id together, or,
			// with the timeouts described, for the run id alone.
			assert.Equal(t, 1, h.temporal.getWorkflowHistoryCnt, "the history is read once per streak")
			require.Len(t, h.records.rows, 1)
			assert.Equal(t, stallRun, h.records.rows[0].RunID)
		})
	}
}

// pendingRunStep makes the run's describe report a run node in flight since
// now, and returns its scheduled event, marked a keep-alive when asked, as the
// Temporal client encodes it.
func (h *stallHarness) pendingRunStep(t *testing.T, resp *workflowservice.DescribeWorkflowExecutionResponse, id string, timeout time.Duration, keepAlive bool) *historypb.HistoryEvent {
	t.Helper()
	resp.PendingActivities = append(resp.PendingActivities, &workflowpb.PendingActivityInfo{
		ActivityId: id, ActivityType: &commonpb.ActivityType{Name: "ExecuteRunStep"},
		State:         enums.PENDING_ACTIVITY_STATE_STARTED,
		ScheduledTime: timestamppb.New(h.now), LastStartedTime: timestamppb.New(h.now),
		ActivityOptions: &activitypb.ActivityOptions{StartToCloseTimeout: durationpb.New(timeout)},
	})
	ev := &historypb.HistoryEvent{
		EventType: enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{
			ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId: id, StartToCloseTimeout: durationpb.New(timeout),
			},
		},
	}
	if keepAlive {
		summary, err := rtemporal.NewFlexibleDataConverter().ToPayload(types.KeepAliveActivitySummary)
		require.NoError(t, err)
		ev.UserMetadata = &sdkpb.UserMetadata{Summary: summary}
	}
	return ev
}

// The shape of bugs ce840d46 and 5d7a10e5: a run frozen between nodes while
// its 12h lease heartbeat stays in flight. Marked stall_watchdog: ignore, the
// heartbeat is not work, and the run is stalled at the idle ceiling; unmarked,
// it is work until its own timeout.
func TestStallWatchdog_KeepAliveIsNotWorkInFlight(t *testing.T) {
	for _, mode := range []StallWatchdogMode{StallWatchdogReport, StallWatchdogEnforce} {
		h := newStallHarness(t, mode)
		h.started(t, stallRun, freshInput(), h.pendingRunStep(t, h.describe(stallRun, 42), "beat", 12*time.Hour, true))
		h.stallAfter(t, DefaultStallMaxIdle-time.Minute)
		assert.Empty(t, h.records.rows, "%s: inside the idle ceiling", mode)

		h.now = h.now.Add(2 * time.Minute)
		h.pass(t)
		require.Len(t, h.records.rows, 1, "%s", mode)
		assert.Contains(t, h.records.rows[0].Attributes, "no node but a keep-alive in flight")
		assert.Equal(t, 1, h.temporal.getWorkflowHistoryCnt, "the history is read once per streak")
		if mode == StallWatchdogEnforce {
			assert.Equal(t, [][3]string{{stallChat, stallWF, stallRun}}, h.runs.calls)
		} else {
			assert.Empty(t, h.runs.calls)
		}
	}

	h := newStallHarness(t, StallWatchdogEnforce)
	h.started(t, stallRun, freshInput(), h.pendingRunStep(t, h.describe(stallRun, 42), "beat", 12*time.Hour, false))
	assert.False(t, h.stallAfter(t, 12*time.Hour).StallTerminated, "an unmarked node counts as work")
}

// A long node beside the heartbeat is still work: the run is not stalled until
// that node's own timeout and grace pass, whatever the heartbeat's.
func TestStallWatchdog_LongNodeBesideAKeepAliveIsWork(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	started := h.now
	resp := h.describe(stallRun, 42)
	h.started(t, stallRun, freshInput(),
		h.pendingRunStep(t, resp, "beat", 12*time.Hour, true),
		h.pendingRunStep(t, resp, "gate", 6*time.Hour, false))
	assert.False(t, h.stallAfter(t, 6*time.Hour+StallNodeGrace-time.Minute).StallTerminated, "the gate is in flight")
	assert.Empty(t, h.runs.calls)

	h.now = started.Add(6*time.Hour + StallNodeGrace + time.Minute)
	assert.True(t, h.pass(t).StallTerminated, "past the gate's timeout and grace, the heartbeat extends nothing")
}

// With the history unreadable nothing is known to be a keep-alive, so every
// activity counts as work and the described timeouts still bound it.
func TestStallWatchdog_UnreadableHistoryCountsAKeepAliveAsWork(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	started := h.now
	h.pendingRunStep(t, h.describe(stallRun, 42), "beat", 12*time.Hour, true)
	h.temporal.historyErr = errors.New("history unavailable")
	assert.False(t, h.stallAfter(t, 12*time.Hour).StallTerminated)

	h.now = started.Add(12*time.Hour + StallNodeGrace + time.Minute)
	assert.True(t, h.pass(t).StallTerminated)
}

// A real server keeps an activity's summary on its scheduled event, where the
// watchdog reads the mark back, and gives the newest event alone when asked.
func TestStallWatchdog_ReadsARealServersHistory(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dc := rtemporal.NewFlexibleDataConverter()
	opts := testsuite.DevServerOptions{LogLevel: "never", ClientOptions: &client.Options{DataConverter: dc}}
	if path, err := exec.LookPath("temporal"); err == nil {
		opts.ExistingPath = path
	}
	srv, err := testsuite.StartDevServer(ctx, opts)
	var netErr net.Error
	if errors.As(err, &netErr) {
		t.Skipf("the Temporal CLI download (temporal.download) failed, so no dev server: %v", err)
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Stop() })

	// Nothing polls the activities' queue, so both stay pending.
	frozen := func(ctx workflow.Context) error {
		step := func(id, summary string) workflow.Future {
			return workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
				ActivityID: id, TaskQueue: "nobody", StartToCloseTimeout: time.Hour, Summary: summary,
			}), "ExecuteRunStep")
		}
		beat, gate := step("beat", types.KeepAliveActivitySummary), step("gate", "")
		_ = beat.Get(ctx, nil)
		return gate.Get(ctx, nil)
	}
	w := worker.New(srv.Client(), "stall", temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(frozen, workflow.RegisterOptions{Name: "frozen"})
	require.NoError(t, w.Start())
	t.Cleanup(w.Stop)
	run, err := srv.Client().ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: "stall"}, "frozen")
	require.NoError(t, err)

	r := &Reconciler{tempClient: srv.Client(), dataConverter: dc}
	var got map[string]activityTimeouts
	testkit.Eventually(t, "both activities in the history", func() bool {
		got, _, err = r.pendingActivityTimeouts(ctx, run.GetID(), run.GetRunID())
		return err == nil && len(got) == 2
	}, testkit.Within(30*time.Second))
	assert.True(t, got["beat"].keepAlive)
	assert.False(t, got["gate"].keepAlive)
	assert.Equal(t, time.Hour, got["beat"].startToClose)

	// And its newest event is the one the idle time is counted from.
	r.namespace = "default"
	var newest time.Time
	for iter := srv.Client().GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT); iter.HasNext(); {
		ev, err := iter.Next()
		require.NoError(t, err)
		newest = ev.GetEventTime().AsTime()
	}
	last, err := r.lastHistoryEventTime(ctx, run.GetID(), run.GetRunID())
	require.NoError(t, err)
	assert.Equal(t, newest, last)
}

// An agent inside a workflow waits out a usage limit on a thread of its own,
// which the chat's activity does not show, on one timer hours long. Prod,
// 2026-12-18: run-watchdog cancelled three fixers waiting this way.
func TestStallWatchdog_SubAgentUsageLimitParksTheRun(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	resumeAt := h.now.Add(5 * time.Hour)
	h.r.usageLimits = fakeUsageLimits{"sub-agent": {
		ThreadID: "sub-agent", ChatID: stallChat, Reason: core.ReasonUsageLimit, WaitingSince: h.now, ResumeAt: resumeAt,
	}}
	assert.False(t, h.stallAfter(t, 5*time.Hour).StallTerminated)
	assert.Empty(t, h.records.rows)

	// The wait is over and nothing moved: the marker parks nothing now.
	h.now = resumeAt.Add(StallNodeGrace + time.Minute)
	assert.True(t, h.stallAfter(t, DefaultStallMaxIdle).StallTerminated)
}

// A marker that is over, or a driver's own retry ladder, is no wait.
func TestStallWatchdog_OtherBackoffMarkersDoNotParkTheRun(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	far := h.now.Add(48 * time.Hour)
	h.r.usageLimits = fakeUsageLimits{
		"over":  {Reason: core.ReasonUsageLimit, ResumeAt: far},
		"retry": {Reason: "http_429", WaitingSince: h.now, ResumeAt: far},
	}
	assert.True(t, h.stallAfter(t, 3*time.Hour).StallTerminated)
}

// fakeUsageLimits is every chat's backoff markers, by thread.
type fakeUsageLimits map[string]core.ProviderBackoff

func (f fakeUsageLimits) ListChatProviderBackoff(context.Context, string) (map[string]core.ProviderBackoff, error) {
	return f, nil
}

// A pending activity whose timeout cannot be learned is work that cannot be
// bounded, and the run is never called stalled for it.
func TestStallWatchdog_UnboundedInFlightWorkIsNeverStopped(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	resp := h.describe(stallRun, 42)
	resp.PendingActivities = []*workflowpb.PendingActivityInfo{{
		ActivityId: "9", ScheduledTime: timestamppb.New(h.now), LastStartedTime: timestamppb.New(h.now),
	}}
	assert.False(t, h.stallAfter(t, 30*24*time.Hour).StallTerminated)
	assert.Empty(t, h.runs.calls)
}

func TestStallWatchdog_ConversationsAreNotWatched(t *testing.T) {
	for _, name := range []string{"builtin://agent", "agent"} {
		h := newStallHarness(t, StallWatchdogEnforce)
		h.wf.WorkflowName = name
		assert.False(t, h.stallAfter(t, 48*time.Hour).StallTerminated, name)
		assert.Empty(t, h.runs.calls, name)
	}
}

func TestStallWatchdog_HoldsWhileTheFleetIsDown(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	h.temporal.setPollersActive(false)
	assert.False(t, h.stallAfter(t, 3*time.Hour).StallTerminated)
	assert.Empty(t, h.runs.calls)

	// Back: every run could only wait, so each gets StallSettle to move.
	h.temporal.setPollersActive(true)
	assert.False(t, h.passesFor(t, StallSettle))
	assert.True(t, h.pass(t).StallTerminated, "the idle time kept counting while the fleet was down")
}

// passesFor runs a pass every 30s, as the poll loop does, for d, and reports
// whether any stopped the run.
func (h *stallHarness) passesFor(t *testing.T, d time.Duration) bool {
	t.Helper()
	stopped := false
	for end := h.now.Add(d); h.now.Before(end); h.now = h.now.Add(30 * time.Second) {
		stopped = h.pass(t).StallTerminated || stopped
	}
	return stopped
}

// The idle time is the run's, not the server's: a frozen run is stopped two
// hours after its last activity however often the server restarted.
func TestStallWatchdog_ARestartDoesNotRestartTheCount(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	active := h.now
	for _, up := range []time.Duration{50 * time.Minute, 25 * time.Minute, 30 * time.Minute} {
		assert.False(t, h.passesFor(t, up))
		h.restart()
	}
	assert.False(t, h.passesFor(t, active.Add(DefaultStallMaxIdle).Sub(h.now)), "inside the idle ceiling")
	res := h.pass(t)
	assert.True(t, res.StallTerminated, "at %s", h.now.Sub(active))
	require.Len(t, h.records.rows, 1)
	assert.Contains(t, h.records.rows[0].Attributes, `"reliant.stall.idle_seconds":7200`)
	assert.Equal(t, 4, h.temporal.reverseHistoryCnt, "one read of the newest event per server")

	// A restart just before the two hours costs at most StallSettle.
	h = newStallHarness(t, StallWatchdogEnforce)
	h.now = h.now.Add(DefaultStallMaxIdle - time.Minute)
	assert.False(t, h.passesFor(t, StallSettle))
	assert.True(t, h.pass(t).StallTerminated)
}

// A run that waited for hours across a restart is not stalled when the server
// starts, nor while it waits, nor when the wait ends: it then has the whole
// idle ceiling to move.
func TestStallWatchdog_AWaitAcrossARestartIsNotAStall(t *testing.T) {
	running := chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING)
	for _, tc := range []struct {
		name         string
		park, unpark func(h *stallHarness)
	}{
		{"a person, by an approval",
			func(h *stallHarness) { h.repo.pendingApprovals[stallChat] = []*db.Approval{{ID: "a-1"}} },
			func(h *stallHarness) { delete(h.repo.pendingApprovals, stallChat) }},
		{"a person, by a sub-agent's question",
			func(h *stallHarness) { h.repo.pendingQuestions[stallChat] = &db.Question{ID: "q-1"} },
			func(h *stallHarness) { delete(h.repo.pendingQuestions, stallChat) }},
		{"its machine", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_DAEMON), running},
		{"a queued machine", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE), running},
		{"a usage limit", chatActivity(reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT), running},
		{"a sub-agent's usage limit",
			func(h *stallHarness) {
				h.r.usageLimits = fakeUsageLimits{"sub-agent": {Reason: core.ReasonUsageLimit, WaitingSince: h.now.Add(-9 * time.Hour), ResumeAt: h.now.Add(9 * time.Hour)}}
			},
			func(h *stallHarness) { h.r.usageLimits = fakeUsageLimits{} }},
		{"a pause",
			func(h *stallHarness) { h.wf.Status = db.Paused() },
			func(h *stallHarness) { h.wf.Status = db.Active() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newStallHarness(t, StallWatchdogEnforce)
			h.now = h.now.Add(9 * time.Hour)
			h.restart()
			tc.park(h)
			assert.False(t, h.passesFor(t, 3*time.Hour), "waiting")

			// The wait is over, and the run has not moved yet.
			tc.unpark(h)
			assert.False(t, h.passesFor(t, DefaultStallMaxIdle-time.Minute), "the wait counted as activity")
			assert.True(t, h.passesFor(t, 2*time.Minute), "it never moved")
		})
	}

	// The answer is written, and the run has not heard of it, as the run
	// reaches the idle ceiling.
	h := newStallHarness(t, StallWatchdogEnforce)
	h.repo.pendingApprovals[stallChat] = []*db.Approval{{ID: "a-1"}}
	assert.False(t, h.passesFor(t, DefaultStallMaxIdle))
	delete(h.repo.pendingApprovals, stallChat)
	assert.False(t, h.pass(t).StallTerminated)

	// The wait ended while the server was down, so nothing shows it: the run
	// moves within StallSettle.
	h = newStallHarness(t, StallWatchdogEnforce)
	h.now = h.now.Add(9 * time.Hour)
	h.restart()
	assert.False(t, h.passesFor(t, StallSettle-time.Minute))
	h.describe(stallRun, 45)
	assert.False(t, h.passesFor(t, DefaultStallMaxIdle-time.Minute))
}

// A server that starts among many long-idle runs says nothing about them at
// once, nothing ever about those that move or were already reported, and
// reports the rest once.
func TestStallWatchdog_AStartReportsNoBacklog(t *testing.T) {
	h := newStallHarness(t, StallWatchdogReport)
	before := anomalyCount(anomalyStallDetected)
	type idleRun struct {
		h     *stallHarness
		moves bool
	}
	var all []idleRun
	add := func(kind string, n int, moves bool) {
		for i := range n {
			id := fmt.Sprintf("%s-%d", kind, i)
			wf := *h.wf
			wf.ID = id
			resp := makeRunningDescribeResp("run-" + id)
			resp.WorkflowExecutionInfo.HistoryLength = 42
			h.temporal.describeResponses[id] = mockDescribeResponse{resp: resp}
			h.started(t, "run-"+id, freshInput())
			all = append(all, idleRun{&stallHarness{r: h.r, wf: &wf}, moves})
		}
	}
	passes := func() {
		for i := range all {
			all[i].h.r = h.r
			all[i].h.pass(t)
		}
	}

	// The last server reported these.
	add("reported", 20, false)
	passes()
	h.now = h.now.Add(3 * time.Hour)
	passes()
	h.now = h.now.Add(StallSettle)
	passes()
	require.Len(t, h.records.rows, 20)
	require.Equal(t, before+20, anomalyCount(anomalyStallDetected))

	add("moves", 20, true)
	add("frozen", 2, false)
	h.now = h.now.Add(5 * time.Hour)
	h.restart()
	for range 19 {
		passes()
		h.now = h.now.Add(30 * time.Second)
	}
	assert.Len(t, h.records.rows, 20, "nothing in the first minutes")
	for _, run := range all {
		if run.moves {
			h.temporal.describeResponses[run.h.wf.ID].resp.WorkflowExecutionInfo.HistoryLength++
		}
	}
	for range 60 {
		passes()
		h.now = h.now.Add(30 * time.Second)
	}
	assert.Len(t, h.records.rows, 22, "only the two that are frozen")
	assert.Equal(t, before+22, anomalyCount(anomalyStallDetected), "what was already reported is not counted again")
}

// Only passes in a row that found the run idle count towards StallSettle: one
// that could not ask what parks the run, and a node's new attempt, which the
// history does not show, both start it over.
func TestStallWatchdog_SettleStartsOver(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	chat := h.repo.chats[stallChat]
	delete(h.repo.chats, stallChat)
	assert.False(t, h.passesFor(t, DefaultStallMaxIdle))
	h.repo.chats[stallChat] = chat
	assert.False(t, h.passesFor(t, StallSettle))
	assert.True(t, h.pass(t).StallTerminated)

	h = newStallHarness(t, StallWatchdogEnforce)
	resp := h.describe(stallRun, 42)
	h.started(t, stallRun, freshInput(), h.pendingRunStep(t, resp, "gate", 3*time.Hour, false))
	assert.False(t, h.passesFor(t, 3*time.Hour+StallNodeGrace-time.Minute))
	resp.PendingActivities[0].LastStartedTime = timestamppb.New(h.now)
	assert.False(t, h.passesFor(t, time.Hour))
	h.now = h.now.Add(2*time.Hour + StallNodeGrace) // the server missed the last stretch
	assert.False(t, h.passesFor(t, StallSettle))
	assert.True(t, h.pass(t).StallTerminated)
}

// When the history cannot say when it last grew, the count starts at the
// first look, as it would for a run just met, and is corrected once it can.
func TestStallWatchdog_UnreadableLastActivityCountsFromTheFirstLook(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	h.now = h.now.Add(9 * time.Hour)
	h.temporal.historyErr = errors.New("history unavailable")
	assert.False(t, h.passesFor(t, DefaultStallMaxIdle-time.Minute))
	h.temporal.historyErr = nil
	assert.True(t, h.passesFor(t, 2*time.Minute))
}

// A run parked on a timer (a capacity-slot backoff, a machine recheck) shows
// no pending work between fires, but each fire is a history event: progress,
// so the run is never stalled however long the wait.
func TestStallWatchdog_TimerParkedRunMakesProgress(t *testing.T) {
	h := newStallHarness(t, StallWatchdogEnforce)
	history := int64(42)
	for i := 0; i < 48; i++ {
		h.pass(t)
		h.now = h.now.Add(time.Hour)
		history += 2 // TimerStarted + TimerFired, then the next TimerStarted
		h.describe(stallRun, history)
	}
	assert.Empty(t, h.runs.calls)
	assert.Empty(t, h.records.rows)
}

// The record counts under the run id the stalled execution's own node
// observations carry (node_observations.run_id, forge.ai.run.id), never the
// workflow id: the root run's, kept across continue-as-new and a restart
// from a checkpoint, so each execution of one workflow is attributed to the
// run it belongs to.
func TestStallWatchdog_RecordIsUnderTheRunsOwnRunID(t *testing.T) {
	carried := &types.RunTelemetry{WorkflowName: "pr-fix", RunID: "run-1"}
	for _, tc := range []struct {
		name, temporalRun string
		input             wfruntime.WorkflowInput
		want              string
	}{
		{"a fresh run", "run-1", freshInput(), "run-1"},
		{"its continue-as-new successor", "run-2", wfruntime.WorkflowInput{
			ChatID: stallChat, WorkflowName: "pr-fix", Resume: &wfruntime.ResumeInput{NodeID: "fix"},
			ExecContext: &wfruntime.ExecutionContext{Thread: "main", Telemetry: carried},
		}, "run-1"},
		{"a restart from a checkpoint", "run-3", wfruntime.WorkflowInput{
			ChatID: stallChat, WorkflowName: "pr-fix", Resume: &wfruntime.ResumeInput{NodeID: "fix", RunID: "run-root"},
			ExecContext: &wfruntime.ExecutionContext{Thread: "main"},
		}, "run-root"},
		{"a restart from a checkpoint that recorded none", "run-5", wfruntime.WorkflowInput{
			ChatID: stallChat, WorkflowName: "pr-fix", Resume: &wfruntime.ResumeInput{},
			ExecContext: &wfruntime.ExecutionContext{Thread: "main"},
		}, "run-5"},
		{"a later fresh run of the same workflow", "run-4", wfruntime.WorkflowInput{
			ChatID: stallChat, WorkflowName: "pr-fix",
			ExecContext: &wfruntime.ExecutionContext{Thread: "main", Telemetry: carried},
		}, "run-4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, wfruntime.RootRunID(tc.input, tc.temporalRun), "the rule the run applies")
			h := newStallHarness(t, StallWatchdogReport)
			h.describe(tc.temporalRun, 42)
			h.started(t, tc.temporalRun, tc.input)
			h.stallAfter(t, 3*time.Hour)
			require.Len(t, h.records.rows, 1)
			row := h.records.rows[0]
			assert.Equal(t, tc.want, row.RunID)
			assert.NotEqual(t, stallWF, row.RunID, "never the workflow id")
			assert.Equal(t, stallWF, row.WorkflowID)
			assert.Contains(t, row.Attributes, `"reliant.stall.temporal_run_id":"`+tc.temporalRun+`"`)
		})
	}
}

// A run id that cannot be learned is not guessed: the record names no run,
// which the store counts under the workflow.
func TestStallWatchdog_RecordNamesNoRunWhenTheStartCannotBeRead(t *testing.T) {
	h := newStallHarness(t, StallWatchdogReport)
	h.temporal.mu.Lock()
	h.temporal.historyByRun[stallRun] = nil
	h.temporal.mu.Unlock()
	h.stallAfter(t, 3*time.Hour)
	require.Len(t, h.records.rows, 1)
	assert.Empty(t, h.records.rows[0].RunID)
}

// Against the real store: the record shares the cap of the run it is about,
// and executions of the same workflow that are other runs do not share it.
func TestStallWatchdog_RecordSharesItsRunsObservationCap(t *testing.T) {
	env, ctx := storetest.New(t), context.Background()
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateChat(ctx, env.ORM, &store.Chat{
		ID: stallChat, Title: stallChat, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: at, UpdatedAt: at, LastActive: at,
	}))
	seed := func(runID string, n int) {
		t.Helper()
		_, err := env.SQL.ExecContext(ctx, `INSERT INTO node_observations (id, chat_id, workflow_id, run_id, step_id, node_path, source)
			SELECT $3 || '-' || g, $1, $2, $3, 'fix', $3 || '/fix-' || g, 'workflow' FROM generate_series(1, $4) g`,
			stallChat, stallWF, runID, n)
		require.NoError(t, err)
	}
	count := func(where string, args ...any) int {
		t.Helper()
		var n int
		require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM node_observations WHERE `+where, args...).Scan(&n))
		return n
	}
	h := newStallHarnessRecordingTo(t, StallWatchdogReport, store.NewNodeObservationExtStore(env.Repo.ORM()))

	// A restart from a checkpoint of run-root: the record joins run-root's
	// own observations.
	seed("run-root", 1)
	h.describe("run-3", 42)
	h.started(t, "run-3", wfruntime.WorkflowInput{
		ChatID: stallChat, WorkflowName: "pr-fix", Resume: &wfruntime.ResumeInput{NodeID: "fix", RunID: "run-root"},
		ExecContext: &wfruntime.ExecutionContext{Thread: "main"},
	})
	h.stallAfter(t, 3*time.Hour)
	assert.Equal(t, 1, count(`source = 'reconciler' AND run_id = 'run-root'`))
	assert.Equal(t, 2, count(`run_id = 'run-root'`))

	// run-1 holds its cap. Its continue-as-new successor stalls: the
	// record counts against run-1's cap, so it is not stored.
	seed("run-1", wfobserve.MaxRowsPerRun)
	h.describe("run-2", 7)
	h.started(t, "run-2", wfruntime.WorkflowInput{
		ChatID: stallChat, WorkflowName: "pr-fix", Resume: &wfruntime.ResumeInput{NodeID: "fix"},
		ExecContext: &wfruntime.ExecutionContext{Thread: "main", Telemetry: &types.RunTelemetry{RunID: "run-1"}},
	})
	h.now = h.now.Add(time.Minute)
	h.stallAfter(t, 3*time.Hour)
	assert.Equal(t, wfobserve.MaxRowsPerRun, count(`run_id = 'run-1'`))
	assert.Zero(t, count(`source = 'reconciler' AND attributes->>'reliant.stall.temporal_run_id' = 'run-2'`))

	// A later fresh run of the same workflow is a run of its own, with a cap
	// of its own: its record is stored.
	h.describe("run-4", 3)
	h.started(t, "run-4", freshInput())
	h.now = h.now.Add(time.Minute)
	h.stallAfter(t, 3*time.Hour)
	assert.Equal(t, 1, count(`source = 'reconciler' AND run_id = 'run-4'`))
	assert.Zero(t, count(`source = 'reconciler' AND run_id = $1`, stallWF), "no record is counted under the workflow id")
}
