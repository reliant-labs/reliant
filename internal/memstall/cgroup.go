// Copyright (c) 2026 Reliant Labs
package memstall

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/cgroupmem"
)

// cgroupFS is where cgroup v2 is mounted.
const cgroupFS = "/sys/fs/cgroup"

// sample is one reading of a command's cgroup.
type sample struct {
	at time.Time
	// high is memory.high and current memory.current, in bytes.
	high, current uint64
	// hits counts the times the cgroup went over memory.high.
	hits uint64
	// full is how long every task has waited for memory at once; user and
	// kernel are the CPU time spent in the command's code and in the kernel.
	full, user, kernel time.Duration
}

// readSample reads dir's cgroup; ok is false when it has no memory limit of
// its own, or any of it cannot be read.
func readSample(dir string, now time.Time) (sample, bool) {
	s := sample{at: now}
	var ok [6]bool
	s.high, ok[0] = readUint(filepath.Join(dir, "memory.high")) // "max" is no number
	s.current, ok[1] = readUint(filepath.Join(dir, "memory.current"))
	s.hits, ok[2] = readKey(filepath.Join(dir, "memory.events"), "high ")
	var us uint64
	us, ok[3] = readKey(filepath.Join(dir, "memory.pressure"), "full ", "total=")
	s.full = time.Duration(us) * time.Microsecond
	us, ok[4] = readKey(filepath.Join(dir, "cpu.stat"), "user_usec ")
	s.user = time.Duration(us) * time.Microsecond
	us, ok[5] = readKey(filepath.Join(dir, "cpu.stat"), "system_usec ")
	s.kernel = time.Duration(us) * time.Microsecond
	return s, ok == [6]bool{true, true, true, true, true, true} && s.high > 0
}

// add appends s and drops what is older than window needs. A limit that
// changed since starts over: what came before says nothing about the new one.
func (t *track) add(s sample, window time.Duration) {
	if n := len(t.samples); n > 0 && t.samples[n-1].high != s.high {
		t.samples = nil
	}
	t.samples = append(t.samples, s)
	for len(t.samples) > 2 && s.at.Sub(t.samples[1].at) >= window {
		t.samples = t.samples[1:]
	}
}

// stall is what a command did over the last window.
type stall struct {
	over time.Duration
	// full is the share of over in which every task waited for memory.
	full         float64
	user, kernel time.Duration
	high         uint64
}

// stuck reports whether the command was stuck at its limit for all of window:
// StuckFull on average and still half of it since the last reading, while its
// memory was at the limit at each reading.
func (t *track) stuck(window time.Duration) (stall, bool) {
	n := len(t.samples)
	if n < 4 {
		return stall{}, false // a daemon that was itself frozen has read too little
	}
	first, prev, last := t.samples[0], t.samples[n-2], t.samples[n-1]
	st := stall{over: last.at.Sub(first.at), user: last.user - first.user, kernel: last.kernel - first.kernel, high: last.high}
	if st.over < window || last.hits <= first.hits {
		return stall{}, false
	}
	for _, s := range t.samples {
		if float64(s.current) < atLimit*float64(s.high) {
			return stall{}, false
		}
	}
	st.full = share(first, last)
	return st, st.full >= StuckFull && share(prev, last) >= StuckFull/2
}

// share is the part of the time between a and b that was stalled.
func share(a, b sample) float64 {
	d := b.at.Sub(a.at)
	if d <= 0 {
		return 0
	}
	return min(float64(b.full-a.full)/float64(d), 1)
}

// machineMemory is the memory the daemon can see and how much of it is
// available: the machine's, or in a container its limit where that is less.
func machineMemory() (total, available uint64, ok bool) {
	return memoryFrom("/proc/meminfo", cgroupFS, "/proc/self/cgroup")
}

func memoryFrom(meminfo, fsRoot, selfCgroup string) (total, available uint64, ok bool) {
	t, okT := readKey(meminfo, "MemTotal:")
	a, okA := readKey(meminfo, "MemAvailable:")
	if !okT || !okA {
		return 0, 0, false
	}
	total, available = t<<10, a<<10
	own := "/"
	data, _ := os.ReadFile(selfCgroup)
	for _, line := range strings.Split(string(data), "\n") {
		if p, found := strings.CutPrefix(line, "0::"); found {
			own = filepath.Clean("/" + p)
		}
	}
	for {
		if st, found := cgroupmem.NewReader(filepath.Join(fsRoot, own)).Stats(); found && st.LimitBytes > 0 {
			total = min(total, st.LimitBytes)
			available = min(available, st.LimitBytes-min(st.UnreclaimableBytes, st.LimitBytes))
		}
		if own == "/" {
			return total, available, true
		}
		own = filepath.Dir(own)
	}
}

// describePrograms names the programs in dir's cgroup that hold the most
// memory, the processes of one program together: "compile x6 (9.1 GiB)".
func describePrograms(dir string, n int) string {
	type program struct {
		name  string
		count int
		bytes uint64
	}
	byName := map[string]*program{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "cgroup.procs" {
			return nil // a child cgroup that went away meanwhile
		}
		data, _ := os.ReadFile(path)
		for _, pid := range strings.Fields(string(data)) {
			comm, err := os.ReadFile(filepath.Join("/proc", pid, "comm"))
			kb, ok := readKey(filepath.Join("/proc", pid, "status"), "RssAnon:")
			if err != nil || !ok {
				continue
			}
			name := strings.TrimSpace(string(comm))
			p := byName[name]
			if p == nil {
				p = &program{name: name}
				byName[name] = p
			}
			p.count++
			p.bytes += kb << 10
		}
		return nil
	})
	programs := make([]*program, 0, len(byName))
	for _, p := range byName {
		programs = append(programs, p)
	}
	sort.Slice(programs, func(i, j int) bool {
		if programs[i].bytes != programs[j].bytes {
			return programs[i].bytes > programs[j].bytes
		}
		return programs[i].name < programs[j].name
	})
	var parts []string
	for _, p := range programs[:min(n, len(programs))] {
		count := ""
		if p.count > 1 {
			count = fmt.Sprintf(" x%d", p.count)
		}
		parts = append(parts, fmt.Sprintf("%s%s (%s)", p.name, count, cgroupmem.FormatBytes(p.bytes)))
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, ", ")
}

func readUint(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return n, err == nil
}

// readKey is the number after keys, each found after the one before it, on
// the line of path that starts with the first.
func readKey(path string, keys ...string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, keys[0])
		for _, k := range keys[1:] {
			if ok {
				_, rest, ok = strings.Cut(rest, k)
			}
		}
		if f := strings.Fields(rest); ok && len(f) > 0 {
			n, err := strconv.ParseUint(f[0], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}
