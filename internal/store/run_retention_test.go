// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Run retention (internal/retention): which runs' event logs and
// which run-start keys a pass deletes, in batches, idempotently.

// runRetentionNow is the fixtures' clock (data, not the wall clock), and the
// window the default worker config sets: 90 days.
var (
	runRetentionNow    = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	runRetentionWindow = 90 * 24 * time.Hour
	runRetentionCutoff = runRetentionNow.Add(-runRetentionWindow)
)

func daysAgo(d int) time.Time { return runRetentionNow.Add(-time.Duration(d) * 24 * time.Hour) }

// retentionRun is one root run of the fixture: its workflow's state, stop
// reason and completed_at, and its log's events (seq 1..events, the last at
// lastEvent, one minute apart).
type retentionRun struct {
	id          string
	state       reliantv1.WorkflowState
	reason      reliantv1.WorkflowStopReason
	completedAt *time.Time
	events      int
	lastEvent   time.Time
}

func at(t time.Time) *time.Time { return &t }

const (
	wfStopped   = reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED
	wfActive    = reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE
	wfCompleted = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_COMPLETED
	wfFailed    = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_FAILED
	wfPaused    = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_PAUSED
	wfCancelled = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_CANCELLED
	wfNone      = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_UNSPECIFIED
)

// seedRetentionRun writes run's chat (named after it), its root workflow row,
// its log and its counter, directly: the projection would stamp the events
// now, and retention is about their age.
func seedRetentionRun(t *testing.T, env *storetest.Env, run retentionRun) {
	t.Helper()
	ctx := context.Background()
	chat := "chat-" + run.id
	seedBenchChat(t, env, chat)
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, completed_at)
		VALUES ($1, $2, 'builtin://chat', $1, $3, $4, $5, $6)`,
		run.id, chat, run.lastEvent.Add(-time.Hour), int32(run.state), int32(run.reason), run.completedAt); err != nil {
		t.Fatalf("seed workflow %s: %v", run.id, err)
	}
	if _, err := env.SQL.ExecContext(ctx, `UPDATE chats SET workflow_id = $2 WHERE id = $1`, chat, run.id); err != nil {
		t.Fatalf("point the chat at its run: %v", err)
	}
	for seq := 1; seq <= run.events; seq++ {
		occurred := run.lastEvent.Add(-time.Duration(run.events-seq) * time.Minute)
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO run_event_log
			(run_id, seq, chat_id, workflow_id, event_type, source_kind, source_id, occurred_at)
			VALUES ($1, $2, $3, $1, 'node.started', 'chat_update', $4, $5)`,
			run.id, seq, chat, fmt.Sprintf("cu-%s-%d", run.id, seq), occurred); err != nil {
			t.Fatalf("seed event %s/%d: %v", run.id, seq, err)
		}
	}
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO run_event_log_counters (run_id, chat_id, last_seq, lifecycle)
		VALUES ($1, $2, $3, 'run.completed')`, run.id, chat, run.events); err != nil {
		t.Fatalf("seed counter %s: %v", run.id, err)
	}
}

func runLogRows(t *testing.T, env *storetest.Env, runID string) int {
	t.Helper()
	return countRunLogRows(t, env, `SELECT count(*) FROM run_event_log WHERE run_id = $1`, runID)
}

func runLogLastSeq(t *testing.T, env *storetest.Env, runID string) int64 {
	t.Helper()
	var n int64
	if err := env.SQL.QueryRowContext(context.Background(),
		`SELECT last_seq FROM run_event_log_counters WHERE run_id = $1`, runID).Scan(&n); err != nil {
		t.Fatalf("counter of %s: %v", runID, err)
	}
	return n
}

// A pass deletes the logs of the runs that stopped for good (completed,
// failed, cancelled) more than the window ago with no event since, and no
// other; every counter is kept; a second pass deletes nothing; and a run
// reactivated after its log was pruned carries its seq on from the counter.
// The batches are shrunk so the pass spans several pages and deletes.
func TestPruneRunEventLogs(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	runs := []retentionRun{
		{id: "run-completed-91d", state: wfStopped, reason: wfCompleted, completedAt: at(daysAgo(91)), events: 5, lastEvent: daysAgo(91)},
		{id: "run-failed-91d", state: wfStopped, reason: wfFailed, completedAt: at(daysAgo(91)), events: 3, lastEvent: daysAgo(91)},
		{id: "run-cancelled-91d", state: wfStopped, reason: wfCancelled, completedAt: at(daysAgo(91)), events: 2, lastEvent: daysAgo(91)},
		// Finished inside the window.
		{id: "run-completed-89d", state: wfStopped, reason: wfCompleted, completedAt: at(daysAgo(89)), events: 4, lastEvent: daysAgo(89)},
		// Still running: no completed_at, though its last event is old.
		{id: "run-active", state: wfActive, reason: wfNone, events: 3, lastEvent: daysAgo(120)},
		// Paused has not ended, whatever completed_at an earlier end left.
		{id: "run-paused", state: wfStopped, reason: wfPaused, completedAt: at(daysAgo(100)), events: 3, lastEvent: daysAgo(100)},
		// Finished long ago, but an event was projected inside the window.
		{id: "run-late-event", state: wfStopped, reason: wfCompleted, completedAt: at(daysAgo(91)), events: 3, lastEvent: daysAgo(89)},
	}
	for _, r := range runs {
		seedRetentionRun(t, env, r)
	}
	batches := retention.RunBatches{LogPage: 2, LogRows: 2}

	res, err := retentionPasses(t, env).PruneRunEventLogs(ctx, runRetentionCutoff, batches, 0)
	if err != nil {
		t.Fatalf("PruneRunEventLogs: %v", err)
	}
	if res.Runs != 3 || res.Deleted != 10 {
		t.Fatalf("pass = %+v, want 3 runs and 10 rows", res)
	}
	pruned := map[string]bool{"run-completed-91d": true, "run-failed-91d": true, "run-cancelled-91d": true}
	for _, r := range runs {
		want := r.events
		if pruned[r.id] {
			want = 0
		}
		if got := runLogRows(t, env, r.id); got != want {
			t.Errorf("%s: %d log rows left, want %d", r.id, got, want)
		}
		if got := runLogLastSeq(t, env, r.id); got != int64(r.events) {
			t.Errorf("%s: counter last_seq = %d, want %d (kept)", r.id, got, r.events)
		}
	}

	again, err := retentionPasses(t, env).PruneRunEventLogs(ctx, runRetentionCutoff, batches, 0)
	if err != nil {
		t.Fatalf("second PruneRunEventLogs: %v", err)
	}
	if again != (retention.RunLogRetentionResult{}) {
		t.Fatalf("second pass = %+v, want nothing", again)
	}

	// A follow-up reactivates the pruned run (its root id is reused): the
	// next event takes last_seq+1, not 1.
	appendRunLogUpdate(t, env, "chat-run-completed-91d", reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS,
		"run-completed-91d", runLogStatus("run-completed-91d", "", "started"))
	events := listRunLog(t, env, "run-completed-91d")
	if len(events) != 1 || events[0].Seq != 6 {
		t.Fatalf("events after reactivation = %+v, want one at seq 6", events)
	}
}

// A run left part-way (a pass stopped between batches) is still due, and the
// next pass finishes it.
func TestPruneRunEventLogs_FinishesAPartlyPrunedRun(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedRetentionRun(t, env, retentionRun{id: "run-partial", state: wfStopped, reason: wfCompleted,
		completedAt: at(daysAgo(91)), events: 5, lastEvent: daysAgo(91)})

	// The newest event goes first here, as if another replica's batch had
	// taken it, leaving 1..4 behind.
	if _, err := env.SQL.ExecContext(ctx, `DELETE FROM run_event_log WHERE run_id = 'run-partial' AND seq = 5`); err != nil {
		t.Fatal(err)
	}
	res, err := retentionPasses(t, env).PruneRunEventLogs(ctx, runRetentionCutoff, retention.RunBatches{}, 0)
	if err != nil {
		t.Fatalf("PruneRunEventLogs: %v", err)
	}
	if res.Runs != 1 || res.Deleted != 4 || runLogRows(t, env, "run-partial") != 0 {
		t.Fatalf("pass = %+v, %d rows left; want 1 run, 4 rows, none left", res, runLogRows(t, env, "run-partial"))
	}
}

// One delete takes at most its limit, lowest seq first, never above the seq
// the run was judged through; the next continues where it stopped. A judgment
// page holds at most its limit of runs, and the next page starts after it.
func TestRunEventLogRetention_Batches(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, id := range []string{"run-a", "run-b", "run-c"} {
		seedRetentionRun(t, env, retentionRun{id: id, state: wfStopped, reason: wfCompleted,
			completedAt: at(daysAgo(91)), events: 5, lastEvent: daysAgo(91)})
	}

	page, err := store.RunLogRetentionPage(ctx, env.ORM, runRetentionCutoff, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(page) != "[{run-a true 5} {run-b true 5}]" {
		t.Fatalf("first page = %v", page)
	}
	page, err = store.RunLogRetentionPage(ctx, env.ORM, runRetentionCutoff, "run-b", 2)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(page) != "[{run-c true 5}]" {
		t.Fatalf("second page = %v", page)
	}

	// Through seq 4: an event above it (appended after the judgment) stays.
	for i, want := range []int64{2, 2, 0} {
		n, err := store.PruneRunEventLog(ctx, env.ORM, "run-a", 4, 2)
		if err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("delete %d took %d rows, want %d", i+1, n, want)
		}
	}
	events := listRunLog(t, env, "run-a")
	if len(events) != 1 || events[0].Seq != 5 {
		t.Fatalf("run-a events left = %+v, want seq 5 only", events)
	}
	if runLogRows(t, env, "run-b") != 5 {
		t.Fatal("a delete of run-a touched run-b")
	}
}

// The key prune deletes, a batch at a time, every key past its window that no
// start leases, keeps a live key and a leased one, and is idempotent.
func TestRepoPruneRunStartKeys(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	old := keyT0
	now := old.Add(keyTTL + time.Minute)
	for i, key := range []string{"expired-1", "expired-2", "expired-3"} {
		gen := fmt.Sprintf("g%d", i)
		claimKey(t, env, "user-a", key, "h", gen, old)
		completeKey(t, env, "user-a", key, gen, "run-"+key)
	}
	claimKey(t, env, "user-a", "live", "h", "g-live", now.Add(-time.Hour))
	completeKey(t, env, "user-a", "live", "g-live", "run-live")
	// Expired, but its start never bound a run and its lease ran out: an
	// uncertain start, kept until recovery resolves it.
	claimKey(t, env, "user-a", "uncertain", "h", "g-u", old)

	batches := retention.RunBatches{StartKeys: 1}
	n, err := retentionPasses(t, env).PruneRunStartKeys(ctx, now.Add(-keyTTL), now, batches, 0)
	if err != nil {
		t.Fatalf("PruneRunStartKeys: %v", err)
	}
	if n != 3 {
		t.Fatalf("pruned %d keys, want 3", n)
	}
	if n, err = retentionPasses(t, env).PruneRunStartKeys(ctx, now.Add(-keyTTL), now, batches, 0); err != nil || n != 0 {
		t.Fatalf("second pass pruned %d (%v), want 0", n, err)
	}
	if left := countRunLogRows(t, env, `SELECT count(*) FROM run_start_idempotency_keys`); left != 2 {
		t.Fatalf("%d keys left, want live and uncertain", left)
	}
	for _, key := range []string{"live", "uncertain"} {
		if countRunLogRows(t, env, `SELECT count(*) FROM run_start_idempotency_keys WHERE idempotency_key = $1`, key) != 1 {
			t.Errorf("key %s was pruned", key)
		}
	}
}
