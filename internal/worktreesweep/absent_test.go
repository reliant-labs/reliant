// Copyright (c) 2026 Reliant Labs
package worktreesweep

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// absentSender is an observeSender that also records the rows each daemon was
// asked to reconcile, and fails every request while down.
type absentSender struct {
	observeSender
	asked map[string][]string
	down  bool
}

func (s *absentSender) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, command string, payload []byte, timeoutMs int32) ([]byte, error) {
	if command == cmdReconcile {
		var req worktreereclaim.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.asked == nil {
			s.asked = map[string][]string{}
		}
		for _, w := range req.Worktrees {
			s.asked[daemonID] = append(s.asked[daemonID], w.ID)
		}
		down := s.down
		s.mu.Unlock()
		if down {
			return nil, errors.New("connection dropped")
		}
	}
	return s.observeSender.SendDaemonCommandToDaemon(ctx, userID, daemonID, command, payload, timeoutMs)
}

// took returns, and forgets, the rows each daemon was asked to reconcile.
func (s *absentSender) took() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.asked
	s.asked = nil
	return out
}

// fakeSessions is when each machine's connection was made.
type fakeSessions struct {
	at  map[string]time.Time
	err error
}

func (f *fakeSessions) ListFreshDaemonAttachmentsForUser(context.Context, string, time.Duration) ([]*core.DaemonAttachment, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []*core.DaemonAttachment
	for id, at := range f.at {
		out = append(out, &core.DaemonAttachment{DaemonID: id, AttachedAt: at})
	}
	return out, nil
}

func says(outcome worktreereclaim.Outcome, detail string) func(worktreereclaim.Worktree) worktreereclaim.Result {
	return func(w worktreereclaim.Worktree) worktreereclaim.Result {
		return worktreereclaim.Result{ID: w.ID, Outcome: outcome, Detail: detail, Error: detail}
	}
}

// absentFixture is one live row "w" with no machine on record, and machine
// "d" connected, which answers that it does not have the folder.
type absentFixture struct {
	store    *fakeStore
	sender   *absentSender
	sessions *fakeSessions
	now      time.Time
	s        *Sweeper
}

func newAbsentFixture() *absentFixture {
	f := &absentFixture{store: newFakeStore("d"), sender: &absentSender{}, now: time.Now().UTC()}
	f.sender.answer = says(worktreereclaim.OutcomeGone, "")
	f.store.add("w", false, nil).DaemonID = nil
	f.sessions = &fakeSessions{at: map[string]time.Time{"d": f.now.Add(-time.Hour)}}
	f.s = recoverySweeper(f.store, f.sender, &f.now).WithMachineSessions(f.sessions)
	return f
}

func (f *absentFixture) row() *core.Worktree { return f.store.rows["w"].Worktree }

// pass sweeps once and returns the rows each daemon was asked about.
func (f *absentFixture) pass(t *testing.T) map[string][]string {
	t.Helper()
	require.NoError(t, f.s.Sweep(context.Background()))
	return f.sender.took()
}

// 2026-12-22: ~220,000 of a day's 241,452 recovery observes were for rows the
// same machine had just answered it does not have.
func TestSweep_DoesNotObserveAFolderTheMachineDoesNotHave(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		answer   func(worktreereclaim.Worktree) worktreereclaim.Result
		observed []string
	}{
		"gone":         {says(worktreereclaim.OutcomeGone, ""), nil},
		"outside root": {says(worktreereclaim.OutcomeForeign, worktreereclaim.DetailOutsideRoot), nil},
		"no root":      {says(worktreereclaim.OutcomeForeign, worktreereclaim.DetailRootUnavailable), nil},
		"locked":       {locked, []string{"w"}},
		"not reached":  {says(worktreereclaim.OutcomeDeferred, worktreereclaim.DetailNotReached), []string{"w"}},
		"failed":       {says(worktreereclaim.OutcomeError, "git refused"), []string{"w"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAbsentFixture()
			f.sender.answer = tc.answer
			require.Equal(t, map[string][]string{"d": {"w"}}, f.pass(t))
			assert.Equal(t, tc.observed, f.sender.observed()["d"])
		})
	}
}

// Every connected machine answers once, and is then left alone for a day: a
// day of passes on main asked each of them 144 times.
func TestSweep_AsksEachMachineOnceADayAboutAFolderItDoesNotHave(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]func(worktreereclaim.Worktree) worktreereclaim.Result{
		"gone":         says(worktreereclaim.OutcomeGone, ""),
		"outside root": says(worktreereclaim.OutcomeForeign, worktreereclaim.DetailOutsideRoot),
	} {
		t.Run(name, func(t *testing.T) {
			f := newAbsentFixture()
			f.sender.answer = answer
			f.store.connected = []string{"d", "e"}
			f.sessions.at["e"] = f.now.Add(-2 * time.Hour)
			everyone := map[string][]string{"d": {"w"}, "e": {"w"}}
			require.Equal(t, everyone, f.pass(t))
			assert.Nil(t, f.row().DeletedAt, "a live row is never archived for it")
			if m := f.row().CleanupMetadata; m != nil {
				assert.Nil(t, m.CheckedAt, "nor recorded as checked")
			}

			// The API server restarts: what it knew is what the row stores.
			raw, err := json.Marshal(f.row().CleanupMetadata)
			require.NoError(t, err)
			f.row().CleanupMetadata = &core.CleanupMetadata{}
			require.NoError(t, json.Unmarshal(raw, f.row().CleanupMetadata))
			f.s = recoverySweeper(f.store, f.sender, &f.now).WithMachineSessions(f.sessions)

			asked := f.now
			for f.now = asked.Add(10 * time.Minute); f.now.Before(asked.Add(absentRecheck)); f.now = f.now.Add(10 * time.Minute) {
				require.Empty(t, f.pass(t), "asked again %s after it answered", f.now.Sub(asked))
			}
			f.now = asked.Add(absentRecheck)
			assert.Equal(t, everyone, f.pass(t), "and asked again after a day")
		})
	}
}

// What may have put the folder back, or needs the machine told something, asks
// again on the next pass rather than after a day.
func TestSweep_AsksAgainWhenTheAnswerMayNoLongerHold(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*testing.T, *absentFixture){
		"the machine reconnected":       func(_ *testing.T, f *absentFixture) { f.sessions.at["d"] = f.now },
		"a run started or a chat bound": func(_ *testing.T, f *absentFixture) { f.row().ActivityGeneration++ },
		"the machine is now on record":  func(_ *testing.T, f *absentFixture) { d := "d"; f.row().DaemonID = &d },
		"a retired fence is undelivered": func(_ *testing.T, f *absentFixture) {
			f.row().CleanupMetadata.RetireFence = "1"
		},
		"the row carries a reclaim mark": func(_ *testing.T, f *absentFixture) {
			f.row().CleanupMetadata.ReclaimMarkID = "m"
		},
		"connections could not be read": func(_ *testing.T, f *absentFixture) { f.sessions.err = errors.New("db down") },
		"its disk guard began acting": func(t *testing.T, f *absentFixture) {
			rep := diskwatch.Stamp(&reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
				{Label: "home", TotalBytes: 400 * diskwatch.GiB, FreeBytes: 30 * diskwatch.GiB, Guard: reliantv1.DiskGuardState_DISK_GUARD_STATE_RECLAIMING},
			}}, nil, f.now)
			raw, err := diskwatch.Encode(rep)
			require.NoError(t, err)
			f.store.disk = map[string]string{"d": raw}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAbsentFixture()
			require.NotEmpty(t, f.pass(t))
			f.now = f.now.Add(10 * time.Minute)
			require.Empty(t, f.pass(t), "the answer was remembered")

			change(t, f)
			assert.Equal(t, map[string][]string{"d": {"w"}}, f.pass(t))
		})
	}
}

// Only the machine's own answer is remembered, and only when the folder cannot
// come back unseen.
func TestSweep_RemembersOnlyARealAnswer(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*absentFixture){
		"its worktree root is not available": func(f *absentFixture) {
			f.sender.answer = says(worktreereclaim.OutcomeForeign, worktreereclaim.DetailRootUnavailable)
		},
		"an older daemon does not say which": func(f *absentFixture) {
			f.sender.answer = says(worktreereclaim.OutcomeForeign, "path is outside this machine's worktree root, or the root is not available")
		},
		"it failed": func(f *absentFixture) { f.sender.answer = says(worktreereclaim.OutcomeError, "git refused") },
		"it ran out of time": func(f *absentFixture) {
			f.sender.answer = says(worktreereclaim.OutcomeDeferred, worktreereclaim.DetailTimedOut)
		},
		"it never answered":         func(f *absentFixture) { f.sender.down = true },
		"its connection is unknown": func(f *absentFixture) { f.sessions.at = nil },
		"a run is going in it": func(f *absentFixture) {
			f.store.activity = map[string]core.WorktreeRunActivity{"w": {Running: true}}
		},
		"its runs could not be read": func(f *absentFixture) { f.store.activityErr = errors.New("db down") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAbsentFixture()
			set(f)
			require.NotEmpty(t, f.pass(t))
			if m := f.row().CleanupMetadata; m != nil {
				assert.Empty(t, m.LiveAbsent)
			}
			f.now = f.now.Add(time.Hour) // past the back-off of a failed ask
			assert.NotEmpty(t, f.pass(t), "still asked")
		})
	}
}

// An offline machine is never taken to have answered, and is asked when it
// connects.
func TestSweep_AMachineThatConnectsLaterIsAsked(t *testing.T) {
	t.Parallel()

	f := newAbsentFixture()
	f.store.connected = []string{"d"}
	require.Equal(t, map[string][]string{"d": {"w"}}, f.pass(t))

	f.now = f.now.Add(10 * time.Minute)
	f.store.connected = []string{"d", "e"}
	f.sessions.at["e"] = f.now
	assert.Equal(t, map[string][]string{"e": {"w"}}, f.pass(t), "only the machine that has not answered")
}

// Finding the folder drops every answer that it was missing.
func TestSweep_FindingTheFolderForgetsTheAnswers(t *testing.T) {
	t.Parallel()

	f := newAbsentFixture()
	require.NotEmpty(t, f.pass(t))
	require.NotNil(t, f.row().CleanupMetadata, "the answer was remembered")
	require.Contains(t, f.row().CleanupMetadata.LiveAbsent, "d")

	f.now = f.now.Add(10 * time.Minute)
	f.sessions.at["d"] = f.now
	f.sender.answer = locked
	require.NotEmpty(t, f.pass(t))
	assert.Empty(t, f.row().CleanupMetadata.LiveAbsent)
	assert.NotNil(t, f.row().CleanupMetadata.LockedAt)
}
