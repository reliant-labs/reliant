// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/stallwatch"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// recentStallWindow is how recently a stall must have ended to be named in a
// disconnect: the gateway reaps a stream silent for 90s, and the daemon's own
// liveness check gives up after 90s more.
const recentStallWindow = 5 * time.Minute

// recordStall is stallwatch.Config.OnStall: the stall is logged, at WARN with
// the machine's pressure, and recorded for `reliant daemon status`.
func (d *daemonClient) recordStall(s stallwatch.Stall) {
	logging.Warn(logPrefix+" The daemon did not run for a while",
		"stall_ms", s.Duration.Milliseconds(),
		"stall_started", s.At.UTC(),
		"cause", s.Cause(),
		"psi_memory_full_avg60", s.Pressure.MemoryFull,
		"psi_memory_some_avg60", s.Pressure.MemorySome,
		"psi_io_some_avg60", s.Pressure.IOSome,
		"psi_cpu_some_avg60", s.Pressure.CPUSome,
		"stalls", s.N,
		"detail", s.Explain(),
	)
	if err := daemonstate.SetStall(d.bootCfg.DataDir, s.N, daemonstate.Stall{
		At: s.At.UTC(), DurationMS: s.Duration.Milliseconds(), Cause: s.Cause(), Detail: s.Explain(),
	}); err != nil {
		logging.Warn(logPrefix+" Failed to record a stall", "error", err)
	}
}

// stallHealthChanged is stallwatch.Config.OnHealth: wake the heartbeat.
func (d *daemonClient) stallHealthChanged() {
	select {
	case d.stallHealth <- struct{}{}:
	default:
	}
}
