package retention_test

import (
	"context"
	"errors"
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
