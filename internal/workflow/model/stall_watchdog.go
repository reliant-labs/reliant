// Copyright (c) 2026 Reliant Labs
package model

import reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

// StallWatchdogIgnore is the one value Node.stall_watchdog takes: the node is
// a keep-alive (a lease heartbeat beside the work), which the reconciler's
// stall watchdog does not count as work in flight.
const StallWatchdogIgnore = "ignore"

// IsKeepAlive reports whether the node is marked stall_watchdog: ignore. Only
// a run node can be.
func IsKeepAlive(n *reliantv1.Node) bool {
	return n.GetType() == NodeTypeRun && n.GetStallWatchdog() == StallWatchdogIgnore
}
