// Copyright (c) 2025 Reliant Labs

package connections

import (
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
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

// SetServiceUnpinnedRefuseAfter replaces the deadline the service judges a
// create without allowed hosts by.
func SetServiceUnpinnedRefuseAfter(s *Service, deadline string) {
	s.unpinnedAfter = deadline
}

// OpenGrantGateForAuditTests lets r resolve a grants-mode connection, so a test
// of what happens AFTER the gate (the use audit, the per-request rows) can run
// before the grant check exists. The refusal itself is tested through the
// default gate; this only replaces it in a resolver a test built.
func OpenGrantGateForAuditTests(r *Resolver) {
	r.grantGate = func(*core.Connection) error { return nil }
}

// OpenTestGateForAuditTests lets s test a grants-mode connection, so a test of
// what the audited connection test writes can run before the grant check
// exists. The refusal itself is tested through the default gate.
func OpenTestGateForAuditTests(s *Service) {
	s.testGate = func(*core.Connection) error { return nil }
}

// ResetUnpinnedMeter makes the connections.unpinned_use counter be built again
// from the current global meter provider, so a test can read it.
func ResetUnpinnedMeter() {
	unpinnedOnce = sync.Once{}
}
