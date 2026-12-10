// Copyright (c) 2025 Reliant Labs

package connections

import (
	"sync"
	"time"
)

// SetBrokerClock replaces the clock the broker stamps and checks flow expiry
// with. Expiry is decided in Go (ConsumeOAuthFlow is handed b.now()), so a test
// must move THIS clock to put a flow past its TTL — editing expires_at with the
// database's now() compares two different clocks.
func SetBrokerClock(b *Broker, now func() time.Time) {
	b.now = now
}

// SetResolverClock replaces the clock the unpinned-connection deadline is
// judged by.
func SetResolverClock(r *Resolver, now func() time.Time) {
	r.now = now
}

// SetUnpinnedRefuseAfter replaces the deadline the resolver judges legacy
// connections by (the value of UnpinnedRefuseAfter, or a test's own).
func SetUnpinnedRefuseAfter(r *Resolver, deadline string) {
	r.unpinnedAfter = deadline
}

// ResetUnpinnedMeter makes the connections.unpinned_use counter be built again
// from the current global meter provider, so a test can read it.
func ResetUnpinnedMeter() {
	unpinnedOnce = sync.Once{}
}
