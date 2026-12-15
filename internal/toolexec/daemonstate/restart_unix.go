// Copyright (c) 2026 Reliant Labs
//go:build !windows

package daemonstate

import (
	"os"
	"syscall"
)

// RestartSignal asks the daemon to act on its RestartRequestFile (restart.go).
// SIGUSR2 because a daemon that does not listen for it (one that predates
// `reliant daemon restart`) ignores it — Go catches it and does nothing —
// where SIGHUP would stop that daemon outright.
var RestartSignal os.Signal = syscall.SIGUSR2
