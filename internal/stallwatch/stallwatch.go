// Copyright (c) 2026 Reliant Labs

// Package stallwatch notices when the daemon itself stopped running, and when
// the machine under it is thrashing, and says which.
//
// Why. On 2026-12-15 ovh-build-1 ran out of memory and thrashed for minutes
// at a time. The daemon froze with everything else: no log line for 230s, no
// heartbeat, no reply to its gateway, whose sweeper reaped the silent stream.
// Every chat on the machine read it as disconnected, and nothing anywhere said
// why: the daemon's log had a gap, its record said "disconnected", and the
// gateway said the stream had gone quiet. The cause was in sar, on the box.
//
// What.
//
//   - A clock that ticks every Interval and measures how late each tick is.
//     A process that was not scheduled for a while — frozen by reclaim, a
//     paused VM, a stopped container, a laptop that slept — wakes to a tick
//     that is that late: a Stall. Its cause comes from the kernel's pressure
//     stall information (PSI, avg60) read on waking: memory, IO or CPU, or
//     unknown where there is no PSI (macOS, Windows) or none was high.
//   - The machine's memory PSI "full" share — how much of the last minute
//     every runnable task on it waited for memory at once — on every tick.
//     Past ThrashOn, until it falls below ThrashOff, the machine reports
//     DEGRADED on its heartbeat, so the app shows why it is slow, when it is
//     short of memory itself (CodeMemoryThrashing) or its commands together
//     are at the limit they share (CodeCommandsMemoryLimit). A single command
//     stuck at a limit of its own moves the same number with most of the
//     memory free (ovh-build-1, 2026-12-24: 57% available): that is no news
//     about the machine, and internal/memstall deals with the command.
//
// The daemon logs each stall, records the last one where `reliant daemon
// status` shows it, and names a recent one in the disconnect it caused.
//
//forge:exclude-contract: one concrete policy over this process's own clock and this machine's pressure; its only consumer is the daemon heartbeat, and tests drive it through Config.Read and Config.Now
package stallwatch

import (
	"context"
	"fmt"
	"sync"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cgroupmem"
)

// The MachineHealth codes: a machine short of memory that is thrashing, and
// one with memory to spare whose commands are at the limit they share.
const (
	CodeMemoryThrashing     = "memory_thrashing"
	CodeCommandsMemoryLimit = "commands_memory_limit"
)

const (
	// DefaultInterval is how often the clock ticks.
	DefaultInterval = time.Second
	// DefaultThreshold is how late a tick must be to count as a stall: far
	// past any GC pause or scheduler hiccup, well inside what a person sees
	// (a reaped stream takes 90s of silence).
	DefaultThreshold = 5 * time.Second
	// ThrashOn and ThrashOff bound the memory "full" avg60, in percent, at
	// which the machine turns degraded and back. A fifth of a minute with
	// every task waiting on memory is a machine running many times slower
	// than it should; ovh-build-1 ran at 70-86%.
	ThrashOn  = 20.0
	ThrashOff = 5.0
	// shortOn and shortOff bound the share of the memory still available at
	// which it counts as short, and no longer. ovh-build-1 had 3% at its one
	// real shortage in the nine days to 2026-12-24, and 43% or more at every
	// other time it stalled on memory.
	shortOn  = 0.10
	shortOff = 0.15
)

// Memory is an amount of memory and what of it is available, in bytes; the
// zero value is unknown.
type Memory struct{ Total, Available uint64 }

// short reports whether m is nearly used up; was is the verdict before.
func (m Memory) short(was bool) bool {
	limit := shortOn
	if was {
		limit = shortOff
	}
	return m.Total > 0 && float64(m.Available) < limit*float64(m.Total)
}

func (m Memory) String() string {
	return fmt.Sprintf("%s of %s", cgroupmem.FormatBytes(m.Available), cgroupmem.FormatBytes(m.Total))
}

// Pressure is the machine's PSI avg60, in percent; ok is false where the
// machine has none.
type Pressure struct {
	MemorySome, MemoryFull float64
	IOSome, IOFull         float64
	CPUSome                float64
	OK                     bool
	// Machine is the machine's memory, and Commands the limit its commands
	// share (internal/proctree). Read only while MemoryFull is at ThrashOff
	// or more.
	Machine, Commands Memory
}

// Cause names what a stall waited on, from p.
func (p Pressure) Cause() string {
	switch {
	case !p.OK:
		return "unknown"
	case p.MemoryFull >= ThrashOff || p.MemorySome >= 2*ThrashOn:
		return "memory"
	case p.IOFull >= ThrashOff || p.IOSome >= 2*ThrashOn:
		return "io"
	case p.CPUSome >= 2*ThrashOn:
		return "cpu"
	default:
		return "unknown"
	}
}

// Stall is one stretch the daemon did not run.
type Stall struct {
	// At is when it began (the last on-time tick).
	At time.Time
	// Duration is how long the daemon did not run.
	Duration time.Duration
	// Pressure is the machine's pressure read on waking.
	Pressure Pressure
	// N is this stall's number since the Watcher started: 1 for the first.
	N int
}

// Cause is Pressure.Cause.
func (s Stall) Cause() string { return s.Pressure.Cause() }

// Explain says what happened in words for a person reading a status line or a
// disconnect reason.
func (s Stall) Explain() string {
	d := s.Duration.Round(time.Second)
	switch s.Cause() {
	case "memory":
		if s.Pressure.Machine.short(false) {
			return fmt.Sprintf("the daemon was frozen for %s by a machine out of memory (every task on it waited for memory %.0f%% of the last minute, %s available)", d, s.Pressure.MemoryFull, s.Pressure.Machine)
		}
		return fmt.Sprintf("the daemon was frozen for %s while tasks on the machine waited for memory (every one of them %.0f%% of the last minute)", d, s.Pressure.MemoryFull)
	case "io":
		return fmt.Sprintf("the daemon was frozen for %s by a machine whose disk could not keep up (tasks waited on IO %.0f%% of the last minute)", d, max(s.Pressure.IOFull, s.Pressure.IOSome))
	case "cpu":
		return fmt.Sprintf("the daemon was frozen for %s by a machine short of CPU (tasks waited for a CPU %.0f%% of the last minute)", d, s.Pressure.CPUSome)
	default:
		return fmt.Sprintf("the daemon did not run for %s (the machine was paused, asleep or overloaded)", d)
	}
}

// Config is a Watcher's. Zero fields take the defaults.
type Config struct {
	Interval  time.Duration
	Threshold time.Duration
	// Read reads the machine's pressure; nil reads none.
	Read func() Pressure
	// OnStall hears each stall, after the Watcher has recorded it.
	OnStall func(Stall)
	// OnHealth hears each change of Health.
	OnHealth func()
	Now      func() time.Time
}

// Watcher is the clock and the thrash verdict. Its methods are safe for
// concurrent use and nil-safe.
type Watcher struct {
	cfg Config

	mu        sync.Mutex
	last      *Stall
	count     int
	pressure  Pressure
	thrashing bool
	// code is why the machine is degraded; "" when it is not.
	code string
}

// New returns a Watcher; Run starts it.
func New(cfg Config) *Watcher {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Threshold <= 0 {
		cfg.Threshold = DefaultThreshold
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Read == nil {
		cfg.Read = func() Pressure { return Pressure{} }
	}
	return &Watcher{cfg: cfg}
}

// Run ticks until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	if w == nil {
		return
	}
	ticker := time.NewTicker(w.cfg.Interval)
	defer ticker.Stop()
	prev := w.cfg.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := w.cfg.Now()
			w.tick(prev, now)
			prev = now
		}
	}
}

// tick records the tick at now after the one at prev.
func (w *Watcher) tick(prev, now time.Time) {
	p := w.cfg.Read()
	late := now.Sub(prev) - w.cfg.Interval
	var stall *Stall
	w.mu.Lock()
	w.pressure = p
	if late >= w.cfg.Threshold {
		w.count++
		stall = &Stall{At: prev, Duration: now.Sub(prev), Pressure: p, N: w.count}
		w.last = stall
	}
	was := w.code
	switch {
	case !p.OK:
		w.thrashing = false
	case p.MemoryFull >= ThrashOn:
		w.thrashing = true
	case p.MemoryFull < ThrashOff:
		w.thrashing = false
	}
	switch {
	case !w.thrashing:
		w.code = ""
	case p.Machine.short(was == CodeMemoryThrashing):
		w.code = CodeMemoryThrashing
	case p.Commands.short(was == CodeCommandsMemoryLimit):
		w.code = CodeCommandsMemoryLimit
	default:
		w.code = ""
	}
	changed := was != w.code
	w.mu.Unlock()
	if stall != nil && w.cfg.OnStall != nil {
		w.cfg.OnStall(*stall)
	}
	if changed && w.cfg.OnHealth != nil {
		w.cfg.OnHealth()
	}
}

// Last is the most recent stall and how many there have been.
func (w *Watcher) Last() (last Stall, count int, ok bool) {
	if w == nil {
		return Stall{}, 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last == nil {
		return Stall{}, w.count, false
	}
	return *w.last, w.count, true
}

// Recent is the last stall when it ended within window of now.
func (w *Watcher) Recent(now time.Time, window time.Duration) (Stall, bool) {
	s, _, ok := w.Last()
	if !ok || now.Sub(s.At.Add(s.Duration)) > window {
		return Stall{}, false
	}
	return s, true
}

// Health is the machine's memory verdict for the heartbeat: nil where there
// is no PSI, which the gateway reads as healthy.
func (w *Watcher) Health() *reliantv1.MachineHealth {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.pressure.OK {
		return nil
	}
	h := &reliantv1.MachineHealth{State: reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_DEGRADED, Code: w.code}
	switch w.code {
	case CodeMemoryThrashing:
		h.Reason = fmt.Sprintf("This machine is out of memory: %s is available, and for %.0f%% of the last minute every task on it waited for memory. "+
			"Commands run many times slower than usual, and the machine's connection can drop until it recovers. "+
			"Stop builds, test runs or servers that are not needed, or give the machine more memory.", w.pressure.Machine, w.pressure.MemoryFull)
	case CodeCommandsMemoryLimit:
		h.Reason = fmt.Sprintf("The commands running on this machine have together nearly used up the %s of memory Reliant lets them share, "+
			"and for %.0f%% of the last minute every task on the machine waited for memory. "+
			"They run many times slower than usual; the machine itself still has memory. "+
			"Stop builds, test runs or servers that are not needed, or run fewer at once.", cgroupmem.FormatBytes(w.pressure.Commands.Total), w.pressure.MemoryFull)
	default:
		return &reliantv1.MachineHealth{State: reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_OK}
	}
	return h
}

// MergeHealth is the heartbeat's verdict from several checks: the first
// degraded one, else the first that reported at all, else nil.
func MergeHealth(checks ...*reliantv1.MachineHealth) *reliantv1.MachineHealth {
	var reported *reliantv1.MachineHealth
	for _, h := range checks {
		if h == nil {
			continue
		}
		if h.GetState() == reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_DEGRADED {
			return h
		}
		if reported == nil {
			reported = h
		}
	}
	return reported
}
