// Copyright (c) 2025 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonactivity"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// fakeProcessDaemons stands in for the user's daemons. processes maps
// daemonID -> processID -> status; a daemon absent from processes is
// unreachable, and an id absent from a reachable daemon's map is reported
// Unknown, exactly as handleExecBGStatus reports a forgotten process.
type fakeProcessDaemons struct {
	mu        sync.Mutex
	processes map[string]map[string]daemon.ProcessStatusInfo
	connected map[string][]string // userID -> daemon ids
	asked     []string            // daemon ids, in call order
	askedAs   []string            // userID|daemonID, in call order
	// chats is the word on each process's chat the daemons were told,
	// by daemon id.
	chats map[string][]daemon.ProcessChatState
}

func (f *fakeProcessDaemons) SendDaemonCommandToDaemon(_ context.Context, userID, daemonID, commandType string, payload []byte, _ int32) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, daemonID)
	f.askedAs = append(f.askedAs, userID+"|"+daemonID)
	if commandType != "exec.bg_status" {
		return nil, errors.New("unexpected command " + commandType)
	}
	table, reachable := f.processes[daemonID]
	if !reachable {
		return nil, errors.New("daemon unreachable")
	}
	var req daemon.ProcessStatusRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	if len(req.Chats) > 0 {
		if f.chats == nil {
			f.chats = map[string][]daemon.ProcessChatState{}
		}
		f.chats[daemonID] = append(f.chats[daemonID], req.Chats...)
	}
	var resp daemon.ProcessStatusResponse
	for _, id := range req.ProcessIDs {
		if info, ok := table[id]; ok {
			info.ID = id
			resp.Processes = append(resp.Processes, info)
		} else {
			resp.Unknown = append(resp.Unknown, id)
		}
	}
	return json.Marshal(resp)
}

func (f *fakeProcessDaemons) ConnectedDaemonIDs(_ context.Context, userID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected[userID], nil
}

func strp(s string) *string { return &s }
func intp(i int) *int       { return &i }

// seedBackgroundedCall registers a status-6 call in both the sweep's query
// result and the tool_calls table the close writes to.
func (m *mockRepo) seedBackgroundedCall(id, userID string, processID, daemonID *string) {
	m.toolCalls[id] = &db.ToolCall{ID: id, ChatID: "chat-1", ToolName: "shell", Status: core.ToolCallStatusBackgrounded}
	m.backgroundedProcessCalls = append(m.backgroundedProcessCalls, &db.BackgroundedProcessCall{
		ToolCallID:          id,
		ChatID:              "chat-1",
		ToolName:            "shell",
		UserID:              userID,
		BackgroundProcessID: processID,
		DaemonID:            daemonID,
		RequestedAt:         time.Now(),
	})
}

// A backgrounded call must reach a terminal status when its process ends.
//
// Before this sweep, nothing ever moved a backgrounded shell call off status
// 6: the daemon learned the process exited, but it has no database and no
// code reported the exit anywhere. 4,213 of 4,224 backgrounded rows on the
// dev database were exactly this, and the chat snapshot shipped every one as
// live work. This drives the whole reconcile pass, so it also pins that the
// sweep is wired into it.
func TestReconcile_ClosesBackgroundedCallsFromTheirProcessOutcome(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-1": true}
	repo.seedBackgroundedCall("tc-exit0", "u-1", strp("p-exit0"), strp("d-1"))
	repo.seedBackgroundedCall("tc-exit2", "u-1", strp("p-exit2"), strp("d-1"))
	repo.seedBackgroundedCall("tc-killed", "u-1", strp("p-killed"), strp("d-1"))
	repo.seedBackgroundedCall("tc-running", "u-1", strp("p-running"), strp("d-1"))
	// The daemon restarted since: its in-memory registry no longer has it.
	repo.seedBackgroundedCall("tc-forgotten", "u-1", strp("p-forgotten"), strp("d-1"))

	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{
		"d-1": {
			"p-exit0":   {Status: "completed", ExitCode: intp(0), Usage: &commandusage.Usage{CPUMs: ptr.Of(int64(1500)), WrittenBytes: ptr.Of(int64(4096))}},
			"p-exit2":   {Status: "failed", ExitCode: intp(2)},
			"p-killed":  {Status: "killed"},
			"p-running": {Status: "running"},
		},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	want := map[string]core.ToolCallStatus{
		"tc-exit0":     core.ToolCallStatusCompleted,
		"tc-exit2":     core.ToolCallStatusFailed,
		"tc-killed":    core.ToolCallStatusCancelled,
		"tc-forgotten": core.ToolCallStatusCancelled,
		"tc-running":   core.ToolCallStatusBackgrounded,
	}
	for id, status := range want {
		assert.Equal(t, status, repo.toolCalls[id].Status, "tool call %s", id)
	}
	for _, id := range []string{"tc-exit0", "tc-exit2", "tc-killed", "tc-forgotten"} {
		require.NotNil(t, repo.toolCalls[id].CompletedAt, "%s is terminal and must say when it ended", id)
	}
	// What it used is written with its end; an older daemon says nothing.
	assert.Equal(t, ptr.Of(int64(1500)), repo.toolCalls["tc-exit0"].CPUMs)
	assert.Equal(t, ptr.Of(int64(4096)), repo.toolCalls["tc-exit0"].WrittenBytes)
	assert.Nil(t, repo.toolCalls["tc-exit0"].PeakMemoryBytes)
	assert.Nil(t, repo.toolCalls["tc-exit2"].CPUMs)
	require.NotNil(t, repo.toolCalls["tc-exit2"].ErrorMessage)
	assert.Contains(t, *repo.toolCalls["tc-exit2"].ErrorMessage, "code 2")

	// An open chat must hear about it, not just a reload.
	emitted := map[string]string{}
	for _, u := range repo.emittedToolCallUpdates {
		emitted[u.ToolCallID] = string(u.Status)
	}
	assert.Equal(t, map[string]string{
		"tc-exit0":     "completed",
		"tc-exit2":     "failed",
		"tc-killed":    "cancelled",
		"tc-forgotten": "cancelled",
	}, emitted)
}

// An unreachable daemon is not evidence that anything ended: its calls stay
// backgrounded, and the next pass asks again. This is what makes the sweep
// durable across a daemon disconnect rather than a one-shot guess.
func TestReconcile_LeavesBackgroundedCallsAloneWhileTheirDaemonIsUnreachable(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-offline": true}
	repo.seedBackgroundedCall("tc-1", "u-1", strp("p-1"), strp("d-offline"))
	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{}}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)
	_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-1"].Status)

	// The daemon reconnects; its process exited while it was away.
	daemons.processes["d-offline"] = map[string]daemon.ProcessStatusInfo{
		"p-1": {Status: "completed", ExitCode: intp(0)},
	}
	_, err = reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCompleted, repo.toolCalls["tc-1"].Status,
		"the pass after reconnect must settle what happened while the daemon was away")
}

// The same holds for a call that names its daemon and no process: there is no
// process to ask about, but only a daemon that answers proves it is up.
func TestReconcile_LeavesACallWithoutAProcessIDAloneWhileItsDaemonIsUnreachable(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-offline": true}
	repo.seedBackgroundedCall("tc-1", "u-1", nil, strp("d-offline"))
	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{}}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)
	_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-1"].Status)

	daemons.processes["d-offline"] = map[string]daemon.ProcessStatusInfo{}
	_, err = reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-1"].Status, "the daemon is back and nothing will ever report for the call")
}

// The owner going away ends its processes: a deleted daemon's calls close
// without asking anyone, because there is no one left to ask.
func TestReconcile_ClosesBackgroundedCallsOfADeletedDaemon(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{} // d-gone has no row
	repo.seedBackgroundedCall("tc-1", "u-1", strp("p-1"), strp("d-gone"))
	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{}}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)
	_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)

	assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-1"].Status)
	assert.Empty(t, daemons.asked, "a deleted daemon cannot be asked anything")
}

// Rows written before the daemon was recorded name no daemon. They close only
// on proof: every connected daemon of the user answered and none is running
// the process. One daemon that cannot answer could be the owner, so nothing
// closes — a live dev server reported dead is a lie the user cannot undo.
func TestReconcile_UnattributedBackgroundedCallsCloseOnlyOnProof(t *testing.T) {
	t.Run("every connected daemon proves it gone", func(t *testing.T) {
		repo := newMockRepo()
		repo.seedBackgroundedCall("tc-legacy", "u-1", nil, nil)
		repo.seedBackgroundedCall("tc-legacy-pid", "u-1", strp("p-old"), nil)
		repo.seedBackgroundedCall("tc-still-running", "u-1", strp("p-live"), nil)
		daemons := &fakeProcessDaemons{
			connected: map[string][]string{"u-1": {"d-a", "d-b"}},
			processes: map[string]map[string]daemon.ProcessStatusInfo{
				"d-a": {},
				"d-b": {"p-live": {Status: "running"}},
			},
		}
		reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
		reconciler.SetBackgroundProcessDaemons(daemons)
		_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
		require.NoError(t, err)

		assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-legacy"].Status)
		assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-legacy-pid"].Status)
		assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-still-running"].Status,
			"a daemon that is running the process must keep it backgrounded")
	})

	t.Run("one daemon cannot answer", func(t *testing.T) {
		repo := newMockRepo()
		repo.seedBackgroundedCall("tc-legacy", "u-1", strp("p-old"), nil)
		daemons := &fakeProcessDaemons{
			connected: map[string][]string{"u-1": {"d-a", "d-silent"}},
			processes: map[string]map[string]daemon.ProcessStatusInfo{"d-a": {}},
		}
		reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
		reconciler.SetBackgroundProcessDaemons(daemons)
		_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
		require.NoError(t, err)
		assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-legacy"].Status)
	})

	t.Run("no daemon connected", func(t *testing.T) {
		repo := newMockRepo()
		repo.seedBackgroundedCall("tc-legacy", "u-1", strp("p-old"), nil)
		reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
		reconciler.SetBackgroundProcessDaemons(&fakeProcessDaemons{})
		_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
		require.NoError(t, err)
		assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-legacy"].Status,
			"a machine that is asleep has not proven its processes ended")
	})
}

// "Move to background" marks the call BACKGROUNDED before its machine has
// reported the process id. A pass in between must not close it: the command is
// running, and its chat, still going, gets the id with the call's result. Once
// the chat has no run, nothing will report one any more, and the call closes.
func TestReconcile_LeavesACallWithoutAProcessIDAloneWhileItsChatRuns(t *testing.T) {
	for name, daemonID := range map[string]*string{"its machine is known": strp("d-1"), "its machine is not known": nil} {
		t.Run(name, func(t *testing.T) {
			repo := newMockRepo()
			repo.daemons = map[string]bool{"d-1": true}
			repo.seedBackgroundedCall("tc-converting", "u-1", nil, daemonID)
			repo.backgroundedProcessCalls[0].ChatRunning = true
			daemons := &fakeProcessDaemons{
				connected: map[string][]string{"u-1": {"d-1"}},
				processes: map[string]map[string]daemon.ProcessStatusInfo{"d-1": {}},
			}
			reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
			reconciler.SetBackgroundProcessDaemons(daemons)

			_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusBackgrounded, repo.toolCalls["tc-converting"].Status, "the chat still runs")

			repo.backgroundedProcessCalls[0].ChatRunning = false
			_, err = reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-converting"].Status, "the chat has no run any more")
		})
	}
}

// A call some other writer settled between the list and the close is never
// overwritten. UpsertToolCallStatus keeps the first terminal outcome, and the
// sweep itself only ever moves a row OFF backgrounded: a user's cancel that
// raced it stays a cancel.
func TestReconcile_BackgroundedSweepNeverOverwritesASettledCall(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-1": true}
	repo.seedBackgroundedCall("tc-1", "u-1", strp("p-1"), strp("d-1"))
	listed := repo.backgroundedProcessCalls // what the pass read
	// A user cancel lands after the list, before the close.
	repo.toolCalls["tc-1"].Status = core.ToolCallStatusCancelled

	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{
		"d-1": {"p-1": {Status: "completed", ExitCode: intp(0)}},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)

	closed := reconciler.settleOwnedProcesses(context.Background(), &passStats{}, daemons, "u-1", "d-1", listed)
	assert.Equal(t, 0, closed)
	assert.Equal(t, core.ToolCallStatusCancelled, repo.toolCalls["tc-1"].Status,
		"the user's cancel must survive the sweep's later view of the process")
	assert.Empty(t, repo.emittedToolCallUpdates)
}

// A call that ended before its process did: the sweep asks about the process
// and tells its daemon about the chat. It stops asking once the process has
// ended, its daemon does not know it or is deleted, or cannot be reached and the
// call was over 30 days ago. The call stays as it ended, and nothing is
// announced or counted.
func TestReconcile_FollowsTheProcessOfACallThatIsOver(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	const month = 30 * 24 * time.Hour
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-1": true, "d-away": true}
	stops := map[string]bool{}
	for _, tc := range []struct {
		id, daemon string
		since      time.Duration
		stops      bool
	}{
		{"running", "d-1", time.Hour, false},
		{"running for long", "d-1", 10 * month, false},
		{"exited", "d-1", time.Hour, true},
		{"killed", "d-1", time.Hour, true},
		{"unknown", "d-1", time.Hour, true},
		{"deleted", "d-deleted", time.Hour, true},
		{"away", "d-away", time.Hour, false},
		{"away for 30 days", "d-away", month, false},
		{"away for longer", "d-away", month + time.Second, true},
	} {
		repo.seedBackgroundedCall(tc.id, "u-1", strp("p-"+tc.id), strp(tc.daemon))
		repo.toolCalls[tc.id].Status = core.ToolCallStatusCancelled
		repo.backgroundedProcessCalls[len(repo.backgroundedProcessCalls)-1].FollowedSince = ptr.Of(now.Add(-tc.since))
		if tc.stops {
			stops[tc.id+"|p-"+tc.id+"|"+tc.daemon] = true
		}
	}
	// A call that still runs in the background is never given up for that.
	repo.seedBackgroundedCall("open", "u-1", strp("p-open"), strp("d-away"))
	repo.backgroundedProcessCalls[len(repo.backgroundedProcessCalls)-1].RequestedAt = now.Add(-10 * month)

	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{"d-1": {
		"p-running": {Status: "running"}, "p-running for long": {Status: "running"},
		"p-exited": {Status: "completed", ExitCode: intp(0)}, "p-killed": {Status: "killed"},
	}}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.clock = func() time.Time { return now }
	reconciler.SetBackgroundProcessDaemons(daemons)

	stats := &passStats{}
	closed, err := reconciler.reconcileBackgroundedProcesses(context.Background(), stats)
	require.NoError(t, err)

	assert.Zero(t, closed)
	assert.Empty(t, stats.counts)
	stopped := map[string]bool{}
	for _, s := range repo.stoppedFollowing {
		stopped[s] = true
	}
	assert.Equal(t, stops, stopped)
	for id, call := range repo.toolCalls {
		want := core.ToolCallStatusCancelled
		if id == "open" {
			want = core.ToolCallStatusBackgrounded
		}
		assert.Equal(t, &db.ToolCall{ID: id, ChatID: "chat-1", ToolName: "shell", Status: want}, call)
	}
	assert.Empty(t, repo.emittedToolCallUpdates)
	assert.Contains(t, daemons.chats["d-1"], daemon.ProcessChatState{ProcessID: "p-running"}, "the idle reaper needs the word on its chat")
}

// Another org's calls are its own: each daemon is asked as the user whose chat
// the call is in, only about that user's process, and an answer about one
// changes nothing of the other. The other org's process has the same id here.
func TestReconcile_FollowsEachOrgsProcessOnItsOwnDaemon(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-ours": true, "d-theirs": true}
	since := time.Now()
	for _, c := range [][3]string{{"tc-ours", "u-ours", "d-ours"}, {"tc-theirs", "u-theirs", "d-theirs"}} {
		repo.seedBackgroundedCall(c[0], c[1], strp("p-1"), strp(c[2]))
		repo.toolCalls[c[0]].Status = core.ToolCallStatusCancelled
		repo.backgroundedProcessCalls[len(repo.backgroundedProcessCalls)-1].FollowedSince = &since
	}
	daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{
		"d-ours": {"p-1": {Status: "completed", ExitCode: intp(0)}}, "d-theirs": {"p-1": {Status: "running"}},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)

	_, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"u-ours|d-ours", "u-theirs|d-theirs"}, daemons.askedAs)
	assert.Equal(t, []string{"tc-ours|p-1|d-ours"}, repo.stoppedFollowing)
}

// The same against the database: something other than the user closes a call
// while its machine answers that the command runs in the background. The
// reconciler asks about the process while it runs, and no longer once it has
// ended. Nobody ends it.
func TestReconcile_AsksAboutAProcessWhoseCallWasClosedAsItMoved(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for name, end := range map[string]*db.ToolCall{
		"a clean-up":                   {Status: core.ToolCallStatusCancelled, ErrorMessage: strp("run ended")},
		"another attempt":              {Status: core.ToolCallStatusFailed, ErrorMessage: strp("interrupted")},
		"an old API server, no reason": {Status: core.ToolCallStatusCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
			daemonID, now := "d-"+seeded.ToolCallID, time.Now().UTC()
			require.NoError(t, rows.UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: "test-user"}))
			write := func(call *db.ToolCall) *db.ToolCall {
				call.ID, call.ChatID, call.ToolName = seeded.ToolCallID, seeded.ChatID, "shell"
				call.RequestedAt, call.CreatedAt, call.UpdatedAt = now, now, now
				return call
			}
			require.NoError(t, db.UpsertToolCallStatus(ctx, rows, write(&db.ToolCall{Status: core.ToolCallStatusExecuting})))
			end.CompletedAt = &now
			closing := &closedBeforeTheWrite{ToolCallStatusStore: rows, end: func() {
				require.NoError(t, db.UpsertToolCallStatus(ctx, rows, write(end)))
			}}
			require.NoError(t, db.UpsertToolCallStatus(ctx, closing, write(&db.ToolCall{
				Status: core.ToolCallStatusBackgrounded, BackgroundProcessID: strp("p-1"), DaemonID: &daemonID,
			})))
			closed, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			require.Equal(t, end.Status, closed.Status)

			// It fails any command but exec.bg_status, so a kill would show.
			daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{daemonID: {"p-1": {Status: "running"}}}}
			fake := newMockRepo()
			reconciler := New(Deps{Store: fake, Messages: fake, RunEvents: fake, Chats: fake, PendingApprovals: fake, ToolCalls: store.NewToolCallExtStore(repo.ORM()), Workflows: fake, Daemons: store.NewDaemonExtStore(repo.ORM()), Questions: fake, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: fake, Orphans: fake})
			reconciler.SetBackgroundProcessDaemons(daemons)
			pass := func() int {
				t.Helper()
				daemons.asked = nil
				n, err := reconciler.reconcileBackgroundedProcesses(ctx, &passStats{})
				require.NoError(t, err)
				assert.Zero(t, n)
				return len(daemons.asked)
			}

			assert.Equal(t, 1, pass())
			assert.Equal(t, 1, pass(), "it still runs")
			daemons.processes[daemonID]["p-1"] = daemon.ProcessStatusInfo{Status: "completed", ExitCode: intp(0)}
			assert.Equal(t, 1, pass(), "this pass learns that it ended")
			assert.Zero(t, pass(), "nothing is left to ask")

			after, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			closed.UpdatedAt = after.UpdatedAt
			assert.Equal(t, closed, after, "the call stays as it ended")
		})
	}
}

// closedBeforeTheWrite ends a call after a status write has read it.
type closedBeforeTheWrite struct {
	db.ToolCallStatusStore
	end func()
}

func (s *closedBeforeTheWrite) GetToolCall(ctx context.Context, id string) (*db.ToolCall, error) {
	call, err := s.ToolCallStatusStore.GetToolCall(ctx, id)
	s.end()
	return call, err
}

// fakeActivity records what the reconciler publishes as machine activity.
type fakeActivity struct {
	mu     sync.Mutex
	events []string // daemonID|reason
}

func (f *fakeActivity) Activity(_ context.Context, daemonID, _, _, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, daemonID+"|"+reason)
}

func (f *fakeActivity) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

// A process an agent backgrounded keeps its machine awake while the agent's
// run is held on a provider usage limit, and only then.
//
// 2026-10-28: agents parked on a usage limit sent the machine nothing, the
// idle detector suspended it 30 minutes in, and a prod deploy the agent had
// backgrounded died mid-apply — three suspends in one night.
// The daemon's idle reaper stops a finished chat's background process, but
// only the server knows whether a chat has a run in progress. The sweep that
// already asks each daemon about its processes every pass carries that word
// along, per process; the daemon acts only while it keeps hearing it.
func TestReconcile_TellsTheOwningDaemonWhetherEachProcessChatIsRunning(t *testing.T) {
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-1": true}
	repo.seedBackgroundedCall("tc-busy", "u-1", strp("p-busy"), strp("d-1"))
	repo.seedBackgroundedCall("tc-done", "u-1", strp("p-done"), strp("d-1"))
	repo.seedBackgroundedCall("tc-archived", "u-1", strp("p-archived"), strp("d-1"))
	// A row that names no daemon: nothing says which daemon runs it, so no
	// daemon is told anything about its chat.
	repo.seedBackgroundedCall("tc-legacy", "u-1", strp("p-legacy"), nil)
	repo.backgroundedProcessCalls[0].ChatRunning = true
	repo.backgroundedProcessCalls[2].WorkspaceArchived = true

	daemons := &fakeProcessDaemons{
		processes: map[string]map[string]daemon.ProcessStatusInfo{"d-1": {
			"p-busy": {Status: "running"}, "p-done": {Status: "running"},
			"p-archived": {Status: "running"}, "p-legacy": {Status: "running"},
		}},
		connected: map[string][]string{"u-1": {"d-1"}},
	}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	reconciler.SetBackgroundProcessDaemons(daemons)
	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	assert.ElementsMatch(t, []daemon.ProcessChatState{
		{ProcessID: "p-busy", Running: true},
		{ProcessID: "p-done"},
		{ProcessID: "p-archived", WorkspaceArchived: true},
	}, daemons.chats["d-1"])
}

func TestReconcile_HeldRunBackgroundWorkKeepsItsMachineAwake(t *testing.T) {
	run := func(t *testing.T, held bool, requestedAt time.Time, status string) []string {
		t.Helper()
		repo := newMockRepo()
		repo.daemons = map[string]bool{"d-1": true}
		repo.seedBackgroundedCall("tc-deploy", "u-1", strp("p-deploy"), strp("d-1"))
		repo.backgroundedProcessCalls[0].RequestedAt = requestedAt
		repo.heldChats = map[string]bool{"chat-1": held}
		daemons := &fakeProcessDaemons{processes: map[string]map[string]daemon.ProcessStatusInfo{
			"d-1": {"p-deploy": {Status: status}},
		}}
		activity := &fakeActivity{}
		reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
		reconciler.SetBackgroundProcessDaemons(daemons)
		reconciler.SetHeldRunActivity(activity, repo)
		_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
		require.Empty(t, errs)
		for _, since := range repo.heldSince {
			assert.WithinDuration(t, time.Now().Add(-heldRunAwakeFor), since, time.Minute, "the hold is bounded by heldRunAwakeFor")
		}
		return activity.got()
	}
	awake := []string{"d-1|" + daemonactivity.ReasonHeldRunBackgroundWork}

	t.Run("running process of a held run", func(t *testing.T) {
		assert.Equal(t, awake, run(t, true, time.Now().Add(-time.Hour), "running"))
	})
	t.Run("run not held: finished, or waiting on the user", func(t *testing.T) {
		assert.Empty(t, run(t, false, time.Now().Add(-time.Hour), "running"))
	})
	t.Run("process already ended", func(t *testing.T) {
		assert.Empty(t, run(t, true, time.Now().Add(-time.Hour), "completed"))
	})
	t.Run("process older than the bound (a dev server, a loop)", func(t *testing.T) {
		assert.Empty(t, run(t, true, time.Now().Add(-heldRunProcessMaxAge-time.Minute), "running"))
	})
}

// TestOutcomeOfProcess_StaleIsGone: a record a daemon restored after a restart
// that lost its process ("stale") closes the call exactly as an id the daemon
// has no record of does.
func TestOutcomeOfProcess_StaleIsGone(t *testing.T) {
	status, message, ended := outcomeOfProcess(&daemon.ProcessStatusInfo{Status: "stale"})
	assert.True(t, ended)
	assert.Equal(t, core.ToolCallStatusCancelled, status)
	assert.Equal(t, processGoneMessage, message)
}

// fakePRLinker records LinkShellPRs calls, and fails them all.
type fakePRLinker struct{ got []string }

func (f *fakePRLinker) LinkShellPRs(_ context.Context, chatID, runID string, urls []string) (int, error) {
	f.got = append(f.got, chatID+"|"+runID+"|"+strings.Join(urls, ","))
	return 0, errors.New("database is away")
}

// A background command's pull requests are linked when it ends: for a call
// closed now, for one that was over before its process, and for one that names
// no daemon. A command still running, or one from an older daemon, links
// nothing. A link that fails does not keep a call open.
func TestReconcile_LinksThePullRequestsABackgroundCommandOpened(t *testing.T) {
	const url = "https://github.com/o/r/pull/7"
	repo := newMockRepo()
	repo.daemons = map[string]bool{"d-1": true}
	d1 := strp("d-1")
	repo.seedBackgroundedCall("tc-opened", "u-1", strp("p-opened"), d1)
	repo.seedBackgroundedCall("tc-failed", "u-1", strp("p-failed"), d1)
	repo.seedBackgroundedCall("tc-running", "u-1", strp("p-running"), d1)
	repo.seedBackgroundedCall("tc-older", "u-1", strp("p-older"), d1)
	repo.seedBackgroundedCall("tc-nodaemon", "u-1", strp("p-nodaemon"), nil)
	repo.seedBackgroundedCall("tc-followed", "u-1", strp("p-followed"), d1)
	repo.toolCalls["tc-followed"].Status = core.ToolCallStatusCancelled
	repo.backgroundedProcessCalls[len(repo.backgroundedProcessCalls)-1].FollowedSince = ptr.Of(time.Now())
	daemons := &fakeProcessDaemons{
		connected: map[string][]string{"u-1": {"d-1"}},
		processes: map[string]map[string]daemon.ProcessStatusInfo{"d-1": {
			"p-opened":   {Status: "completed", ExitCode: intp(0), PRURLs: []string{url, url + "7"}},
			"p-failed":   {Status: "failed", ExitCode: intp(1), PRURLs: []string{url}},
			"p-running":  {Status: "running", PRURLs: []string{url}},
			"p-older":    {Status: "completed", ExitCode: intp(0)},
			"p-nodaemon": {Status: "completed", ExitCode: intp(0), PRURLs: []string{url}},
			"p-followed": {Status: "completed", ExitCode: intp(0), PRURLs: []string{url}},
		}},
	}
	links := &fakePRLinker{}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo, PRLinks: links})
	reconciler.SetBackgroundProcessDaemons(daemons)

	closed, err := reconciler.reconcileBackgroundedProcesses(context.Background(), &passStats{})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{
		"chat-1|run-of-tc-opened|" + url + "," + url + "7",
		"chat-1|run-of-tc-failed|" + url,
		"chat-1|run-of-tc-nodaemon|" + url,
		"chat-1|run-of-tc-followed|" + url,
	}, links.got)
	assert.Equal(t, 4, closed)
	assert.Equal(t, core.ToolCallStatusCompleted, repo.toolCalls["tc-opened"].Status)
	assert.Equal(t, core.ToolCallStatusFailed, repo.toolCalls["tc-failed"].Status)
	assert.Equal(t, []string{"tc-followed|p-followed|d-1"}, repo.stoppedFollowing)
}
