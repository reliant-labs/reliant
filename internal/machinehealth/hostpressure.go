// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// HostPressure reads how much the whole machine's work waits: the kernel's
// pressure stall information and how busy the busiest disk is. resmetrics
// reads pressure only for the daemon's own cgroup, which sees nothing of
// docker or of another user's processes: on 2026-12-26 a machine whose disk
// stalled docker for minutes reported a cgroup IO pressure under 0.1.
//
// It keeps the previous disk counters, so one HostPressure serves every
// gateway stream of a daemon. Safe for concurrent use, and nil-safe.
type HostPressure struct {
	procRoot, sysRoot string
	now               func() time.Time

	mu sync.Mutex
	// at is when disks was read; busy and requestMs are what was measured
	// then against the reading before it.
	at              time.Time
	disks           map[string]diskCounters
	busy, requestMs *float64
}

// diskCounters are a disk's totals since boot: requests finished, the
// milliseconds they took, and the milliseconds with one in flight.
type diskCounters struct{ requests, requestMs, busyMs uint64 }

// diskMinInterval is the shortest span disk use is measured over: a heartbeat
// sent early reuses the last figures.
const diskMinInterval = 5 * time.Second

// NewHostPressure reads under procRoot ("/proc") and sysRoot ("/sys").
func NewHostPressure(procRoot, sysRoot string) *HostPressure {
	return &HostPressure{procRoot: procRoot, sysRoot: sysRoot, now: time.Now}
}

// AddTo fills st's pressure, disk_busy_ratio and disk_request_ms. A field
// without a reading stays unset.
func (h *HostPressure) AddTo(st *reliantv1.MachineStats) {
	if h == nil || st == nil {
		return
	}
	read := func(resource string) (some, full *float64) {
		s, f, ok := Pressure(h.procRoot, resource)
		if !ok {
			return nil, nil
		}
		some = ratio(s / 100)
		if f >= 0 {
			full = ratio(f / 100)
		}
		return some, full
	}
	st.CpuSomeAvg60, _ = read("cpu")
	st.MemorySomeAvg60, st.MemoryFullAvg60 = read("memory")
	st.IoSomeAvg60, st.IoFullAvg60 = read("io")
	st.DiskBusyRatio, st.DiskRequestMs = h.diskUse()
}

// diskUse is, since the previous reading, the busiest disk's share of time
// with IO in flight and the longest mean request time of any disk; nil on the
// first reading.
func (h *HostPressure) diskUse() (busy, requestMs *float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	elapsed := now.Sub(h.at)
	if !h.at.IsZero() && elapsed >= 0 && elapsed < diskMinInterval {
		return h.busy, h.requestMs
	}
	cur := h.readDisks()
	h.busy, h.requestMs = nil, nil
	if !h.at.IsZero() && elapsed > 0 {
		for name, c := range cur {
			prev, ok := h.disks[name]
			if !ok || c.busyMs < prev.busyMs || c.requests < prev.requests || c.requestMs < prev.requestMs {
				continue
			}
			// The counter ticks in milliseconds and can run a little ahead of
			// the clock.
			v := min(float64(c.busyMs-prev.busyMs)/float64(elapsed.Milliseconds()), 1)
			if h.busy == nil || v > *h.busy {
				h.busy = ptr(v)
			}
			if n := c.requests - prev.requests; n > 0 {
				ms := float64(c.requestMs-prev.requestMs) / float64(n)
				if h.requestMs == nil || ms > *h.requestMs {
					h.requestMs = ptr(ms)
				}
			}
		}
	}
	h.at, h.disks = now, cur
	return h.busy, h.requestMs
}

// readDisks is each whole disk's counters (/proc/diskstats: reads, their
// milliseconds, writes, theirs, and the milliseconds with IO in flight), by
// name: no partition, and no loop, ram or optical device.
func (h *HostPressure) readDisks() map[string]diskCounters {
	data, err := os.ReadFile(filepath.Join(h.procRoot, "diskstats"))
	if err != nil {
		return nil
	}
	out := map[string]diskCounters{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 13 {
			continue
		}
		name := f[2]
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "sr") {
			continue
		}
		// A whole disk has a directory of its own; a partition is inside its
		// disk's. The kernel writes a name's "/" as "!".
		if _, err := os.Stat(filepath.Join(h.sysRoot, "block", strings.ReplaceAll(name, "/", "!"))); err != nil {
			continue
		}
		var v [5]uint64
		ok := true
		for i, field := range []int{3, 6, 7, 10, 12} {
			if v[i], err = strconv.ParseUint(f[field], 10, 64); err != nil {
				ok = false
				break
			}
		}
		if ok {
			out[name] = diskCounters{requests: v[0] + v[2], requestMs: v[1] + v[3], busyMs: v[4]}
		}
	}
	return out
}
