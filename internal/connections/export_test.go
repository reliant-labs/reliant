// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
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

// WaitForRefusals returns once every refusal r recorded so far is written or
// given up.
func WaitForRefusals(r *Resolver) { r.refusals.writing.Wait() }

// SetRefusalClock replaces the clock the per-person limit on recorded refusals
// refills by.
func SetRefusalClock(r *Resolver, now func() time.Time) { r.refusals.now = now }

// OwnedToken is the token a resolved use of owner's connection gets.
func OwnedToken(ctx context.Context, s *TokenSource, owner core.ConnectionOwner, id string) (vault.Secret, error) {
	tok, _, err := s.token(ctx, owner, id)
	return tok, err
}

// ResetUnpinnedMeter makes the connections.unpinned_use counter be built again
// from the current global meter provider, so a test can read it.
func ResetUnpinnedMeter() {
	unpinnedOnce = sync.Once{}
}
