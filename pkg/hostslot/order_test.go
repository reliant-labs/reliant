package hostslot

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func withOrder(opt Options, order string) Options {
	opt.Lane = LaneExpress
	opt.Env = append(append([]string(nil), opt.Env...), EnvOrder+"="+order)
	return opt
}

func shrinkOrderMaxWait(t *testing.T, d time.Duration) {
	t.Helper()
	was := orderMaxWait
	orderMaxWait = d
	t.Cleanup(func() { orderMaxWait = was })
}

// Filed in the reverse order: a merge gate, a check and a preflight of one
// pipeline.
func TestAcquire_ExpressOrderDecidesWhoGoesFirst(t *testing.T) {
	opt := testOpts(t, 1)
	held := acquire(t, opt)
	deferred := watchDeferral(t)
	none := startAcquire(t, withLane(opt, LaneExpress), 1)
	early := startAcquire(t, withOrder(opt, OrderEarly), 2)
	waitSignal(t, deferred)
	first := startAcquire(t, withOrder(opt, OrderFirst), 3)

	rep, err := Status(Heavy, opt)
	if err != nil {
		t.Fatal(err)
	}
	if w := rep.Waiting; len(w) != 3 || w[0].Order != OrderFirst || w[1].Order != OrderEarly || w[2].Order != "" {
		t.Fatalf("Waiting = %+v, want first, early, then the one with no order", w)
	}

	_ = held.Release()
	s := receive(t, first)
	notYet(t, early, "the early waiter")
	notYet(t, none, "the waiter with no order")
	_ = s.Release()
	s = receive(t, early)
	notYet(t, none, "the waiter with no order")
	_ = s.Release()
	_ = receive(t, none).Release()
}

func TestAcquire_SameOrderIsFIFOAndAnEmptySlotIsTakenAtOnce(t *testing.T) {
	opt := testOpts(t, 1)
	held := acquire(t, opt)
	a := startAcquire(t, withOrder(opt, OrderEarly), 1)
	b := startAcquire(t, withOrder(opt, OrderEarly), 2)
	_ = held.Release()
	s := receive(t, a)
	notYet(t, b, "the younger waiter of the same order")
	_ = s.Release()
	_ = receive(t, b).Release()

	s = acquire(t, withOrder(opt, OrderFirst))
	if s.Waited() != 0 {
		t.Errorf("a free slot was taken after %s, want at once", s.Waited())
	}
	_ = s.Release()
}

func TestAcquire_ALowerOrderIsNotStarved(t *testing.T) {
	shrinkOrderMaxWait(t, 100*time.Millisecond)
	opt := testOpts(t, 2)
	b, e := acquire(t, opt), acquire(t, withLane(opt, LaneExpress))
	defer func() { _ = e.Release() }()
	none := startAcquire(t, withLane(opt, LaneExpress), 1)
	// A live ticket of a higher order whose waiter never takes the slot.
	q := queue{dir: filepath.Join(opt.Dir, Heavy, expressQueueDir)}
	tk, err := q.enqueue(opt.record("", LaneExpress), orderFirst)
	if err != nil {
		t.Fatal(err)
	}
	defer tk.remove()
	_ = b.Release()
	_ = receive(t, none).Release()
}

func TestAcquire_BulkIgnoresTheOrder(t *testing.T) {
	opt := testOpts(t, 1)
	held := acquire(t, opt)
	deferred := watchDeferral(t)
	bulk := startAcquire(t, withLane(withOrder(opt, OrderFirst), LaneBulk), 1)
	express := startAcquire(t, withLane(opt, LaneExpress), 1)
	waitSignal(t, deferred)
	_ = held.Release()
	s := receive(t, express)
	notYet(t, bulk, "the bulk waiter that set an order")
	_ = s.Release()
	_ = receive(t, bulk).Release()
}

func TestTicketOrder(t *testing.T) {
	for name, want := range map[string]order{
		"1798183226961576225-2830837":       orderNone, // as a forge before orders names it
		"1798183226961576225-2830837-early": orderEarly,
		"1798183226961576225-2830837-first": orderFirst,
		"1798183226961576225-2830837-later": orderNone, // a newer forge's
	} {
		if got := ticketOrder(name); got != want {
			t.Errorf("ticketOrder(%q) = %q, want %q", name, got, want)
		}
	}
	for v, want := range map[string]order{"": orderNone, " First ": orderFirst, "early": orderEarly, "2": orderNone} {
		if got := (Options{Env: []string{EnvOrder + "=" + v}}).order(); got != want {
			t.Errorf("%s=%q is order %q, want %q", EnvOrder, v, got, want)
		}
	}
	// A dead waiter's ordered ticket is reaped like any other.
	q := queue{dir: t.TempDir()}
	dead := filepath.Join(q.dir, "0000000000000000001-1-first")
	if err := os.WriteFile(dead, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := q.above(orderNone); n != 0 {
		t.Errorf("a dead ordered ticket still counts: %d", n)
	}
}
