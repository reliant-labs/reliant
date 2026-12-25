// Copyright (c) 2026 Reliant Labs

// Package memstall ends the state in which a command hangs at its own memory
// limit: it raises the limit while the machine has memory to spare, and stops
// the command, saying why, when it has not.
//
// Why. A heavy command's cgroup is bounded by memory.high (internal/heavyjob),
// past which the kernel reclaims and slows the command instead of killing it.
// That suits a command that runs a little over. One whose own memory needs
// more never gets out: nothing is left to reclaim, and every allocation waits.
// On 2026-12-24 a merge gate on ovh-build-1 stood at its 12 GiB for 57 minutes,
// with 67 GiB of the machine available, until a person ended it.
//
// What stuck means. Measured with real Go compiles in one small cgroup: over
// two minutes a command stuck at its limit has every task waiting for memory
// 31-35% of the time, one that gets through 0.1% at most and one that only
// rereads evicted files 2-4%, although all of them hit memory.high many times.
// The merge gate's own share was not recorded; the whole machine's was 12%,
// which its share is not below, as tasks of others count against the machine's.
// Hence StuckFull. So the verdict is the cgroup's memory pressure
// ("full") over Window, at its own limit. CPU use is no sign of progress: the
// stuck compiles used one to two CPUs, nearly all of it in the kernel,
// reclaiming. A stop therefore also asks that the kernel's time was at least
// StopKernelRatio times the command's own.
//
// One command is acted on per check, so the next decision sees what the last
// one changed. A raise must leave Reserve of the machine's memory available,
// with what earlier raises allow and their commands do not use yet counted as
// used.
//
//forge:exclude-contract: one concrete policy over the cgroups of the daemon's own commands; its only consumer is the daemon runtime, and tests drive it through Config
package memstall

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/proctree"
)

const (
	// DefaultInterval is how often the commands are read, and DefaultWindow
	// how long one must have been stuck.
	DefaultInterval = 10 * time.Second
	DefaultWindow   = 2 * time.Minute
	// StuckFull is the share of Window in which every task of the command
	// waited for memory at once.
	StuckFull = 0.10
	// atLimit is how close to memory.high the cgroup's memory must be for
	// the limit to be what it waits on.
	atLimit = 0.95
	// StopKernelRatio is how many times the command's own CPU time the
	// kernel's must be before the command is stopped.
	StopKernelRatio = 4
	// Reserve is the share of the machine's memory a raise leaves available.
	Reserve = 0.25
	// DefaultMaxRaise bounds the raises together, as a multiple of the
	// limit the command started with.
	DefaultMaxRaise = 3
	// topProcesses is how many programs a stop names.
	topProcesses = 5
)

// Command is one running command with a cgroup of its own.
type Command struct {
	// Dir is its cgroup directory.
	Dir string
	// ChatID and Line are whose it is and its command line, for the log.
	ChatID, Line string
	// Stop ends the command and puts note in its output.
	Stop func(note string)
}

// Config is a Watcher's. Zero fields take the defaults.
type Config struct {
	Interval, Window time.Duration
	// MaxRaise is DefaultMaxRaise; 1 never raises (a limit the machine's
	// operator set).
	MaxRaise float64
	// Commands lists the commands; nil is the daemon's own (proctree.Live).
	Commands func() []Command
	// Memory is the machine's memory and what of it is available, in bytes;
	// nil reads it. ok is false when it is not known: nothing is raised.
	Memory func() (total, available uint64, ok bool)
	// Raise sets a cgroup's memory.high; nil is heavyjob.RaiseMemoryHigh.
	Raise func(dir string, from, to uint64) error
	Now   func() time.Time
}

// Watcher watches the commands. Check is not safe for concurrent use.
type Watcher struct {
	cfg     Config
	tracked map[string]*track
}

// track is what the Watcher remembers of one command.
type track struct {
	// samples are the readings since the limit last changed, oldest first,
	// back to the newest one that is Window old.
	samples []sample
	// base is the limit the command was first seen with, and raised whether
	// the Watcher has raised it.
	base   uint64
	raised bool
	// stopped is set once the command was told to stop.
	stopped bool
}

// New returns a Watcher; Run starts it.
func New(cfg Config) *Watcher {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultWindow
	}
	if cfg.MaxRaise <= 0 {
		cfg.MaxRaise = DefaultMaxRaise
	}
	if cfg.Commands == nil {
		cfg.Commands = liveCommands
	}
	if cfg.Memory == nil {
		cfg.Memory = machineMemory
	}
	if cfg.Raise == nil {
		cfg.Raise = heavyjob.RaiseMemoryHigh
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Watcher{cfg: cfg, tracked: map[string]*track{}}
}

// liveCommands is the daemon's running commands that have a cgroup.
func liveCommands() []Command {
	var out []Command
	for _, info := range proctree.Live() {
		if info.Cgroup != "" {
			out = append(out, Command{Dir: info.Cgroup, ChatID: info.Owner.ChatID, Line: info.Owner.Command, Stop: info.Stop})
		}
	}
	return out
}

// Run checks every Interval until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(w.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Check()
		}
	}
}

// stuck is a command that is stuck now, and its last Window.
type stuck struct {
	Command
	*track
	stall
}

// Check reads every command once and acts on at most one that is stuck.
func (w *Watcher) Check() {
	now := w.cfg.Now()
	seen := map[string]bool{}
	var found []stuck
	// unused is what raises allow and their commands do not use yet.
	var unused uint64
	for _, c := range w.cfg.Commands() {
		s, ok := readSample(c.Dir, now)
		if !ok {
			continue // no limit, or already gone
		}
		seen[c.Dir] = true
		t := w.tracked[c.Dir]
		if t == nil {
			t = &track{base: s.high}
			w.tracked[c.Dir] = t
		}
		if t.stopped {
			continue
		}
		if t.raised && s.high > max(s.current, t.base) {
			unused += s.high - max(s.current, t.base)
		}
		t.add(s, w.cfg.Window)
		if st, ok := t.stuck(w.cfg.Window); ok {
			found = append(found, stuck{Command: c, track: t, stall: st})
		}
	}
	for dir := range w.tracked {
		if !seen[dir] {
			delete(w.tracked, dir)
		}
	}
	// The longest stalled first; by name on a tie, not by map order.
	sort.Slice(found, func(i, j int) bool {
		if found[i].full != found[j].full {
			return found[i].full > found[j].full
		}
		return found[i].Dir < found[j].Dir
	})
	for _, s := range found {
		if w.act(s, unused) {
			return
		}
	}
}

// act raises s's limit or stops s; false when it did neither.
func (w *Watcher) act(s stuck, unused uint64) bool {
	total, available, known := w.cfg.Memory()
	next := min(s.high+s.high/2, uint64(float64(s.base)*w.cfg.MaxRaise))
	attrs := []any{
		"chat_id", s.ChatID, "command", shorten(s.Line), "cgroup", s.Dir,
		"memory_high", cgroupmem.FormatBytes(s.high), "stalled_percent", int(100 * s.full),
		"memory_available", cgroupmem.FormatBytes(available),
	}
	why := "the machine's free memory is not known"
	switch {
	case next <= s.high && s.raised:
		why = "its limit was already raised as far as one command's may be"
	case next <= s.high:
		why = "this machine is set up not to raise it"
	case known:
		if after := float64(total) * Reserve; float64(available) >= after+float64(unused)+float64(next-s.high) {
			if err := w.cfg.Raise(s.Dir, s.high, next); err != nil {
				logging.Warn("memstall: cannot raise a stuck command's memory limit", append(attrs, "error", err)...)
				return false
			}
			s.raised, s.samples = true, nil
			logging.Warn("memstall: a command was stuck at its memory limit; raised the limit",
				append(attrs, "new_memory_high", cgroupmem.FormatBytes(next))...)
			return true
		}
		why = fmt.Sprintf("the machine has too little memory free to raise it (%s of %s available)",
			cgroupmem.FormatBytes(available), cgroupmem.FormatBytes(total))
	}
	if s.kernel < StopKernelRatio*s.user {
		return false // slow, but its own code still runs
	}
	s.stopped = true
	programs := describePrograms(s.Dir, topProcesses)
	logging.Warn("memstall: stopped a command stuck at its memory limit", append(attrs, "reason", why, "programs", programs)...)
	s.Stop(stopNote(s, why, programs))
	return true
}

// stopNote is what the stopped command's output says.
func stopNote(s stuck, why, programs string) string {
	return fmt.Sprintf("[reliant] Reliant stopped this command: it was stuck at its memory limit of %s. "+
		"For the last %s its processes all waited for memory %.0f%% of the time and got almost nothing done, and %s. "+
		"Largest programs in it: %s. "+
		"Its work did not finish, and running it again unchanged will most likely end the same way. "+
		"Run its steps one after the other, or with less parallelism (for example `go test -p 2`, `GOMAXPROCS=4`).",
		cgroupmem.FormatBytes(s.high), s.over.Round(time.Second), 100*s.full, why, programs)
}

// shorten bounds a command line for the log.
func shorten(line string) string {
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return line
}
