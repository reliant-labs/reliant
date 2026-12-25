// Copyright (c) 2026 Reliant Labs
//go:build selfupdate_e2e

package daemonruntime

import "time"

// The runtime of the daemon e2e/selfupdate runs (upgrade_self.go,
// selfUpdateTestWaits). The soak and the overdue bound need nothing here: they
// are configuration (RELIANT_DAEMON_AUTO_UPDATE_SOAK, _WITHIN).
func init() {
	selfUpdateTestWaits = func(u *upgradeDrain) {
		u.stageEvery = 250 * time.Millisecond
		u.selfRetry = 500 * time.Millisecond
		u.quietIdle = 300 * time.Millisecond
		u.quietDrain = 5 * time.Second
		u.overdueDrain = 2 * time.Second
		u.overdueRetry = 500 * time.Millisecond
		u.poll = 50 * time.Millisecond
	}
	// The daemon under test may be started by an agent of this machine's own
	// daemon. It would then take that daemon's delegated cgroup for its own:
	// sweep it, make cgroups in it and set its limits. "-" is none at all.
	testCgroupRoot = "-"
}
