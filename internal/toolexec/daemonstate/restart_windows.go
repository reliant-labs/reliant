// Copyright (c) 2026 Reliant Labs
//go:build windows

package daemonstate

import "os"

// RestartSignal is nil on Windows, which has no user signal: a daemon there
// does not take restart requests (State.RestartRequests stays false), and
// `reliant daemon restart` says so.
var RestartSignal os.Signal
