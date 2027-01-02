// Copyright (c) 2027 Reliant Labs
package idlereclaim

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// The older worktree reap may run at the same time. A worktree it has locked,
// and any other of a repository it runs over, waits; the next pass looks at it
// afresh and removes it. The lock is not use of the worktree.
func TestScratch_AWorktreeTheReapHoldsGoesInTheNextPass(t *testing.T) {
	requireSafeRemoval(t)
	for _, tc := range []struct {
		name     string
		keptOnly bool
		held     string
	}{
		{"locked by the reap", false, "it is locked"},
		{"in a repository the reap runs over", true, worktreereclaim.ErrReapRunning.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			main := pushedClone(t, t.TempDir(), filepath.Join(t.TempDir(), "main"))
			dir := h.chat("c1")
			wt := filepath.Join(dir, "wt")
			gitRun(t, main, "worktree", "add", "-q", "--detach", wt, "main")
			h.age(dir, 3*day)

			reap, err := worktreereclaim.GuardReap(main, worktreereclaim.ReapScope{ScratchRoot: h.r.ScratchRoot, KeptOnly: tc.keptOnly, StateDir: t.TempDir()})
			require.NoError(t, err)
			e := h.entry(h.pass(), dir)
			require.Contains(t, e.Reason, tc.held)
			require.True(t, exists(filepath.Join(wt, "package.json")))
			require.NoError(t, reap.Release())

			e = h.entry(h.pass(), dir)
			require.Contains(t, e.Removed, "wt (git worktree)")
			require.False(t, exists(wt))
		})
	}
}
