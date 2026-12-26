// Copyright (c) 2026 Reliant Labs

package scanner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
	"github.com/reliant-labs/reliant/internal/waits/scanner"
)

var t0 = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

// prMerged is a wait's stored condition: o/r (id 42) pull request n merged.
func prMerged(n int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`[{"githubPullRequest":{"repository":"o/r","repositoryId":"42","number":%d,"until":"UNTIL_MERGED"}}]`, n))
}

func openWait(id, owner string, conds json.RawMessage, due, deadline time.Time) *core.Wait {
	return &core.Wait{
		ID: id, OrgID: "org-1", UserID: owner, ChatID: "chat-" + id, ThreadID: "thread-" + id, ToolCallID: "call-" + id,
		Title: "PR merged", Mode: core.WaitModeAny, Conditions: conds, LeafState: json.RawMessage("[]"),
		Deadline: deadline, State: core.WaitOpen, NextCheckAt: &due, CreatedAt: t0.Add(-time.Hour),
	}
}

// fakeStore is the waits table in memory, on a fixed database clock. A
// WithDueWaits whose fn fails rolls back what fn wrote.
type fakeStore struct {
	mu        sync.Mutex
	now       time.Time
	waits     map[string]*core.Wait
	checks    map[string][]core.WaitCheck
	deferred  map[string]time.Time // owner → until
	retries   map[string]time.Time // wait → delivery retry
	claimErr  error
	resolveCh []string
}

func newStore(now time.Time, ws ...*core.Wait) *fakeStore {
	s := &fakeStore{now: now, waits: map[string]*core.Wait{}, checks: map[string][]core.WaitCheck{},
		deferred: map[string]time.Time{}, retries: map[string]time.Time{}}
	for _, w := range ws {
		s.waits[w.ID] = w
	}
	return s
}

func (s *fakeStore) get(id string) core.Wait {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.waits[id]
}

func (s *fakeStore) WithDueWaits(ctx context.Context, limit int, fn func(context.Context, time.Time, []*core.Wait) error) error {
	s.mu.Lock()
	if s.claimErr != nil {
		s.mu.Unlock()
		return s.claimErr
	}
	snapshot := map[string]core.Wait{}
	var due []*core.Wait
	for id, w := range s.waits {
		snapshot[id] = *w
		if w.State == core.WaitOpen && w.NextCheckAt != nil && !w.NextCheckAt.After(s.now) && len(due) < limit {
			c := *w
			due = append(due, &c)
		}
	}
	now := s.now
	s.mu.Unlock()
	if len(due) == 0 {
		return nil
	}
	if err := fn(ctx, now, due); err != nil {
		s.mu.Lock()
		for id, w := range snapshot {
			c := w
			s.waits[id] = &c
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *fakeStore) RecordWaitCheck(_ context.Context, id string, c core.WaitCheck) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.waits[id]
	if w == nil || w.State != core.WaitOpen {
		return false, nil
	}
	next, now := c.NextCheckAt, s.now
	w.LeafState, w.NextCheckAt, w.LastError, w.Degraded, w.LastCheckedAt = c.LeafState, &next, c.LastError, c.Degraded, &now
	w.CheckCount++
	s.checks[id] = append(s.checks[id], c)
	return true, nil
}

func (s *fakeStore) ResolveWait(_ context.Context, id string, outcome core.WaitOutcome, detail json.RawMessage) (*core.Wait, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.waits[id]
	if w == nil || w.State != core.WaitOpen {
		return nil, nil
	}
	now := s.now
	w.State, w.Outcome, w.OutcomeDetail, w.ResolvedAt, w.NextCheckAt = core.WaitResolved, outcome, detail, &now, nil
	s.resolveCh = append(s.resolveCh, id)
	c := *w
	return &c, nil
}

func (s *fakeStore) ListUndeliveredWaits(_ context.Context, limit int) ([]*core.Wait, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*core.Wait
	for _, w := range s.waits {
		if w.State == core.WaitResolved && (w.NextCheckAt == nil || !w.NextCheckAt.After(s.now)) && len(out) < limit {
			c := *w
			out = append(out, &c)
		}
	}
	return out, nil
}

func (s *fakeStore) DeferWaitDelivery(_ context.Context, id string, retryAt time.Time, errText string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.waits[id]
	if w == nil || w.State != core.WaitResolved {
		return false, nil
	}
	w.DeliverAttempts++
	w.NextCheckAt, w.LastError = &retryAt, errText
	s.retries[id] = retryAt
	return true, nil
}

func (s *fakeStore) DeferOwnerWaits(_ context.Context, userID string, until time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deferred[userID] = until
	var n int64
	for _, w := range s.waits {
		if w.UserID == userID && w.State == core.WaitOpen && w.NextCheckAt != nil && w.NextCheckAt.Before(until) {
			u := until
			if w.Deadline.Before(u) {
				u = w.Deadline
			}
			w.NextCheckAt = &u
			n++
		}
	}
	return n, nil
}

func (s *fakeStore) CountOpenWaitsByKind(context.Context) (map[string]int, error) {
	return map[string]int{"githubPullRequest": 1}, nil
}

func (s *fakeStore) markDelivered(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.waits[id]
	if w == nil || w.State != core.WaitResolved {
		return false
	}
	now := s.now
	w.State, w.DeliveredAt, w.NextCheckAt = core.WaitDelivered, &now, nil
	return true
}

// fakeGitHub answers GetPull for o/r (id 42) from a map, or with err.
type fakeGitHub struct {
	mu    sync.Mutex
	pulls map[int]conditions.Pull
	err   error
	calls int
}

func (g *fakeGitHub) GetPull(_ context.Context, _ string, repoID int64, n int, _ string) (conditions.Pull, conditions.Meta, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if g.err != nil {
		return conditions.Pull{}, conditions.Meta{}, g.err
	}
	p, ok := g.pulls[n]
	if !ok || repoID != 42 {
		return conditions.Pull{}, conditions.Meta{}, conditions.ErrNoAccess
	}
	return p, conditions.Meta{}, nil
}

func (g *fakeGitHub) reads() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

func (g *fakeGitHub) GetRepo(context.Context, string, string) (conditions.Repo, error) {
	return conditions.Repo{}, errors.New("unused")
}

func (g *fakeGitHub) ListReviews(context.Context, string, int64, int, string) ([]conditions.Review, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (g *fakeGitHub) ListCheckSuites(context.Context, string, int64, string, string) ([]conditions.CheckSuite, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (g *fakeGitHub) MatchingRefs(context.Context, string, int64, string, string) ([]conditions.Ref, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (g *fakeGitHub) Compare(context.Context, string, int64, string, string) (conditions.CompareStatus, error) {
	return "", errors.New("unused")
}

// fakeDeliverer delivers into the fake store, or fails with err.
type fakeDeliverer struct {
	mu    sync.Mutex
	store *fakeStore
	err   error
	calls []string
}

func (d *fakeDeliverer) DeliverWaitResult(_ context.Context, id string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, id)
	if d.err != nil {
		return false, d.err
	}
	return d.store.markDelivered(id), nil
}

func (d *fakeDeliverer) delivered() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func newScanner(st *fakeStore, gh *fakeGitHub, d *fakeDeliverer) scanner.Service {
	return scanner.New(scanner.Deps{Store: st, GitHub: gh, Deliverer: d, Now: func() time.Time { return st.now },
		Rand: func() float64 { return 0.5 }})
}

// A wait whose condition holds is resolved met, with its evidence, and its
// result delivered once: a second scan finds nothing to do.
func TestScan_MetWaitIsResolvedAndDeliveredOnce(t *testing.T) {
	t.Parallel()
	st := newStore(t0, openWait("w1", "u1", prMerged(7), t0, t0.Add(72*time.Hour)))
	gh := &fakeGitHub{pulls: map[int]conditions.Pull{7: {Number: 7, State: "closed", Merged: true, MergeCommitSHA: "3f9c2ab", MergedAt: t0.Add(-time.Minute)}}}
	d := &fakeDeliverer{store: st}
	s := newScanner(st, gh, d)

	res, err := s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{Checked: 1, Resolved: 1, Delivered: 1}, res)
	w := st.get("w1")
	assert.Equal(t, core.WaitDelivered, w.State)
	assert.Equal(t, core.WaitOutcomeMet, w.Outcome)
	assert.JSONEq(t, `{"met":[{"index":0,"evidence":{"state":"merged","merge_commit":"3f9c2ab","merged_at":"2026-12-16T08:59:00Z"}}]}`, string(w.OutcomeDetail))
	assert.Len(t, st.checks["w1"], 1, "the deciding check is recorded, so the wait keeps its last evidence")

	res, err = s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{}, res)
	assert.Equal(t, []string{"w1"}, d.delivered(), "delivered once")
	assert.Equal(t, 1, gh.reads())
}

// A wait not due is not read; one still unmet is rescheduled at the
// backstop, never past its deadline.
func TestScan_UnmetWaitIsRescheduledAtTheBackstop(t *testing.T) {
	t.Parallel()
	st := newStore(t0,
		openWait("due", "u1", prMerged(7), t0, t0.Add(72*time.Hour)),
		openWait("later", "u1", prMerged(8), t0.Add(time.Minute), t0.Add(72*time.Hour)))
	gh := &fakeGitHub{pulls: map[int]conditions.Pull{7: {Number: 7, State: "open"}, 8: {Number: 8, State: "open"}}}
	s := newScanner(st, gh, &fakeDeliverer{store: st})

	res, err := s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{Checked: 1}, res)
	assert.Equal(t, 1, gh.reads(), "the wait not due is not read")
	w := st.get("due")
	assert.Equal(t, core.WaitOpen, w.State)
	require.NotNil(t, w.NextCheckAt)
	assert.Equal(t, t0.Add(waits.DefaultSchedule().Backstop), *w.NextCheckAt, "the 15-minute backstop (jitter at its midpoint)")
	assert.Equal(t, 1, w.CheckCount)
}

// At its deadline a wait is evaluated once more before it times out: a
// condition that became true just before is honestly met.
func TestScan_DeadlineEvaluatesBeforeTimingOut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		pull conditions.Pull
		want core.WaitOutcome
	}{
		{"met just before the deadline", conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "abc"}, core.WaitOutcomeMet},
		{"still open at the deadline", conditions.Pull{Number: 7, State: "open"}, core.WaitOutcomeTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newStore(t0, openWait("w1", "u1", prMerged(7), t0, t0))
			gh := &fakeGitHub{pulls: map[int]conditions.Pull{7: tc.pull}}
			d := &fakeDeliverer{store: st}

			_, err := newScanner(st, gh, d).Scan(context.Background())
			require.NoError(t, err)
			assert.Equal(t, 1, gh.reads(), "read once more at the deadline")
			w := st.get("w1")
			assert.Equal(t, tc.want, w.Outcome)
			assert.Equal(t, core.WaitDelivered, w.State)
		})
	}
}

// GitHub rate-limiting an owner pushes every open wait of theirs to the
// limit's reset, the limited wait included, and decides nothing.
func TestScan_RateLimitPushesBackTheOwnersWaits(t *testing.T) {
	t.Parallel()
	reset := t0.Add(20 * time.Minute)
	st := newStore(t0,
		openWait("w1", "u1", prMerged(7), t0, t0.Add(72*time.Hour)),
		openWait("w2", "u1", prMerged(8), t0.Add(5*time.Minute), t0.Add(72*time.Hour)),
		openWait("w3", "u1", prMerged(9), t0.Add(5*time.Minute), t0.Add(10*time.Minute)),
		openWait("other", "u2", prMerged(10), t0.Add(5*time.Minute), t0.Add(72*time.Hour)))
	gh := &fakeGitHub{err: &ghport.RateLimitError{Reset: reset}}
	s := newScanner(st, gh, &fakeDeliverer{store: st})

	res, err := s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{Checked: 1}, res)
	assert.Equal(t, map[string]time.Time{"u1": reset}, st.deferred)
	for id, want := range map[string]time.Time{
		"w1":    reset,
		"w2":    reset,
		"w3":    t0.Add(10 * time.Minute), // never past its deadline
		"other": t0.Add(5 * time.Minute),  // another owner's
	} {
		w := st.get(id)
		assert.Equal(t, core.WaitOpen, w.State, id)
		require.NotNil(t, w.NextCheckAt, id)
		assert.Equal(t, want, *w.NextCheckAt, id)
	}
}

// A delivery that fails leaves the wait resolved and retries it with
// backoff; the next attempt that succeeds delivers it.
func TestScan_FailedDeliveryIsRetried(t *testing.T) {
	t.Parallel()
	st := newStore(t0, openWait("w1", "u1", prMerged(7), t0, t0.Add(72*time.Hour)))
	gh := &fakeGitHub{pulls: map[int]conditions.Pull{7: {Number: 7, State: "closed", Merged: true}}}
	d := &fakeDeliverer{store: st, err: errors.New("temporal unavailable")}
	s := newScanner(st, gh, d)

	res, err := s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{Checked: 1, Resolved: 1, DeliveryFailures: 1}, res)
	w := st.get("w1")
	assert.Equal(t, core.WaitResolved, w.State, "resolved, never lost")
	assert.Equal(t, 1, w.DeliverAttempts)
	assert.Equal(t, t0.Add(waits.DefaultSchedule().DeliverMin), st.retries["w1"])

	// Not yet due: not tried again.
	_, err = s.Scan(context.Background())
	require.NoError(t, err)
	assert.Len(t, d.delivered(), 1)

	st.mu.Lock()
	st.now = st.retries["w1"]
	st.mu.Unlock()
	d.mu.Lock()
	d.err = nil
	d.mu.Unlock()
	res, err = s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.Delivered)
	assert.Equal(t, core.WaitDelivered, st.get("w1").State)
	assert.Equal(t, 1, gh.reads(), "a resolved wait is never evaluated again")
}

// A condition no retry can fix (the pull request is gone, or the owner's
// access to it) fails the wait after maxHardErrors reads in a row, with
// the reason; fewer only reschedule it.
func TestScan_RepeatedHardErrorsFailTheWait(t *testing.T) {
	t.Parallel()
	w := openWait("w1", "u1", prMerged(404), t0, t0.Add(72*time.Hour))
	w.LeafState = json.RawMessage(`[{"index":0,"met":false,"errors":1,"last_error":"gone"}]`)
	st := newStore(t0, w)
	s := newScanner(st, &fakeGitHub{pulls: map[int]conditions.Pull{}}, &fakeDeliverer{store: st})

	_, err := s.Scan(context.Background())
	require.NoError(t, err)
	got := st.get("w1")
	require.Equal(t, core.WaitOpen, got.State, "two failures in a row: retried")
	assert.Contains(t, got.LastError, "no read access")

	st.mu.Lock()
	st.now = *got.NextCheckAt
	st.mu.Unlock()
	_, err = s.Scan(context.Background())
	require.NoError(t, err)
	got = st.get("w1")
	assert.Equal(t, core.WaitOutcomeFailed, got.Outcome)
	assert.Contains(t, string(got.OutcomeDetail), "could not be read 3 times in a row")
}

// A reconnect-needed owner degrades the wait, which keeps its deadline and
// keeps being checked.
func TestScan_ReconnectNeededDegradesTheWait(t *testing.T) {
	t.Parallel()
	st := newStore(t0, openWait("w1", "u1", prMerged(7), t0, t0.Add(72*time.Hour)))
	s := newScanner(st, &fakeGitHub{err: fmt.Errorf("%w: token revoked", conditions.ErrNeedsReconnect)}, &fakeDeliverer{store: st})

	_, err := s.Scan(context.Background())
	require.NoError(t, err)
	w := st.get("w1")
	assert.Equal(t, core.WaitOpen, w.State)
	assert.Equal(t, "github_reconnect_needed", w.Degraded)
	require.NotNil(t, w.NextCheckAt)
	assert.True(t, w.NextCheckAt.After(t0) && w.NextCheckAt.Before(w.Deadline))
}

// A claim that fails resolves nothing; the deliveries owed still run.
func TestScan_FailedClaimStillDelivers(t *testing.T) {
	t.Parallel()
	resolved := openWait("w1", "u1", prMerged(7), t0, t0.Add(72*time.Hour))
	resolved.State, resolved.Outcome, resolved.NextCheckAt = core.WaitResolved, core.WaitOutcomeMet, nil
	st := newStore(t0, resolved)
	st.claimErr = errors.New("connection refused")
	d := &fakeDeliverer{store: st}

	res, err := newScanner(st, &fakeGitHub{}, d).Scan(context.Background())
	require.ErrorContains(t, err, "connection refused")
	assert.Equal(t, 1, res.Delivered)
	assert.Equal(t, []string{"w1"}, d.delivered())
}

// releaseOf answers every environment with one release whose head is
// o/r's commit c1, in state.
type releaseOf struct {
	state conditions.ReleaseCommitState
	orgs  *[]string
}

func (r releaseOf) CurrentRelease(_ context.Context, orgID, _, _ string) (*conditions.Release, error) {
	*r.orgs = append(*r.orgs, orgID)
	return &conditions.Release{Version: "v1.2.0", RecordedGates: []conditions.ReleaseRecordedGate{{Name: "apply", Status: "passed"}}, Components: []conditions.ReleaseComponent{
		{Name: conditions.ComponentHead, Repo: "github.com/o/r", Commit: "c1", State: r.state}}}, nil
}

// A release.contains wait whose release was built from a dirty tree is
// never met by it: it stays open, degraded, read in the wait's own org,
// and is checked again on the poll's backoff.
func TestScan_UnknowableReleaseDegradesTheWait(t *testing.T) {
	t.Parallel()
	cond := json.RawMessage(`[{"releaseContains":{"app":"cp","env":"prod","commit":"abcdef1","repository":"o/r","repositoryId":"42"}}]`)
	st := newStore(t0, openWait("w1", "u1", cond, t0, t0.Add(72*time.Hour)))
	var orgs []string
	s := scanner.New(scanner.Deps{Store: st, GitHub: &fakeGitHub{}, Releases: releaseOf{state: conditions.ReleaseCommitDirty, orgs: &orgs},
		Deliverer: &fakeDeliverer{store: st}, Now: func() time.Time { return st.now }, Rand: func() float64 { return 0.5 }})

	res, err := s.Scan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, scanner.Result{Checked: 1}, res)
	w := st.get("w1")
	assert.Equal(t, core.WaitOpen, w.State)
	assert.Equal(t, conditions.DegradedReleaseUnknowable, w.Degraded)
	assert.Contains(t, w.LastError, "uncommitted changes")
	assert.Equal(t, []string{"org-1"}, orgs)
	require.NotNil(t, w.NextCheckAt)
	assert.Equal(t, t0.Add(2*time.Minute), *w.NextCheckAt)
}
