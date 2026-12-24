// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"errors"
	"slices"
	"sync"

	"github.com/reliant-labs/reliant/internal/logging"
)

// KindBackground is a background process (internal/llm/tools/shell).
const KindBackground = "background"

// Owner is a part of the daemon whose processes cross a swap.
type Owner interface {
	// HandOff stops reading and waiting for the owner's processes and
	// returns them, as the last thing before the exec; the owner starts
	// nothing more. With canTake false the next image does not take them: the
	// owner returns none, and ends what cannot outlive the exec; so it does
	// with a process CanHandOver refuses. takeBack undoes it when the exec
	// failed and this image runs on, or before a second HandOff.
	HandOff(canTake bool) (procs []Process, takeBack func())
}

var owners struct {
	mu     sync.Mutex
	byKind map[string]Owner
}

// kinds are the kinds of process this image takes over, in the order their
// owners hand them off.
var kinds = []string{KindBackground}

// SetOwner makes o the owner of kind's processes.
func SetOwner(kind string, o Owner) {
	owners.mu.Lock()
	defer owners.mu.Unlock()
	if owners.byKind == nil {
		owners.byKind = map[string]Owner{}
	}
	owners.byKind[kind] = o
}

// SwapExec execs the binary a self-update installed, handing it every owner's
// processes (selfupdate.Config.Exec). A binary a daemon updates to is newer
// than this one, so it takes every kind.
func SwapExec(path string, argv, env []string) error {
	return swap(path, argv, env, Version, takes())
}

// RevertExec execs the previous binary, put back because this one did not
// confirm itself (selfupdate.BootOptions.Exec). It gets the kinds it said it
// takes, in the format it wrote itself. One that wrote no handoff reads none:
// it gets back only what it handed over by other means (the background
// journal), and everything else ends.
func RevertExec(path string, argv, env []string) error {
	version, previousTakes := received()
	return swap(path, argv, env, version, previousTakes)
}

// takes is what this image says it takes over.
func takes() []string { return append(slices.Clone(kinds), kindSandboxInit) }

func swap(path string, argv, env []string, version int, next []string) error {
	owners.mu.Lock()
	defer owners.mu.Unlock()
	if version != 0 && slices.Contains(next, kindSandboxInit) && starter.running.Load() {
		err := handOver(path, argv, env, version, next, true)
		if !errors.Is(err, errStartThreadBusy) {
			return err
		}
		logging.Warn("A command start is stuck, so the credentials-none commands are stopped for the update")
	}
	return handOver(path, argv, env, version, next, false)
}

// handOver collects the owners' processes and execs path with them, keeping
// the sandbox inits alive or not. When it returns, the exec failed, and every
// owner has its processes back.
func handOver(path string, argv, env []string, version int, next []string, keepInits bool) error {
	setStaying := func(v bool) {
		inits.mu.Lock()
		inits.staying = v
		inits.mu.Unlock()
	}
	setStaying(!keepInits)
	defer setStaying(false)
	h := &Handoff{Version: version, Kinds: takes(), Processes: Remaining()}
	for _, kind := range kinds {
		o := owners.byKind[kind]
		if o == nil {
			continue
		}
		procs, takeBack := o.HandOff(slices.Contains(next, kind))
		if takeBack != nil {
			defer takeBack() // reached only when the exec failed
		}
		h.Processes = append(h.Processes, procs...)
	}
	logging.Info("Replacing the daemon's image", "path", path, "processes_handed_over", len(h.Processes))
	switch {
	case version == 0:
		return execPlain(path, argv, env)
	case keepInits:
		return execKeepingInits(path, argv, env, h)
	}
	return Exec(path, argv, env, h)
}
