// Copyright (c) 2026 Reliant Labs
package worktreesweep

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// observeSender answers reconciles from answer (a lock when nil) and recovery
// observes with an activity that is not idle, the usual answer, at which
// recovery stops. It records which rows each daemon was asked to observe.
type observeSender struct {
	mu       sync.Mutex
	answer   func(w worktreereclaim.Worktree) worktreereclaim.Result
	observes map[string][]string // daemon -> worktree IDs, in order
}

func (s *observeSender) SendDaemonCommandToDaemon(_ context.Context, _, daemonID, command string, payload []byte, _ int32) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch command {
	case CommandRecoveryObserve:
		var req worktreereclaim.RecoveryRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		if s.observes == nil {
			s.observes = map[string][]string{}
		}
		s.observes[daemonID] = append(s.observes[daemonID], req.Worktree.ID)
		return json.Marshal(worktreereclaim.RecoveryResponse{})
	case cmdReconcile:
		var req worktreereclaim.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		answer := s.answer
		if answer == nil {
			answer = locked
		}
		resp := worktreereclaim.Response{}
		for _, w := range req.Worktrees {
			resp.Results = append(resp.Results, answer(w))
		}
		return json.Marshal(resp)
	}
	return nil, fmt.Errorf("unexpected command %s", command)
}

// observed returns, and forgets, the rows each daemon was asked to observe.
func (s *observeSender) observed() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.observes
	s.observes = nil
	return out
}

// recoverySweeper is a sweeper with git recovery on, live rows included, on
// a clock the test moves.
func recoverySweeper(store *fakeStore, sender Sender, now *time.Time) *Sweeper {
	s := New(store, sender).WithAutoArchive(AutoArchiveOn, store, nil).WithGitRecovery(&reconciliationStore{}, pipelineCredentials{}, true)
	s.now = func() time.Time { return *now }
	return s
}

func addLive(store *fakeStore, daemon, prefix string, n int) {
	for i := 0; i < n; i++ {
		wt := store.add(fmt.Sprintf("%s%03d", prefix, i), false, nil)
		d := daemon
		wt.DaemonID = &d
	}
}

// 2026-12-13: one pass sent ~600 recovery observes to one machine in 30s.
// A pass now sends at most the budget, and still reconciles every row.
func TestObserveBudget_OnePassObservesAtMostTheBudgetPerDaemon(t *testing.T) {
	t.Parallel()

	store := newFakeStore("d")
	addLive(store, "d", "w", 600)
	sender := &observeSender{}
	now := time.Now().UTC()
	s := recoverySweeper(store, sender, &now)

	require.NoError(t, s.Sweep(context.Background()))
	assert.Len(t, sender.observed()["d"], observesPerPass)
	for id, c := range store.rows {
		meta := c.Worktree.CleanupMetadata
		require.NotNil(t, meta, "%s: the reconcile answer of a row whose observe was deferred is still applied", id)
		assert.NotNil(t, meta.LockedAt, id)
		assert.Empty(t, meta.Transient, "%s: a deferred observe is not a failure", id)
	}
}

func TestObserveBudget_EachDaemonHasItsOwnBudget(t *testing.T) {
	t.Parallel()

	store := newFakeStore("a")
	store.connected = []string{"a", "b"}
	addLive(store, "a", "a", 30)
	addLive(store, "b", "b", 30)
	sender := &observeSender{}
	now := time.Now().UTC()
	s := recoverySweeper(store, sender, &now)
	s.observes.perPass = 7

	require.NoError(t, s.Sweep(context.Background()))
	got := sender.observed()
	assert.Len(t, got["a"], 7)
	assert.Len(t, got["b"], 7, "one daemon's observes never spend another's budget")
}

// A row deferred in one pass is observed in a following one, before any row
// already observed is observed again.
func TestObserveBudget_DeferredRowsAreObservedInLaterPasses(t *testing.T) {
	t.Parallel()

	store := newFakeStore("d")
	addLive(store, "d", "w", 25)
	sender := &observeSender{}
	now := time.Now().UTC()
	s := recoverySweeper(store, sender, &now)
	s.observes.perPass = 10

	pass := func() []string {
		require.NoError(t, s.Sweep(context.Background()))
		now = now.Add(landedRecheck + time.Minute) // every live row is due again
		return sender.observed()["d"]
	}
	first, second, third := pass(), pass(), pass()
	require.Len(t, first, 10)
	require.Len(t, second, 10)
	require.Len(t, third, 10)
	assert.Empty(t, intersect(first, second), "the second pass observes the rows the first deferred")
	seen := map[string]bool{}
	for _, id := range append(append(first, second...), third...) {
		seen[id] = true
	}
	assert.Len(t, seen, 25, "every row is observed within three passes")
	assert.Len(t, intersect(third, append(first, second...)), 5, "then the rows observed longest ago come round again")
	assert.Subset(t, first, intersect(third, append(first, second...)))
}

// An archived row held for its work is observed for recovery. Past the
// budget, its hold is recorded as the daemon reported it, and it is observed
// once it is due again.
func TestObserveBudget_ADeferredHeldRowRecordsItsHold(t *testing.T) {
	t.Parallel()

	store := newFakeStore("d")
	store.add("a", true, nil)
	store.add("b", true, nil)
	sender := &observeSender{answer: func(w worktreereclaim.Worktree) worktreereclaim.Result {
		return worktreereclaim.Result{ID: w.ID, Outcome: worktreereclaim.OutcomeHeld, Reason: worktreereclaim.ReasonDirty}
	}}
	now := time.Now().UTC()
	s := recoverySweeper(store, sender, &now)
	s.observes.perPass = 1

	require.NoError(t, s.Sweep(context.Background()))
	first := sender.observed()["d"]
	require.Len(t, first, 1)
	deferred := "b"
	if first[0] == "b" {
		deferred = "a"
	}
	meta := store.rows[deferred].Worktree.CleanupMetadata
	require.NotNil(t, meta, "the deferred row's reconcile answer is applied")
	assert.Equal(t, string(worktreereclaim.ReasonDirty), meta.HeldReason)
	assert.Empty(t, meta.Transient)

	now = now.Add(holdBackoffMax + time.Minute)
	require.NoError(t, s.Sweep(context.Background()))
	assert.Equal(t, []string{deferred}, sender.observed()["d"], "observed once it is due again, ahead of the row observed before")
}

// While a machine's disk guard acts, every row is due at once: its observes
// get the larger budget, still bounded.
func TestObserveBudget_DiskGuardGetsTheLargerBudget(t *testing.T) {
	t.Parallel()

	store := newFakeStore("d")
	addLive(store, "d", "w", 60)
	now := time.Now().UTC()
	rep := diskwatch.Stamp(&reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
		{Label: "home", TotalBytes: 400 * diskwatch.GiB, FreeBytes: 30 * diskwatch.GiB, Guard: reliantv1.DiskGuardState_DISK_GUARD_STATE_RECLAIMING},
	}}, nil, now)
	raw, err := diskwatch.Encode(rep)
	require.NoError(t, err)
	store.disk = map[string]string{"d": raw}
	sender := &observeSender{}
	s := recoverySweeper(store, sender, &now)
	s.observes.perPass, s.observes.guardPerPass = 5, 20

	require.NoError(t, s.Sweep(context.Background()))
	assert.Len(t, sender.observed()["d"], 20)
}

func intersect(a, b []string) []string {
	in := map[string]bool{}
	for _, id := range b {
		in[id] = true
	}
	var out []string
	for _, id := range a {
		if in[id] {
			out = append(out, id)
		}
	}
	return out
}
