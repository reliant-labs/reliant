// Copyright (c) 2025 Reliant Labs
package accessrefresh_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/accessrefresh"
	"github.com/reliant-labs/reliant/internal/store"
)

// The lease, the clearing and the pruning are SQL, so these run the engine
// over the real stores with a fake provider.

const integration = "fake"

var errDenied = errors.New("the user must reconnect")

// fakeSource is a provider: it answers every user with grants, or with err.
type fakeSource struct {
	mu     sync.Mutex
	grants []core.IntegrationAccessGrant
	err    error
	reads  []string
	// entered and release hold a Read in flight when set.
	entered chan struct{}
	release chan struct{}
}

func (s *fakeSource) Read(_ context.Context, userID string) ([]core.IntegrationAccessGrant, string, error) {
	s.mu.Lock()
	s.reads = append(s.reads, userID)
	grants, err := s.grants, s.err
	s.mu.Unlock()
	if s.entered != nil {
		s.entered <- struct{}{}
		<-s.release
	}
	if err != nil {
		return nil, "", err
	}
	return grants, "subject-" + userID, nil
}

func (s *fakeSource) IsPermanent(err error) bool { return errors.Is(err, errDenied) }

func (s *fakeSource) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakeSource) readUsers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reads...)
}

// refreshes is the real lease store with the trigger owners named by the test,
// recording each claim's arguments.
type refreshes struct {
	store.IntegrationAccessRefreshExtStore
	mu     sync.Mutex
	owners []string
	claims []claim
}

type claim struct{ now, leaseUntil, dueBefore time.Time }

func (r *refreshes) ListIntegrationTriggerOwners(_ context.Context, id string) ([]string, error) {
	if id != integration {
		return nil, errors.New("wrong integration " + id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.owners, nil
}

func (r *refreshes) ClaimIntegrationAccessRefresh(ctx context.Context, userID, integrationID string, now, leaseUntil, dueBefore time.Time) (bool, error) {
	r.mu.Lock()
	r.claims = append(r.claims, claim{now, leaseUntil, dueBefore})
	r.mu.Unlock()
	return r.IntegrationAccessRefreshExtStore.ClaimIntegrationAccessRefresh(ctx, userID, integrationID, now, leaseUntil, dueBefore)
}

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

type fixture struct {
	orm       orm.Context
	refreshes *refreshes
	clock     *clock
}

func newFixture(t *testing.T, owners ...string) *fixture {
	t.Helper()
	repo := db.NewTestRepo(t)
	return &fixture{
		orm:       repo.ORM(),
		refreshes: &refreshes{IntegrationAccessRefreshExtStore: store.NewIntegrationAccessRefreshExtStore(repo.ORM()), owners: owners},
		clock:     &clock{at: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)},
	}
}

// refresher is one replica's engine.
func (f *fixture) refresher(source accessrefresh.Source) *accessrefresh.Refresher {
	return accessrefresh.New(accessrefresh.Config{
		IntegrationID: integration,
		Label:         "Fake",
		Package:       "fakeaccess",
		Source:        source,
		Grants:        store.NewIntegrationEventAccessExtStore(f.orm),
		Refreshes:     f.refreshes,
		Now:           f.clock.now,
	})
}

func (f *fixture) grants(t *testing.T, userID string) []core.IntegrationAccessGrant {
	t.Helper()
	rows, err := store.ListIntegrationEventAccess(context.Background(), f.orm,
		orm.WhereEq(store.IntegrationEventAccessFieldUserID, userID),
		orm.WhereEq(store.IntegrationEventAccessFieldIntegrationID, integration))
	require.NoError(t, err)
	var out []core.IntegrationAccessGrant
	for _, row := range rows {
		out = append(out, core.IntegrationAccessGrant{AccountKey: row.AccountKey, ResourceKey: row.ResourceKey, ResourceLabel: row.ResourceLabel})
	}
	return out
}

func (f *fixture) state(t *testing.T, userID string) *core.IntegrationAccessRefresh {
	t.Helper()
	state, err := store.GetIntegrationAccessRefresh(context.Background(), f.orm, userID, integration)
	require.NoError(t, err)
	return state
}

var team = core.IntegrationAccessGrant{AccountKey: "workspace", ResourceKey: "team-1", ResourceLabel: "ENG"}

func TestRefreshDueRecordsWhatTheSourceReports(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "alice")
	source := &fakeSource{grants: []core.IntegrationAccessGrant{team}}
	start := f.clock.now()

	f.refresher(source).RefreshDue(context.Background())

	assert.Equal(t, []core.IntegrationAccessGrant{team}, f.grants(t, "alice"))
	subject, err := store.GetIntegrationAccessSubject(context.Background(), f.orm, "alice", integration, start)
	require.NoError(t, err)
	assert.Equal(t, "subject-alice", subject)
	state := f.state(t, "alice")
	require.NotNil(t, state.RefreshedAt)
	assert.True(t, state.RefreshedAt.Equal(start))
	assert.Empty(t, state.LastError)
	require.Len(t, f.refreshes.claims, 1)
	got := f.refreshes.claims[0]
	assert.Equal(t, 2*time.Minute, got.leaseUntil.Sub(got.now), "the lease")
	assert.Equal(t, accessrefresh.RefreshInterval, got.now.Sub(got.dueBefore), "due once per interval")
}

// A transient failure keeps the last snapshot; a permanent one removes it.
func TestRefreshFailures(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		kept []core.IntegrationAccessGrant
	}{
		"transient": {err: errors.New("provider unreachable"), kept: []core.IntegrationAccessGrant{team}},
		"permanent": {err: errDenied},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "alice")
			source := &fakeSource{grants: []core.IntegrationAccessGrant{team}}
			r := f.refresher(source)
			first := f.clock.now()
			r.RefreshDue(context.Background())

			f.clock.advance(accessrefresh.RefreshInterval + time.Second)
			source.fail(tc.err)
			r.RefreshDue(context.Background())

			assert.Len(t, source.readUsers(), 2)
			assert.Equal(t, tc.kept, f.grants(t, "alice"))
			state := f.state(t, "alice")
			assert.Equal(t, tc.err.Error(), state.LastError)
			require.NotNil(t, state.RefreshedAt)
			assert.True(t, state.RefreshedAt.Equal(first), "refreshed_at moves only on success")
		})
	}
}

// Grants nobody re-confirms (the trigger is gone, so nothing refreshes them)
// are dropped after a day.
func TestGrantsExpireAfterADayWithoutARefresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "alice")
	r := f.refresher(&fakeSource{grants: []core.IntegrationAccessGrant{team}})
	r.RefreshDue(context.Background())
	f.refreshes.owners = nil

	f.clock.advance(24 * time.Hour)
	r.RefreshDue(context.Background())
	assert.Len(t, f.grants(t, "alice"), 1, "not yet older than a day")

	f.clock.advance(time.Second)
	r.RefreshDue(context.Background())
	assert.Empty(t, f.grants(t, "alice"))
}

func TestTwoReplicasDoNotRefreshTheSameUserAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "alice")
	first := &fakeSource{entered: make(chan struct{}), release: make(chan struct{})}
	second := &fakeSource{}
	a, b := f.refresher(first), f.refresher(second)

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.RefreshDue(context.Background())
	}()
	testkit.Receive(t, "the first replica reading the provider", first.entered)

	b.RefreshDue(context.Background())
	assert.Empty(t, second.readUsers(), "the other replica holds the lease")

	close(first.release)
	testkit.Receive(t, "the first replica's pass ending", done)
	b.RefreshDue(context.Background())
	assert.Empty(t, second.readUsers(), "released, but not due again yet")

	f.clock.advance(accessrefresh.RefreshInterval + time.Second)
	b.RefreshDue(context.Background())
	assert.Equal(t, []string{"alice"}, second.readUsers())
}

// The provider's Label and Package are all that distinguishes its log lines,
// errors and recorded outcome.
func TestFailuresNameTheProvider(t *testing.T) {
	t.Parallel()
	var logged []string
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.MessageKey {
				logged = append(logged, a.Value.String())
			}
			return a
		},
	}))
	boom := errors.New("boom")
	var recorded []string
	owners := &accessrefresh.MockRefreshes{
		ListIntegrationTriggerOwnersFunc: func(context.Context, string) ([]string, error) {
			return []string{"unclaimable", "alice"}, nil
		},
		ClaimIntegrationAccessRefreshFunc: func(_ context.Context, userID, _ string, _, _, _ time.Time) (bool, error) {
			if userID == "unclaimable" {
				return false, boom
			}
			return true, nil
		},
		FinishIntegrationAccessRefreshFunc: func(_ context.Context, _, _ string, _ time.Time, ok bool, lastError string) error {
			assert.False(t, ok)
			recorded = append(recorded, lastError)
			return boom
		},
	}
	grants := &accessrefresh.MockGrants{
		PruneIntegrationAccessFunc: func(context.Context, time.Time) (int64, error) { return 0, boom },
	}
	source := &fakeSource{err: errors.New(strings.Repeat("x", 600))}
	cfg := accessrefresh.Config{
		IntegrationID: integration, Label: "Fake", Package: "fakeaccess",
		Source: source, Grants: grants, Refreshes: owners, Logger: logger,
	}
	accessrefresh.New(cfg).RefreshDue(context.Background())
	owners.ListIntegrationTriggerOwnersFunc = func(context.Context, string) ([]string, error) { return nil, boom }
	accessrefresh.New(cfg).RefreshDue(context.Background())

	assert.Equal(t, []string{
		"claiming a Fake access refresh failed",
		"Fake access refresh failed",
		"recording a Fake access refresh failed",
		"pruning stale Fake access failed",
		"listing Fake trigger owners failed",
	}, logged)
	assert.Equal(t, []string{strings.Repeat("x", 500)}, recorded, "the stored error is bounded")

	source.fail(nil)
	grants.ReplaceIntegrationAccessFunc = func(context.Context, string, string, string, time.Time, []core.IntegrationAccessGrant) error {
		return boom
	}
	err := accessrefresh.New(cfg).Refresh(context.Background(), "alice")
	assert.EqualError(t, err, "fakeaccess: record access: boom")
}

func TestRunRefreshesAtOnceAndStopsWithItsContext(t *testing.T) {
	t.Parallel()
	pass := make(chan struct{}, 1)
	r := accessrefresh.New(accessrefresh.Config{
		IntegrationID: integration, Package: "fakeaccess",
		Source: &fakeSource{},
		Grants: &accessrefresh.MockGrants{
			PruneIntegrationAccessFunc: func(context.Context, time.Time) (int64, error) { return 0, nil },
		},
		Refreshes: &accessrefresh.MockRefreshes{
			ListIntegrationTriggerOwnersFunc: func(context.Context, string) ([]string, error) {
				pass <- struct{}{}
				return nil, nil
			},
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	testkit.Receive(t, "the first pass", pass)
	cancel()
	testkit.Receive(t, "Run returning", done)
}
