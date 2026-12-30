// Copyright (c) 2026 Reliant Labs

package hotswap

import "sync"

// inherited is the handoff this image was started with, until its owners take
// their parts.
var inherited struct {
	mu      sync.Mutex
	handoff *Handoff
	// version and kinds say what the previous image can take back; 0 and
	// none when it left no handoff this image reads.
	version int
	kinds   []string
}

// Receive restores the handoff of the previous image, if there is one, and
// keeps it for Take. main calls it before anything can start a process. An
// error is a handoff this image cannot read: nothing is taken over, and the
// background journal says what was lost. It also takes over the sandbox inits,
// and ends those that were handed over by nobody.
func Receive() error {
	h, err := Restore()
	if h == nil {
		return err
	}
	StopSignals()
	inherited.mu.Lock()
	defer inherited.mu.Unlock()
	inherited.handoff, inherited.version, inherited.kinds = h, h.Version, h.Kinds
	adoptInits(h)
	return nil
}

func received() (version int, takes []string) {
	inherited.mu.Lock()
	defer inherited.mu.Unlock()
	return inherited.version, inherited.kinds
}

// Swapped reports whether the previous image of this very process handed over
// to this one, as opposed to this being a new process.
func Swapped() bool {
	version, _ := received()
	return version != 0
}

// Take returns the inherited processes of kind and forgets them: they are the
// caller's now.
func Take(kind string) []Process {
	inherited.mu.Lock()
	defer inherited.mu.Unlock()
	h := inherited.handoff
	if h == nil {
		return nil
	}
	var taken, rest []Process
	for _, p := range h.Processes {
		if p.Kind == kind {
			taken = append(taken, p)
		} else {
			rest = append(rest, p)
		}
	}
	h.Processes = rest
	return taken
}

// Return puts processes back for their owner to Take again: the exec they were
// handed off for failed, and the owner starts over in this image.
func Return(procs []Process) {
	inherited.mu.Lock()
	defer inherited.mu.Unlock()
	if inherited.handoff == nil {
		inherited.handoff = &Handoff{}
	}
	inherited.handoff.Processes = append(inherited.handoff.Processes, procs...)
}

// Remaining returns what nobody has taken, which a further handoff must
// include: an image that is reverted before it got as far as adopting anything
// passes it all on.
func Remaining() []Process {
	inherited.mu.Lock()
	defer inherited.mu.Unlock()
	if inherited.handoff == nil {
		return nil
	}
	return append([]Process(nil), inherited.handoff.Processes...)
}
