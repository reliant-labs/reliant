package engine_run

import (
	"testing"
	"time"
)

// SetStreamTimingForTest shortens StreamRunEvents' timing for the length of a
// test. It swaps package state, so the test must not run in parallel.
func SetStreamTimingForTest(tb testing.TB, poll, heartbeat, maxDuration time.Duration) {
	tb.Helper()
	p, h, m := pollInterval, heartbeatInterval, maxStreamDuration
	pollInterval, heartbeatInterval, maxStreamDuration = poll, heartbeat, maxDuration
	tb.Cleanup(func() { pollInterval, heartbeatInterval, maxStreamDuration = p, h, m })
}
