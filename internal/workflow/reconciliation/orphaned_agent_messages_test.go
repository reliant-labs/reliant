// Copyright (c) 2025 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/db"
)

// sweepLocks is the run-control lock. onLock runs as it is taken: what another
// holder did while the sweep waited for it.
type sweepLocks struct {
	err    error
	onLock func()
}

func (l sweepLocks) LockChatRunControl(context.Context, string) (func(), error) {
	if l.err != nil {
		return nil, l.err
	}
	if l.onLock != nil {
		l.onLock()
	}
	return func() {}, nil
}

// lockSweep gives the sweep a free lock, and every thread it lists a row.
func lockSweep(r *Reconciler, repo *mockRepo) {
	for _, id := range repo.orphanedMailboxThreads {
		if repo.threads[id] == nil {
			repo.threads[id] = &db.Thread{ID: id, ChatID: "chat-1"}
		}
	}
	r.SetRunControlLocks(sweepLocks{})
}

// TestResolveOrphanedAgentMessages_ResolvesTerminalThreadBacklog covers the
// sweep's reason for existing: rows queued for a thread whose loop had
// already exited before the live resolution path existed. They are
// permanently undeliverable -- delivery happens only at a loop-step boundary
// and a terminal thread takes no steps -- so the sweep must resolve them and
// count one anomaly per row.
func TestResolveOrphanedAgentMessages_ResolvesTerminalThreadBacklog(t *testing.T) {
	before := anomalyCount("orphaned_agent_messages_resolved")
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"dead-thread-1"}
	repo.orphanedMailboxRows = map[string]int64{"dead-thread-1": 2}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 2, resolved, "both stranded rows must be resolved")
	assert.Equal(t, before+2, anomalyCount("orphaned_agent_messages_resolved"),
		"one anomaly per stranded message, not per thread")
	assert.Equal(t, []string{"dead-thread-1"}, repo.resolvedMailboxThreads)
}

// TestResolveOrphanedAgentMessages_LeavesLiveThreadsAlone is the assertion
// that keeps the sweep from becoming worse than the bug. A queued row for a
// thread that is still running is not stranded -- it is in flight, waiting
// for that agent's next boundary. Marking it undelivered would destroy a
// message that was about to arrive, and unlike a missed orphan (caught next
// pass) that loss is unrecoverable.
//
// The guard lives in the query's WHERE clause (terminal thread statuses
// only), so a live thread never appears in the list the sweep iterates. This
// pins the contract that the sweep resolves EXACTLY what it is handed and
// never widens its own scope.
func TestResolveOrphanedAgentMessages_LeavesLiveThreadsAlone(t *testing.T) {
	before := anomalyCount("orphaned_agent_messages_resolved")
	repo := newMockRepo()
	// The query returns only terminal-thread rows; a live thread's queue is
	// simply absent from it.
	repo.orphanedMailboxThreads = nil
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 0, resolved)
	assert.Empty(t, repo.resolvedMailboxThreads,
		"a live thread's mailbox must never be written to by the sweep")
	assert.Equal(t, before, anomalyCount("orphaned_agent_messages_resolved"))
}

// TestResolveOrphanedAgentMessages_IdempotentAcrossPasses covers the race
// between this sweep and the live resolution path in ThreadStatusActivity:
// both target the same rows, and the UPDATE matches status = 1 only, so the
// loser of that race moves zero rows. A zero-row resolve is the ordinary
// "someone already handled it" outcome, not an anomaly to report.
func TestResolveOrphanedAgentMessages_IdempotentAcrossPasses(t *testing.T) {
	before := anomalyCount("orphaned_agent_messages_resolved")
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"dead-thread-1"}
	repo.orphanedMailboxRows = map[string]int64{"dead-thread-1": 0}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 0, resolved)
	assert.Equal(t, before, anomalyCount("orphaned_agent_messages_resolved"),
		"a row someone else already resolved must not count as a repair")
}

// TestResolveOrphanedAgentMessages_ContinuesPastPerThreadFailure pins
// partial-progress behavior, matching repairStrandedSpawnToolCalls: one
// thread's failed resolve must not abandon the rest of the backlog.
func TestResolveOrphanedAgentMessages_ContinuesPastPerThreadFailure(t *testing.T) {
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"dead-thread-1", "dead-thread-2"}
	repo.orphanedMailboxResolveErr = errors.New("update failed")
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err, "a per-thread failure is logged and skipped, not surfaced as a pass error")
	assert.Equal(t, 0, resolved)
}

// A root run that delivers a late queued row stamps its thread terminal
// ("completed") before its successor starts and revives it; across that gap
// the thread is terminal with mail in it, under a workflow that is still open.
// The sweep must leave it to the run — marking it undelivered there would
// destroy a message that was about to arrive — and resolve it only once
// Temporal says the run is gone.
func TestResolveOrphanedAgentMessages_LeavesAThreadWhoseRunIsStillOpen(t *testing.T) {
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"main-thread"}
	repo.orphanedMailboxRows = map[string]int64{"main-thread": 1}
	temporal := &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{
		"main-thread": {resp: makeRunningDescribeResp("run-successor")},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: temporal, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Zero(t, resolved)
	assert.Empty(t, repo.resolvedMailboxThreads,
		"a row its own still-open run is about to deliver must not be marked undelivered")

	// The run closed without draining it: now it is final.
	temporal.describeResponses["main-thread"] = mockDescribeResponse{resp: makeTerminalDescribeResp(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)}
	resolved, err = reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 1, resolved)
	assert.Equal(t, []string{"main-thread"}, repo.resolvedMailboxThreads)
}

// The owning workflow is the thread's, when the thread names one; and a
// workflow Temporal cannot answer for is treated as open — the thread is
// revisited next pass rather than its mail destroyed on a guess.
func TestResolveOrphanedAgentMessages_AsksAboutTheOwningWorkflowAndFailsClosed(t *testing.T) {
	repo := newMockRepo()
	owner := "chat-workflow"
	repo.threads["main-thread"] = &db.Thread{ID: "main-thread", WorkflowID: &owner}
	repo.orphanedMailboxThreads = []string{"main-thread"}
	repo.orphanedMailboxRows = map[string]int64{"main-thread": 1}
	temporal := &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{
		owner: {resp: makeRunningDescribeResp("run-1")},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: temporal, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Zero(t, resolved, "the thread's own workflow is open")

	temporal.describeResponses[owner] = mockDescribeResponse{err: errors.New("deadline exceeded")}
	resolved, err = reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Zero(t, resolved, "Temporal could not answer: fail closed")
	assert.Empty(t, repo.resolvedMailboxThreads)
}

// TestResolveOrphanedAgentMessages_SurfacesListFailure covers the read half:
// if the sweep cannot even see the backlog it must report that, so a pass
// does not silently look clean while orphans accumulate.
func TestResolveOrphanedAgentMessages_SurfacesListFailure(t *testing.T) {
	repo := newMockRepo()
	repo.orphanedMailboxErr = errors.New("query failed")
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	_, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.Error(t, err)
}

// TestReconcileRunningWorkflows_RunsOrphanedMailboxSweep pins the wiring: the
// sweep must actually run as part of a pass. A repair nothing invokes is a
// repair that never happens.
func TestReconcileRunningWorkflows_RunsOrphanedMailboxSweep(t *testing.T) {
	repo := newMockRepo()
	repo.workflowsByStatus[db.Active()] = nil
	repo.workflowsByStatus[db.Paused()] = nil
	repo.orphanedMailboxThreads = []string{"dead-thread-1"}
	repo.orphanedMailboxRows = map[string]int64{"dead-thread-1": 1}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	assert.Empty(t, errs)
	assert.Equal(t, []string{"dead-thread-1"}, repo.resolvedMailboxThreads,
		"the pass must invoke the orphaned-mailbox sweep")
}

// A sub-agent that stopped on an error is not finished: a message to it
// resumes it — in its chat's run, or in a run started for it when the chat has
// none — and the resumed run's first turn drains its mailbox. Its own workflow
// row is not a Temporal execution (a spawn runs inside its chat's), so asking
// Temporal about it always answered "gone", and the sweep marked a message
// undelivered moments before the resumed agent would have read it. Its mail is
// left alone; that of an agent whose parent finished for good is not.
func TestResolveOrphanedAgentMessages_LeavesAStoppedSubAgentsMailForItsResume(t *testing.T) {
	repo := newMockRepo()
	root, lead, done := "root-thread", "lead-thread", "finished-lead"
	repo.threads[root] = &db.Thread{ID: root, Origin: db.ThreadOriginMain, Status: db.ThreadStatusCompleted}
	repo.threads[lead] = &db.Thread{ID: lead, Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusFailed, ParentThreadID: &root}
	repo.threads[done] = &db.Thread{ID: done, Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusCompleted, ParentThreadID: &root}
	// Stopped agents under the main thread and under a stopped parent: both
	// still resumable. One under a parent that completed: not.
	for id, parent := range map[string]string{"stopped": root, "stopped-under-stopped": lead, "orphan": done} {
		p := parent
		wf := id
		repo.threads[id] = &db.Thread{ID: id, Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusFailed, ParentThreadID: &p, WorkflowID: &wf}
	}
	repo.orphanedMailboxThreads = []string{"orphan", "stopped", "stopped-under-stopped"}
	repo.orphanedMailboxRows = map[string]int64{"orphan": 1, "stopped": 1, "stopped-under-stopped": 1}
	// Temporal knows none of the spawn rows: they are not executions.
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{}}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 1, resolved)
	assert.Equal(t, []string{"orphan"}, repo.resolvedMailboxThreads,
		"a stopped sub-agent's queued message is held for the run that resumes it")
}

// A run that starts for the thread while the sweep waits for the chat's
// run-control lock reads the thread's mail, so the sweep asks again once it
// has the lock.
func TestResolveOrphanedAgentMessages_LeavesMailForARunStartedBeforeTheLock(t *testing.T) {
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"main-thread"}
	repo.orphanedMailboxRows = map[string]int64{"main-thread": 1}
	temporal := &mockReconcilerTemporalClient{describeResponses: map[string]mockDescribeResponse{
		"main-thread": {resp: makeTerminalDescribeResp(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)},
	}}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: temporal, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)
	reconciler.SetRunControlLocks(sweepLocks{onLock: func() {
		temporal.describeResponses["main-thread"] = mockDescribeResponse{resp: makeRunningDescribeResp("run-started")}
	}})

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Zero(t, resolved)
	assert.Empty(t, repo.resolvedMailboxThreads)
}

// Without the lock the sweep cannot know a run is not being started, so it
// marks nothing; the next pass that gets the lock does.
func TestResolveOrphanedAgentMessages_MarksNothingWithoutTheLock(t *testing.T) {
	repo := newMockRepo()
	repo.orphanedMailboxThreads = []string{"dead-thread-1"}
	repo.orphanedMailboxRows = map[string]int64{"dead-thread-1": 1}
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: &mockReconcilerTemporalClient{}, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
	lockSweep(reconciler, repo)
	reconciler.SetRunControlLocks(sweepLocks{err: errors.New("lock timeout")})

	resolved, err := reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Zero(t, resolved)
	assert.Empty(t, repo.resolvedMailboxThreads)

	reconciler.SetRunControlLocks(sweepLocks{})
	resolved, err = reconciler.resolveOrphanedAgentMessages(context.Background(), &passStats{})
	require.NoError(t, err)
	assert.Equal(t, 1, resolved)
}
