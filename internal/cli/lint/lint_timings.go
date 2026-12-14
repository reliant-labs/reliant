package lint

// A slow `forge lint` says where its time went. A full lint on control-plane
// took 17 minutes, and --quiet printed nothing but the verdict, so nobody
// could tell a slow lane from a heavy-slot queue (agent bug report 5bc520d1).
// The heartbeat names a lane while it runs; this line is what is left once the
// run is over.
//
// One line on stderr, before the verdict: --quiet's stdout stays the verdict
// alone, and a run read as 2>&1 still ends on it. A fast run prints nothing.
// --json is untouched: its document's shape is a public surface.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

const (
	// slowLintRun is how long a run takes before it prints its timings.
	slowLintRun = time.Minute
	// slowLintLane is the shortest lane the timing line names.
	slowLintLane = 5 * time.Second
)

// slotWaitKey carries how long the run queued for its heavy slot.
type slotWaitKey struct{}

func withSlotWait(ctx context.Context, d time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, slotWaitKey{}, d)
}

func slotWaitFrom(ctx context.Context) time.Duration {
	if ctx == nil {
		return 0
	}
	d, _ := ctx.Value(slotWaitKey{}).(time.Duration)
	return d
}

// printSlowLintTimings writes the timing line for a run that took total
// (after its slot was held) and queued wait for the slot first: the total,
// the wait when there was one, and every lane over slowLintLane, slowest
// first.
func printSlowLintTimings(w io.Writer, outcomes []lintStepOutcome, total, wait time.Duration) {
	if total+wait < slowLintRun {
		return
	}
	var parts []string
	if wait >= time.Second {
		parts = append(parts, "waited "+roundDuration(wait)+" for a heavy slot")
	}
	slow := make([]lintStepOutcome, 0, len(outcomes))
	for _, o := range outcomes {
		if o.elapsed >= slowLintLane {
			slow = append(slow, o)
		}
	}
	sort.SliceStable(slow, func(i, j int) bool { return slow[i].elapsed > slow[j].elapsed })
	for _, o := range slow {
		parts = append(parts, o.name+" "+roundDuration(o.elapsed))
	}
	line := fmt.Sprintf("⏱  lint took %s", roundDuration(total+wait))
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}
	fmt.Fprintln(w, line)
}

func roundDuration(d time.Duration) string {
	return d.Round(time.Second).String()
}
