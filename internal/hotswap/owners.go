// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// KindCall is a tool call in flight, with the command it runs if it runs
	// one (internal/toolexec/daemonruntime).
	KindCall = "call"
	// KindBackground is a background process (internal/llm/tools/shell).
	KindBackground = "background"
	// KindTerminal is a terminal session's shell (internal/terminal).
	KindTerminal = "terminal"
)

// ErrNotHandedOver is an update that was not made because what the next image
// needs of the running commands could not be written down: the output one has
// printed (Process.Stash), or the handoff itself. That image would have to end
// them. This one goes on with them.
var ErrNotHandedOver = errors.New("hotswap: the running commands could not be handed over")

// Owner is a part of the daemon whose processes cross a swap.
type Owner interface {
	// HandOff stops reading and waiting for the owner's processes and
	// returns them, as the last thing before the exec; the owner starts
	// nothing more. With canTake false the next image does not take them: the
	// owner returns none, and ends what cannot outlive the exec; so it does
	// with a process CanHandOver refuses. takeBack undoes it when the exec
	// failed or was not made, and this image runs on.
	HandOff(canTake bool) (procs []Process, takeBack func())
}

var owners struct {
	mu     sync.Mutex
	byKind map[string]Owner
}

// kinds are the kinds of process this image takes over, in the order their
// owners hand them off. Calls first: one that is just ending is waited for,
// and nothing should be frozen meanwhile.
var kinds = []string{KindCall, KindBackground, KindTerminal}

// SetOwner makes o the owner of kind's processes.
func SetOwner(kind string, o Owner) {
	owners.mu.Lock()
	defer owners.mu.Unlock()
	setOwnerLocked(kind, o)
}

// TakeAs makes o the owner of kind's processes and has it register those the
// previous image handed over (Take). For a swap that is one step: a revert
// while this image starts finds each of them still inherited or with o, never
// with neither. register runs under the lock a swap holds: it must not call
// SetOwner or TakeAs.
func TakeAs(kind string, o Owner, register func([]Process)) {
	owners.mu.Lock()
	defer owners.mu.Unlock()
	setOwnerLocked(kind, o)
	register(Take(kind))
}

func setOwnerLocked(kind string, o Owner) {
	if owners.byKind == nil {
		owners.byKind = map[string]Owner{}
	}
	owners.byKind[kind] = o
}

// SwapExec execs the binary a self-update installed, handing it every owner's
// processes (selfupdate.Config.Exec). A binary a daemon updates to is newer
// than this one, so it takes every kind. It does not exec when that would cost
// a command its output (ErrNotHandedOver).
func SwapExec(path string, argv, env []string) error {
	return swap(path, argv, env, Version, takes(), true)
}

// RevertExec execs the previous binary, put back because this one did not
// confirm itself (selfupdate.BootOptions.Exec). It gets the kinds it said it
// takes, in the format it wrote itself. One that wrote no handoff reads none:
// it gets back only what it handed over by other means (the background
// journal), and everything else ends.
//
// A command whose output could not be written down does not stop a revert, and
// ends in the previous image: this one does not reach the gateway, or is just
// exiting, so staying would cost the machine its daemon.
func RevertExec(path string, argv, env []string) error {
	version, previousTakes := received()
	return swap(path, argv, env, version, previousTakes, false)
}

// takes is what this image says it takes over.
func takes() []string { return append(slices.Clone(kinds), kindSandboxInit) }

func swap(path string, argv, env []string, version int, next []string, mayDecline bool) error {
	if StopAsked() {
		return ErrStopping
	}
	owners.mu.Lock()
	defer owners.mu.Unlock()
	remaining := Remaining() // under the lock (TakeAs)
	keepInits := version != 0 && slices.Contains(next, kindSandboxInit) && startThreadFree()
	setInitsStay(!keepInits)
	defer setInitsStay(false)
	h := &Handoff{Version: version, Kinds: takes()}
	add := func(procs []Process) error {
		if err := allStored(procs); err != nil {
			if mayDecline {
				return err
			}
			logging.Warn("A running command is handed over without the output it printed", "error", err)
		}
		h.Processes = append(h.Processes, procs...)
		return nil
	}
	for _, kind := range kinds {
		o := owners.byKind[kind]
		if o == nil {
			continue
		}
		procs, takeBack := o.HandOff(slices.Contains(next, kind))
		if takeBack != nil {
			defer takeBack() // reached only when there was no exec
		}
		// Before the next owner ends what cannot cross.
		if err := add(procs); err != nil {
			return err
		}
	}
	if err := add(untaken(remaining, h.Processes)); err != nil {
		return err
	}
	logging.Info("Replacing the daemon's image", "path", path, "processes_handed_over", len(h.Processes), "credentials_none_cross", keepInits)
	if version == 0 {
		return execPlain(path, argv, env)
	}
	if keepInits {
		err := execKeepingInits(path, argv, env, h)
		if !errors.Is(err, errStartThreadBusy) {
			return err
		}
		logging.Warn("A command start is stuck: the credentials-none commands handed over end with this image")
	}
	return Exec(path, argv, env, h)
}

// allStored is ErrNotHandedOver when the output of one of procs is in memory
// only.
func allStored(procs []Process) error {
	for _, p := range procs {
		if len(p.unstored) > 0 {
			return fmt.Errorf("%w: the output of %s %s: %w", ErrNotHandedOver, p.Kind, p.ID, p.unstoredErr)
		}
	}
	return nil
}

// untaken is remaining, read before the owners were asked, without what one
// took meanwhile: handed is what they hand over, and what one ended has its
// files closed, which would fail the exec for all of them.
func untaken(remaining, handed []Process) []Process {
	return slices.DeleteFunc(remaining, func(p Process) bool {
		for _, f := range p.Files {
			if _, err := rawFD(f); err != nil {
				return true
			}
		}
		return slices.ContainsFunc(handed, func(o Process) bool { return o.Kind == p.Kind && o.ID == p.ID })
	})
}
