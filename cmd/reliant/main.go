// Copyright (c) 2025 Reliant Labs
package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/reliant-labs/reliant/cmd/reliant/cmd"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/ghshim"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/pid1"
)

// main stays on the process's main thread, which hotswap.Main needs.
func init() { runtime.LockOSThread() }

func main() {
	// The sandbox helper for `credentials: none` commands is this binary
	// re-executed. It is the init of its own PID namespace, so it runs before
	// pid1.Init (which would wrap it in another init) and before anything else.
	credsandbox.Dispatch()

	// A daemon that updated itself in place left its running commands to this
	// image: take their descriptors before anything can inherit them.
	if err := hotswap.Receive(); err != nil {
		fmt.Fprintln(os.Stderr, "reliant: the commands running across the update are lost:", err)
	}

	// First, before anything forks: as a container's PID 1, become a minimal
	// init that reaps orphans and run the command in a child.
	pid1.Init()

	// A daemon runs each heavy command under this binary as its slot wrapper
	// (`reliant __heavy-slot …`); that process is the wrapper, not the CLI.
	heavyjob.Dispatch()

	// An agent's `gh pr create` runs through this binary (`reliant
	// __gh-shim …`), which names the agent's chat in the pull request body.
	ghshim.Dispatch()

	// The main thread is kept for starting credential sandboxes, so they
	// survive a self-update.
	hotswap.Main(cmd.Execute)
}
