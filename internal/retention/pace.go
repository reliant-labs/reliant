package retention

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// paceMinPause is the least a ledger pass waits after a batch.
	paceMinPause = 20 * time.Millisecond
	// paceBusyFactor is how many times its own duration a ledger pass waits
	// after a batch. A busy database makes a batch slower and so the wait
	// longer: the pass takes at most a fifth of the time, however slow it is.
	paceBusyFactor = 4
	// paceHeldEvery is the longest a wait goes without asking Held.
	paceHeldEvery = time.Minute
)

// ErrPassOver ends a ledger pass whose time is up (Pace.Until). What is left
// is the next pass's.
var ErrPassOver = errors.New("retention: the pass's time is up")

// Pace is how fast a ledger pass (CompactChatUpdates, PruneStepExecutions,
// PruneNodeObservations) may go. Every statement of the pass that looks for or
// deletes rows is a batch, and each batch is paid for with a wait before the
// next. The zero value does not wait.
type Pace struct {
	// RowsPerHour spreads the rows a pass covers: a batch of n rows is
	// followed by a wait of n/RowsPerHour hours. The rows of chat_updates are
	// those examined, of the other tables those deleted. 0 is no limit.
	RowsPerHour int
	// Busy adds the wait that grows with the batch's own duration
	// (paceBusyFactor), and the least wait (paceMinPause).
	Busy bool
	// Held is asked before every batch, and every paceHeldEvery of a longer
	// wait; an error ends the pass, which returns it wrapped. It is how a worker stops that lost its turn or was told to.
	// Nil is always held.
	Held func(ctx context.Context) error
	// BatchLimit is the longest one batch may take, with the Held before it:
	// past it the statement is cancelled and the pass ends with the error. A
	// turn Held takes for longer than that is never outlived by its batch,
	// however slow Held itself was. 0 is no limit.
	BatchLimit time.Duration
	// Until ends the pass with ErrPassOver before the first batch past it.
	// Zero is no end.
	Until time.Time

	// Now and Sleep are the clock; nil is the real one. For tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

func (p Pace) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// firstHalf is p for the first half of the time p has left.
func (p Pace) firstHalf() Pace {
	if !p.Until.IsZero() {
		now := p.now()
		p.Until = now.Add(p.Until.Sub(now) / 2)
	}
	return p
}

// batch runs do, one batch that covers the number of rows it returns, for at
// most BatchLimit, and waits out what it cost. An error of do is returned at
// once.
func (p Pace) batch(ctx context.Context, do func(ctx context.Context) (rows int64, err error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.Until.IsZero() && !p.now().Before(p.Until) {
		return ErrPassOver
	}
	batchCtx := ctx
	if p.BatchLimit > 0 {
		var cancel context.CancelFunc
		batchCtx, cancel = context.WithTimeout(ctx, p.BatchLimit)
		defer cancel()
	}
	if err := p.held(batchCtx); err != nil {
		return err
	}
	start := p.now()
	rows, err := do(batchCtx)
	if err != nil {
		return err
	}
	return p.wait(ctx, p.cost(rows, p.now().Sub(start)))
}

// cost is the wait after a batch of rows that took this long.
func (p Pace) cost(rows int64, took time.Duration) time.Duration {
	var d time.Duration
	if p.Busy {
		d = max(paceMinPause, paceBusyFactor*took)
	}
	if p.RowsPerHour > 0 {
		d = max(d, time.Duration(rows)*time.Hour/time.Duration(p.RowsPerHour))
	}
	return d
}

func (p Pace) held(ctx context.Context) error {
	if p.Held == nil {
		return nil
	}
	if err := p.Held(ctx); err != nil {
		return fmt.Errorf("retention: the pass may not go on: %w", err)
	}
	return nil
}

func (p Pace) wait(ctx context.Context, d time.Duration) error {
	sleep := p.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error { return Pause(d).wait(ctx) }
	}
	for ; d > paceHeldEvery; d -= paceHeldEvery {
		if err := sleep(ctx, paceHeldEvery); err != nil {
			return err
		}
		if err := p.held(ctx); err != nil {
			return err
		}
	}
	return sleep(ctx, d)
}
