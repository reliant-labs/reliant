// File: profiles_pressure.go — a heap and a goroutine profile captured the
// moment a process nears its memory limit.
//
// The periodic heap snapshot is every two hours (DefaultHeapInterval), so it
// misses most of the spikes that end in an OOM kill. While the profiler runs, a
// monitor reads the process's memory against its limit every
// pressureCheckEvery and, when use crosses MemoryPressure (80% by default) of
// the limit, captures the heap snapshot (when heap or alloc is selected) and
// the goroutine profile (when goroutine is selected) at once and delivers them
// marked with three profile-level attributes:
//
//	forge.profile.trigger      = "memory_pressure"
//	forge.memory.usage_bytes   = "<decimal bytes in use when it fired>"
//	forge.memory.limit_bytes   = "<decimal limit it was compared against>"
//
// A periodic capture carries none of them (read: trigger "interval").
//
// The limit is the cgroup's memory.max (v2; "max" is none), against the
// cgroup's working set (memory.current minus inactive_file, what the kubelet
// and the OOM killer watch), and GOMEMLIMIT, against the memory the Go runtime
// has mapped and not released. When both are set the one the process is
// nearer, as a share of its limit, is compared: usually the smaller limit,
// but a process whose non-Go memory (cgo, mapped files) fills the cgroup is
// still caught. No limit known at start: the monitor does not run.
//
// Rate limit, deterministic (pressureGate): one capture per crossing; within
// the same episode, another only once use has risen a further pressureStep of
// the limit above the last capture (80% → 90% → 100%); the episode ends when
// use falls below the threshold minus pressureHysteresis (capped at half the
// threshold so every positive threshold can reset); captures are at
// least pressureMinGap apart and at most pressurePerHour an hour.
//
// It must never hurt the application, like the cycle loop: its own goroutine,
// a recovered panic, a collector probe before any capture, nothing on the
// request path, and the periodic heap cadence is left alone. A heap snapshot
// is the runtime's live heap as of the last completed GC; no GC is forced.

package observe

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	rtmetrics "runtime/metrics"
	"strconv"
	"time"

	"github.com/reliant-labs/forge/pkg/resmetrics"
)

// The memory-pressure profile attributes (see the file header).
const (
	profileTriggerAttribute   = "forge.profile.trigger"
	profileTriggerPressure    = "memory_pressure"
	memoryUsageBytesAttribute = "forge.memory.usage_bytes"
	memoryLimitBytesAttribute = "forge.memory.limit_bytes"
)

// The monitor's cadence and rate limit (see the file header).
const (
	pressureCheckEvery = 2 * time.Second
	pressureStep       = 0.10
	pressureHysteresis = 0.10
	pressureMinGap     = 30 * time.Second
	pressurePerHour    = 6
	// pressureEpsilon absorbs float rounding, so 0.8 + 0.1 reaches 0.9.
	pressureEpsilon = 1e-9
)

// memoryReading is one look at the process's memory against its limits. A
// limit of 0 is none.
type memoryReading struct {
	// cgroupUsage is the cgroup's working set; cgroupLimit its memory.max.
	cgroupUsage, cgroupLimit uint64
	// goUsage is the Go runtime's mapped bytes; goLimit is GOMEMLIMIT.
	goUsage, goLimit uint64
}

// pressure is the usage and limit of whichever limit the process is nearer,
// as a share of it; ok is false when no limit is known.
func (r memoryReading) pressure() (usage, limit uint64, ok bool) {
	best := -1.0
	for _, pair := range [][2]uint64{{r.cgroupUsage, r.cgroupLimit}, {r.goUsage, r.goLimit}} {
		if pair[1] == 0 {
			continue
		}
		if f := float64(pair[0]) / float64(pair[1]); f > best {
			best, usage, limit = f, pair[0], pair[1]
		}
	}
	return usage, limit, best >= 0
}

// hasLimit reports whether any limit is known.
func (r memoryReading) hasLimit() bool { return r.cgroupLimit > 0 || r.goLimit > 0 }

// newMemoryReader returns a function that reads the process's memory now.
// The cgroup is read only when it had a limit at start (a container's limit
// does not appear later); GOMEMLIMIT is read every time, since the process
// may set it itself.
func newMemoryReader(ctx context.Context) func() memoryReading {
	var cg *resmetrics.Sampler
	if s, err := resmetrics.Start(ctx, resmetrics.Options{
		Groups:   resmetrics.GroupHost,
		Scope:    resmetrics.ScopeCgroup,
		Interval: resmetrics.MinInterval,
		Volumes:  []resmetrics.Volume{},
	}); err == nil {
		if c := s.Latest().Cgroup; c != nil && c.MemoryMax != nil {
			cg = s
		}
	}
	return func() memoryReading {
		var r memoryReading
		if cg != nil {
			if c := cg.Latest().Cgroup; c != nil && c.MemoryMax != nil {
				if ws, ok := c.WorkingSet(); ok {
					r.cgroupUsage, r.cgroupLimit = ws, *c.MemoryMax
				}
			}
		}
		if l := debug.SetMemoryLimit(-1); l > 0 && l != math.MaxInt64 {
			r.goUsage, r.goLimit = goMappedBytesNow(), uint64(l)
		}
		return r
	}
}

var goMappedSamples = []string{"/memory/classes/total:bytes", "/memory/classes/heap/released:bytes"}

// goMappedBytesNow is the memory the Go runtime has mapped and not released,
// resmetrics' ProcessStats.GoMappedBytes read on its own.
func goMappedBytesNow() uint64 {
	samples := make([]rtmetrics.Sample, len(goMappedSamples))
	for i, name := range goMappedSamples {
		samples[i].Name = name
	}
	rtmetrics.Read(samples)
	var v [2]uint64
	for i, smp := range samples {
		if smp.Value.Kind() == rtmetrics.KindUint64 {
			v[i] = smp.Value.Uint64()
		}
	}
	if v[1] > v[0] {
		return 0
	}
	return v[0] - v[1]
}

// pressureGate decides when a memory-pressure capture fires. It holds no
// clock of its own: every decision is a function of the times and shares it
// is given, so its tests are exact.
type pressureGate struct {
	threshold float64

	// inEpisode is true from a capture until use falls below threshold -
	// min(pressureHysteresis, threshold/2); lastShare is the share captured last in it.
	inEpisode bool
	lastShare float64
	// lastAttempt is when the last capture was tried, delivered or not.
	lastAttempt time.Time
	// captured holds the delivered captures of the last hour.
	captured []time.Time
}

// due reports whether a capture fires now at share of the limit in use.
func (g *pressureGate) due(now time.Time, share float64) bool {
	if g.inEpisode && share < g.threshold-math.Min(pressureHysteresis, g.threshold/2) {
		g.inEpisode = false
	}
	if share < g.threshold-pressureEpsilon {
		return false
	}
	if g.inEpisode && share < g.lastShare+pressureStep-pressureEpsilon {
		return false
	}
	if !g.lastAttempt.IsZero() && now.Sub(g.lastAttempt) < pressureMinGap {
		return false
	}
	kept := g.captured[:0]
	for _, t := range g.captured {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	g.captured = kept
	return len(g.captured) < pressurePerHour
}

// attempted records a capture tried at now. A failed one (the collector is
// unreachable) spaces the next try by pressureMinGap but leaves the episode
// and the hourly budget alone, so the crossing is still captured once the
// collector answers.
func (g *pressureGate) attempted(now time.Time, share float64, delivered bool) {
	g.lastAttempt = now
	if !delivered {
		return
	}
	g.inEpisode, g.lastShare = true, share
	g.captured = append(g.captured, now)
}

// pressureWatch is the profiler's memory-pressure monitor.
type pressureWatch struct {
	read func() memoryReading
	gate pressureGate
}

// watchMemory checks the memory every pressureCheckEvery until ctx ends.
func (p *profiler) watchMemory(ctx context.Context) {
	for p.sleep(ctx, pressureCheckEvery) {
		if err := p.safePressureCheck(ctx); err != nil && ctx.Err() == nil {
			p.log.DebugContext(ctx, "memory-pressure profile capture failed", "error", err)
		}
	}
}

// safePressureCheck runs one check and turns a panic into an error.
func (p *profiler) safePressureCheck(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("memory-pressure check panicked: %v", r)
		}
	}()
	return p.pressureCheck(ctx)
}

// pressureCheck reads the memory once and, when the gate says so, captures.
func (p *profiler) pressureCheck(ctx context.Context) error {
	w := p.pressure
	usage, limit, ok := w.read().pressure()
	if !ok {
		return nil
	}
	share := float64(usage) / float64(limit)
	now := p.now()
	if !w.gate.due(now, share) {
		return nil
	}
	err := p.capturePressure(ctx, usage, limit)
	w.gate.attempted(now, share, err == nil)
	if err != nil {
		return err
	}
	p.log.InfoContext(ctx, "memory pressure: captured heap and goroutine profiles",
		"usage_bytes", usage, "limit_bytes", limit, "share", strconv.FormatFloat(share, 'f', 3, 64))
	return nil
}

// capturePressure captures the selected heap and goroutine profiles now and
// delivers them with the memory-pressure attributes. It leaves the periodic
// heap cadence (lastHeap) alone.
func (p *profiler) capturePressure(ctx context.Context, usage, limit uint64) error {
	pctx, cancel := context.WithTimeout(ctx, profilerProbeWait)
	err := p.probe(pctx)
	cancel()
	if err != nil {
		return err
	}
	attrs := []profileAttribute{
		{profileTriggerAttribute, profileTriggerPressure},
		{memoryUsageBytesAttribute, strconv.FormatUint(usage, 10)},
		{memoryLimitBytesAttribute, strconv.FormatUint(limit, 10)},
	}
	var caps []capture
	if p.settings.heapSnapshot() {
		c, err := lookupProfile("heap", p.settings.heapDrops())
		if err != nil {
			return err
		}
		caps = append(caps, c)
	}
	if p.settings.goroutine {
		c, err := lookupProfile("goroutine", nil)
		if err != nil {
			return err
		}
		caps = append(caps, c)
	}
	var errs []error
	for _, c := range caps {
		c.attrs = attrs
		if err := p.deliver(ctx, c); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
