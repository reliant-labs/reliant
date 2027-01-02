// Copyright (c) 2027 Reliant Labs
package daemonruntime

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/idlereclaim"
)

// The older worktree reap leaves every scratch worktree to the idle reclaim
// only where that one really removes them.
func TestIdleReclaimRemoves(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode   idlereclaim.Mode
		reaper bool
		goos   string
		want   bool
	}{
		{idlereclaim.ModeAuto, true, "linux", true},
		{idlereclaim.ModeAuto, false, "linux", false},
		{idlereclaim.ModeOn, false, "linux", true},
		{idlereclaim.ModeDryRun, true, "linux", false},
		{idlereclaim.ModeOff, true, "linux", false},
		{idlereclaim.ModeOn, true, "darwin", false},
		{idlereclaim.ModeOn, true, "windows", false},
	} {
		if got := idleReclaimRemoves(idlereclaim.Config{Mode: tc.mode}, tc.reaper, tc.goos); got != tc.want {
			t.Errorf("mode %s, reaper %v, %s: removes = %v, want %v", tc.mode, tc.reaper, tc.goos, got, tc.want)
		}
	}
}
