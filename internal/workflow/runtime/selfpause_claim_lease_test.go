// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

// A task claim must outlast the self-resume ladder (work.DefaultLease): the
// claim sweep may see the run paused at every pass until it recovers or gives
// up, and a claim released as paused before the run fails is a failure nobody
// counts.
func TestSelfPauseLadderFitsInsideATaskClaimsLease(t *testing.T) {
	t.Parallel()
	// The claim's last renewal is up to a pass before the first pause, and
	// each rung retries a step before pausing again.
	const pass = time.Minute
	ladder := pass
	for _, rung := range selfPauseBackoff {
		ladder += rung + pass
	}
	require.Less(t, ladder, work.DefaultLease-work.PausedReleaseMargin,
		"raise work.DefaultLease with selfPauseBackoff")
}
