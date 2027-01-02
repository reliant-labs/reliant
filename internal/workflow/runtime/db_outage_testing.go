// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"testing"
	"time"
)

// SetDatabaseProbeBackoffForTest sets the delay before the first probe of a database that did not
// answer, for the activities registered on r during a test.
func SetDatabaseProbeBackoffForTest(tb testing.TB, r *ActivityRegistry, d time.Duration) {
	tb.Helper()
	prev := r.dbOutage.firstBackoff
	r.dbOutage.firstBackoff = d
	tb.Cleanup(func() { r.dbOutage.firstBackoff = prev })
}
