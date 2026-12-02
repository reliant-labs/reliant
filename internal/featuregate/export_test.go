// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"testing"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// NewWithClockForTest is New with the entitled-orgs cache read against now,
// so a test can step past EntitledCacheTTL.
func NewWithClockForTest(cfg *configv1.GtmConfig, membership Membership, entitled EntitledOrgs, now func() time.Time) Gate {
	g := New(cfg, membership, entitled)
	if gg, ok := g.(*gate); ok && gg.entitled != nil {
		gg.entitled.now = now
	}
	return g
}

// SetTimeoutsForTest shortens the membership timeouts for the length of a
// test. It swaps package state, so the test must not run in parallel.
func SetTimeoutsForTest(tb testing.TB, check, allowedForUser time.Duration) {
	tb.Helper()
	prevCheck, prevAll := checkTimeout, allowedForUserTimeout
	checkTimeout, allowedForUserTimeout = check, allowedForUser
	tb.Cleanup(func() { checkTimeout, allowedForUserTimeout = prevCheck, prevAll })
}
