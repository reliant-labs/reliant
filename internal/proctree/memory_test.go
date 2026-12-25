// Copyright (c) 2026 Reliant Labs

package proctree

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDeriveMemoryBounds(t *testing.T) {
	for name, tc := range map[string]struct {
		available int64
		in, want  MemoryBounds
	}{
		// ovh-build-1: 126 GiB. The commands stop ~19 GiB short of it
		// (they reached 106 GiB on their own on 2026-12-15).
		"large box": {126 * gib, MemoryBounds{}, MemoryBounds{CommandsHigh: 126*gib - 126*gib*15/100, DaemonMin: 2 * gib}},
		"16 GiB":    {16 * gib, MemoryBounds{}, MemoryBounds{CommandsHigh: 12 * gib, DaemonMin: 16 * gib / 10}},
		// Too small to leave the commands anything useful: no bound.
		"tiny":    {5 * gib, MemoryBounds{}, MemoryBounds{CommandsHigh: -1, DaemonMin: 5 * gib / 10}},
		"unknown": {0, MemoryBounds{}, MemoryBounds{CommandsHigh: -1, DaemonMin: -1}},
		"set":     {126 * gib, MemoryBounds{CommandsHigh: 96 * gib, DaemonMin: 4 * gib}, MemoryBounds{CommandsHigh: 96 * gib, DaemonMin: 4 * gib}},
		"off":     {126 * gib, MemoryBounds{CommandsHigh: -1, DaemonMin: -1}, MemoryBounds{CommandsHigh: -1, DaemonMin: -1}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, DeriveMemoryBounds(tc.available, tc.in))
		})
	}
}

// The startup line says when the daemon's floor does not hold because its
// unit grants less, and what to set.
func TestMemoryStateSaysWhatTheUnitMustGrant(t *testing.T) {
	m := &memoryState{available: 126 * gib, commandsHigh: 107 * gib, daemonMin: 2 * gib}
	assert.Contains(t, m.String(), "all commands together reclaim past 107G")
	assert.Contains(t, m.String(), "set MemoryMin=2G on the unit")
	m.grantedMin = 4 * gib
	assert.Contains(t, m.String(), "the daemon keeps 2G from reclaim")
	assert.Empty(t, (*memoryState)(nil).String())
}
