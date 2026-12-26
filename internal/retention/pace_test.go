package retention_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/store"
)

// paceClock is a Pace's clock: a wait moves it on, and so does a batch, by
// what the test says one takes.
type paceClock struct {
	at    time.Time
	waits []time.Duration
}

func (c *paceClock) pace() retention.Pace {
	return retention.Pace{
		Now: func() time.Time { return c.at },
		Sleep: func(ctx context.Context, d time.Duration) error {
			c.waits = append(c.waits, d)
			c.at = c.at.Add(d)
			return ctx.Err()
		},
	}
}

// compactChats runs a compaction pass over one chat whose log takes batches
// batches of 1000 examined rows, each taking took on the clock, and returns
// what it did and how many batches ran.
func compactChats(t *testing.T, c *paceClock, pace retention.Pace, batches int, took time.Duration) (retention.ChatCompactionResult, int, error) {
	t.Helper()
	ran := 0
	svc, err := retention.New(retention.Deps{
		ChatUpdates: &retention.MockChatUpdates{
			ChatsDueForCompactionFunc: func(context.Context, time.Time, string, int) ([]store.ChatCompactionDue, error) {
				return []store.ChatCompactionDue{{ChatID: "chat-paced"}}, nil
			},
			CompactChatUpdatesFunc: func(context.Context, string, int64, time.Time, int) (store.ChatCompactionBatch, error) {
				ran++
				c.at = c.at.Add(took)
				return store.ChatCompactionBatch{Examined: 1000, Deleted: 900, Done: ran == batches}, nil
			},
		},
		Steps: &retention.MockSteps{}, Observations: &retention.MockObservations{}, Cursors: &retention.MockCursors{},
		RunLogs: &retention.MockRunLogs{}, StartKeys: &retention.MockStartKeys{},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.CompactChatUpdates(context.Background(), c.at, pace)
	return res, ran, err
}

// A pass covers no more than RowsPerHour, whatever its batches take.
func TestPace_RowsPerHourIsTheMostAPassCovers(t *testing.T) {
	t.Parallel()
	c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
	start, pace := c.at, c.pace()
	pace.RowsPerHour = 500_000
	res, _, err := compactChats(t, c, pace, 1000, 0)
	if err != nil || res.Examined != 1_000_000 {
		t.Fatalf("pass = %+v, %v; want a million rows examined", res, err)
	}
	if took := c.at.Sub(start); took != 2*time.Hour {
		t.Fatalf("a million rows took %v at 500,000 an hour, want 2h", took)
	}
}

// A slow batch, which is what a busy database makes of one, is followed by a
// longer wait than the rows alone ask for.
func TestPace_BusyWaitsLongerAfterASlowBatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ took, want time.Duration }{
		{0, 7200 * time.Millisecond}, // 1000 rows at 500,000 an hour
		{time.Second, 7200 * time.Millisecond},
		{10 * time.Second, 40 * time.Second},
	} {
		c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
		pace := c.pace()
		pace.RowsPerHour, pace.Busy = 500_000, true
		if _, _, err := compactChats(t, c, pace, 1, tc.took); err != nil {
			t.Fatal(err)
		}
		// waits[0] is the lookup's, which covered no rows.
		if len(c.waits) != 2 || c.waits[0] != 20*time.Millisecond || c.waits[1] != tc.want {
			t.Errorf("a batch of %v: waits = %v, want 20ms after the lookup and then %v", tc.took, c.waits, tc.want)
		}
	}
}

// A pass whose turn is gone runs no further batch and reports what it did.
func TestPace_HeldEndsThePassBeforeTheNextBatch(t *testing.T) {
	t.Parallel()
	c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
	gone, asked := errors.New("the turn is gone"), 0
	pace := c.pace()
	pace.Held = func(context.Context) error {
		if asked++; asked > 3 { // the lookup, then two batches
			return gone
		}
		return nil
	}
	res, ran, err := compactChats(t, c, pace, 10, 0)
	if !errors.Is(err, gone) || ran != 2 || res.Deleted != 1800 {
		t.Fatalf("pass = %+v after %d batches, %v; want two batches and the turn's error", res, ran, err)
	}
}

// A wait longer than a minute asks Held every minute: that is what renews the
// worker's turn, which would otherwise run out and let a second worker in.
func TestPace_ALongWaitKeepsAskingHeld(t *testing.T) {
	t.Parallel()
	c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
	last, longest := c.at, time.Duration(0)
	pace := c.pace()
	pace.RowsPerHour = 1000 // an hour a batch
	pace.Held = func(context.Context) error {
		longest, last = max(longest, c.at.Sub(last)), c.at
		return nil
	}
	if _, _, err := compactChats(t, c, pace, 2, 0); err != nil {
		t.Fatal(err)
	}
	if longest != time.Minute {
		t.Fatalf("Held went %v without being asked, want a minute", longest)
	}
}

// A pass whose time is up ends with ErrPassOver, not a failure of its own.
func TestPace_UntilEndsThePass(t *testing.T) {
	t.Parallel()
	c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
	pace := c.pace()
	pace.RowsPerHour, pace.Until = 1_000_000, c.at.Add(10*time.Second) // 3.6s a batch
	res, ran, err := compactChats(t, c, pace, 10, 0)
	if !errors.Is(err, retention.ErrPassOver) || ran != 3 || res.Examined != 3000 {
		t.Fatalf("pass = %+v after %d batches, %v; want three batches and ErrPassOver", res, ran, err)
	}
}

// The limit counts from before the turn is renewed, so a renewal the database
// answered slowly leaves the batch less time, never the turn.
func TestPace_ASlowRenewalCountsTowardsTheBatchLimit(t *testing.T) {
	t.Parallel()
	pace := (&paceClock{}).pace()
	pace.BatchLimit = time.Minute
	var renewal time.Time
	pace.Held = func(ctx context.Context) error {
		renewal, _ = ctx.Deadline()
		return nil
	}
	svc, err := retention.New(retention.Deps{
		ChatUpdates: &retention.MockChatUpdates{
			ChatsDueForCompactionFunc: func(ctx context.Context, _ time.Time, _ string, _ int) ([]store.ChatCompactionDue, error) {
				if batch, ok := ctx.Deadline(); !ok || !batch.Equal(renewal) {
					t.Errorf("the batch ends at %v, its renewal at %v; want one limit over both", batch, renewal)
				}
				return nil, nil
			},
		},
		Steps: &retention.MockSteps{}, Observations: &retention.MockObservations{}, Cursors: &retention.MockCursors{},
		RunLogs: &retention.MockRunLogs{}, StartKeys: &retention.MockStartKeys{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompactChatUpdates(context.Background(), time.Now(), pace); err != nil {
		t.Fatal(err)
	}
	if renewal.IsZero() {
		t.Fatal("the renewal had no limit")
	}
}

// deferredWorld is a step prune over root runs in memory: deferred ones whose
// tree never becomes prunable, and new ones after the cursor.
type deferredWorld struct {
	deferred, fresh []string
	visited         []string
	cursors         map[string]string
}

func (w *deferredWorld) service(t *testing.T) retention.Service {
	t.Helper()
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	after := func(all []string, id string, limit int) []string {
		var out []string
		for _, r := range all {
			if r > id && len(out) < limit {
				out = append(out, r)
			}
		}
		return out
	}
	svc, err := retention.New(retention.Deps{
		Steps: &retention.MockSteps{
			DeferredStepRetentionRootsFunc: func(_ context.Context, id string, limit int) ([]string, error) {
				return after(w.deferred, id, limit), nil
			},
			StepRetentionRootsFunc: func(_ context.Context, _, _ time.Time, id string, limit int) ([]store.StepRetentionRoot, error) {
				var out []store.StepRetentionRoot
				for _, r := range after(w.fresh, id, limit) {
					out = append(out, store.StepRetentionRoot{ID: r, CompletedAt: at})
				}
				return out, nil
			},
			PruneRunStepsFunc: func(_ context.Context, id string, _ time.Time, _ int) (int64, error) {
				w.visited = append(w.visited, id)
				return 0, nil
			},
			RunStepsLeftFunc:              func(context.Context, string, time.Time) (bool, error) { return false, nil },
			RunHasUnprunableWorkflowsFunc: func(_ context.Context, id string, _ time.Time) (bool, error) { return id < "new", nil },
			DeferStepRetentionRootFunc:    func(context.Context, string) error { return nil },
			ClearStepRetentionRootFunc:    func(context.Context, string) error { return nil },
		},
		Cursors: &retention.MockCursors{
			ReadLedgerRetentionCursorFunc: func(_ context.Context, name string) (time.Time, string, error) {
				return at, w.cursors[name], nil
			},
			AdvanceLedgerRetentionCursorFunc: func(_ context.Context, name string, _ time.Time, id string) error {
				w.cursors[name] = id
				return nil
			},
			SetLedgerRetentionCursorFunc: func(_ context.Context, name, id string) error {
				w.cursors[name] = id
				return nil
			},
		},
		ChatUpdates: &retention.MockChatUpdates{}, Observations: &retention.MockObservations{},
		RunLogs: &retention.MockRunLogs{}, StartKeys: &retention.MockStartKeys{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// Runs that stay deferred for good fill more than one pass. Every pass still
// gets to new runs, and the next pass goes on with the deferred ones where
// this one stopped, so all of both are reached.
func TestPruneStepExecutions_ADeferredBacklogStarvesNobody(t *testing.T) {
	t.Parallel()
	w := &deferredWorld{cursors: map[string]string{}}
	for i := range 250 {
		w.deferred = append(w.deferred, fmt.Sprintf("deferred-%03d", i))
		w.fresh = append(w.fresh, fmt.Sprintf("new-%03d", i))
	}
	svc := w.service(t)
	c := &paceClock{at: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)}
	seen := map[string]bool{}
	passes := 0
	for ; len(seen) < 500; passes++ {
		if passes == 10 {
			t.Fatalf("after 10 passes only %d of 500 runs were reached", len(seen))
		}
		w.visited = nil
		pace := c.pace()
		pace.Busy, pace.Until = true, c.at.Add(2*time.Second) // 100 batches of 20ms
		if _, err := svc.PruneStepExecutions(context.Background(), c.at, pace); err != nil && !errors.Is(err, retention.ErrPassOver) {
			t.Fatal(err)
		}
		fresh := 0
		for _, id := range w.visited {
			seen[id] = true
			if id >= "new" {
				fresh++
			}
		}
		if passes < 5 && fresh < 40 {
			t.Fatalf("pass %d reached %d new runs, want about half of its 100 batches", passes, fresh)
		}
	}
	if passes < 5 {
		t.Fatalf("everything took %d passes: the backlog did not outlast one", passes)
	}
}

// A pass with time for all visits each deferred run once, wherever the last
// one stopped.
func TestPruneStepExecutions_VisitsEachDeferredRunOnce(t *testing.T) {
	t.Parallel()
	for _, from := range []string{"", "deferred-000", "deferred-120", "deferred-249", "deferred-gone"} {
		w := &deferredWorld{cursors: map[string]string{"step_executions/deferred": from}}
		for i := range 250 {
			w.deferred = append(w.deferred, fmt.Sprintf("deferred-%03d", i))
		}
		if _, err := w.service(t).PruneStepExecutions(context.Background(), time.Now(), retention.Pace{}); err != nil {
			t.Fatal(err)
		}
		slices.Sort(w.visited)
		if !slices.Equal(w.visited, w.deferred) {
			t.Errorf("from %q: %d visits, want each of 250 once", from, len(w.visited))
		}
	}
}
