// Copyright (c) 2026 Reliant Labs
package memstall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gib = uint64(1) << 30

// fakeCommand is a command whose cgroup is a plain directory.
type fakeCommand struct {
	dir           string
	high, current uint64
	hits          uint64
	// full, user and kernel are what each second adds to its counters, and
	// sum those, in seconds.
	full, user, kernel float64
	sum                struct{ full, user, kernel float64 }
	note               string // Stop's
}

// fakeMachine is a Watcher over fake commands, with a clock of its own.
type fakeMachine struct {
	t                *testing.T
	w                *Watcher
	now              time.Time
	total, available uint64
	unknown          bool
	raiseErr         error
	commands         []*fakeCommand
}

func newFake(t *testing.T, cfg Config, commands ...*fakeCommand) *fakeMachine {
	t.Helper()
	m := &fakeMachine{t: t, now: time.Unix(1e9, 0), total: 128 * gib, available: 64 * gib, commands: commands}
	cfg.Now = func() time.Time { return m.now }
	cfg.Memory = func() (uint64, uint64, bool) { return m.total, m.available, !m.unknown }
	cfg.Commands = func() []Command {
		var out []Command
		for _, c := range m.commands {
			out = append(out, Command{Dir: c.dir, ChatID: "chat", Line: "task merge-gate", Stop: func(note string) { c.note = note }})
		}
		return out
	}
	cfg.Raise = func(dir string, from, to uint64) error {
		if m.raiseErr != nil {
			return m.raiseErr
		}
		for _, c := range m.commands {
			if c.dir == dir {
				if c.high != from {
					t.Errorf("raised %d from %d", c.high, from)
				}
				c.high = to
			}
		}
		return nil
	}
	m.w = New(cfg)
	return m
}

// atItsLimit is a command stuck at high the way measured Go compiles are:
// everything waits for memory a third of the time, and the CPU it does use is
// the kernel's.
func atItsLimit(t *testing.T, high uint64) *fakeCommand {
	return &fakeCommand{dir: t.TempDir(), high: high, current: high, full: 0.33, user: 0.02, kernel: 0.4}
}

func (c *fakeCommand) write(t *testing.T) {
	t.Helper()
	us := func(seconds float64) uint64 { return uint64(seconds * 1e6) }
	for name, content := range map[string]string{
		"memory.high":     fmt.Sprint(c.high),
		"memory.current":  fmt.Sprint(c.current),
		"memory.events":   fmt.Sprintf("low 0\nhigh %d\nmax 0", c.hits),
		"memory.pressure": fmt.Sprintf("some avg10=0.00 avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=%d", us(2*c.sum.full), us(c.sum.full)),
		"cpu.stat":        fmt.Sprintf("usage_usec %d\nuser_usec %d\nsystem_usec %d", us(c.sum.user+c.sum.kernel), us(c.sum.user), us(c.sum.kernel)),
	} {
		if err := os.WriteFile(filepath.Join(c.dir, name), []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// run lets d pass, checking every DefaultInterval.
func (m *fakeMachine) run(d time.Duration) {
	m.t.Helper()
	for ; d > 0; d -= DefaultInterval {
		for _, c := range m.commands {
			c.write(m.t)
			c.sum.full += c.full * DefaultInterval.Seconds()
			c.sum.user += c.user * DefaultInterval.Seconds()
			c.sum.kernel += c.kernel * DefaultInterval.Seconds()
			c.hits += 1000
		}
		m.w.Check()
		m.now = m.now.Add(DefaultInterval)
	}
}

// A stuck command's limit goes up by half once it was stuck for the whole
// window, and it is left alone when that got it going.
func TestAStuckCommandGetsMoreMemory(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	m := newFake(t, Config{}, c)
	m.run(DefaultWindow)
	if c.high != 12*gib {
		t.Fatalf("raised to %d GiB before the window was over", c.high/gib)
	}
	m.run(DefaultInterval)
	if c.high != 18*gib {
		t.Fatalf("memory.high is %d GiB after the window, want 18", c.high/gib)
	}
	c.current, c.full, c.user = 14*gib, 0, 5
	m.run(10 * DefaultWindow)
	if c.high != 18*gib || c.note != "" {
		t.Fatalf("a command that runs again was touched: %d GiB, %q", c.high/gib, c.note)
	}
}

// One that is still stuck is raised again, to three times its first limit,
// each time after a window of its own, and then stopped with an explanation.
func TestACommandStuckAfterTheLastRaiseIsStopped(t *testing.T) {
	c := atItsLimit(t, 8*gib)
	m := newFake(t, Config{}, c)
	m.available = 120 * gib
	for _, want := range []uint64{12, 18, 24} {
		m.run(DefaultWindow + DefaultInterval)
		if c.high != want*gib || c.note != "" {
			t.Fatalf("memory.high is %d GiB, note %q; want %d GiB and no stop", c.high/gib, c.note, want)
		}
		c.current = c.high
	}
	m.run(DefaultWindow + DefaultInterval)
	for _, want := range []string{"Reliant stopped this command", "memory limit of 24.0 GiB", "33% of the time", "already raised as far", "go test -p 2"} {
		if !strings.Contains(c.note, want) {
			t.Errorf("the stop note lacks %q: %q", want, c.note)
		}
	}
	c.note = ""
	m.run(2 * DefaultWindow)
	if c.note != "" {
		t.Error("the command was told to stop twice")
	}
}

// A raise that would leave less than a quarter of the machine's memory
// available is not made; the command is stopped, and told why.
func TestAStuckCommandIsStoppedWhenMemoryIsShort(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	m := newFake(t, Config{}, c)
	m.available = 32*gib + 6*gib - 1
	m.run(DefaultWindow + DefaultInterval)
	if c.high != 12*gib {
		t.Fatalf("raised to %d GiB with too little memory available", c.high/gib)
	}
	if !strings.Contains(c.note, "too little memory free to raise it (38.0 GiB of 128.0 GiB available)") {
		t.Fatalf("stop note: %q", c.note)
	}

	c = atItsLimit(t, 12*gib)
	m = newFake(t, Config{}, c)
	m.available = 32*gib + 6*gib
	m.run(DefaultWindow + DefaultInterval)
	if c.high != 18*gib || c.note != "" {
		t.Fatalf("with exactly enough available: %d GiB, note %q; want a raise", c.high/gib, c.note)
	}
}

// Two stuck commands are raised one check apart, and the second only when the
// machine has room for it beside what the first may still take.
func TestRaisesAreOneAtATimeAndCountWhatIsNotUsedYet(t *testing.T) {
	for _, tc := range []struct {
		name      string
		available uint64
		raised    bool
	}{
		{"room for both", 32*gib + 12*gib, true},
		{"room for one", 32*gib + 12*gib - 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := atItsLimit(t, 12*gib), atItsLimit(t, 12*gib)
			first.full = 0.4
			m := newFake(t, Config{}, first, second)
			m.available = tc.available
			m.run(DefaultWindow + DefaultInterval)
			if first.high != 18*gib || second.high != 12*gib || second.note != "" {
				t.Fatalf("after one check: %d and %d GiB, note %q; want only the longer stalled raised", first.high/gib, second.high/gib, second.note)
			}
			m.run(DefaultInterval)
			if (second.high == 18*gib) != tc.raised || (second.note == "") != tc.raised {
				t.Fatalf("after the next: %d GiB, note %q; want raised %v", second.high/gib, second.note, tc.raised)
			}
		})
	}
}

// What is not a command stuck at its own limit is left alone.
func TestOtherCommandsAreLeftAlone(t *testing.T) {
	for name, change := range map[string]func(*fakeCommand){
		"slow, rereading evicted files": func(c *fakeCommand) { c.full, c.user = 0.04, 0.1 },
		"stalled below its own limit":   func(c *fakeCommand) { c.current = c.high * 9 / 10 },
	} {
		t.Run(name, func(t *testing.T) {
			c := atItsLimit(t, 12*gib)
			change(c)
			m := newFake(t, Config{}, c)
			m.run(5 * DefaultWindow)
			if c.high != 12*gib || c.note != "" {
				t.Fatalf("touched: %d GiB, note %q", c.high/gib, c.note)
			}
		})
	}
}

// One that got through on its own is left alone, though it was stalled for
// enough of the window.
func TestACommandThatGotThroughIsLeftAlone(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	c.full = 0.6
	m := newFake(t, Config{}, c)
	m.run(DefaultWindow - DefaultInterval)
	c.full = 0
	m.run(5 * DefaultWindow)
	if c.high != 12*gib || c.note != "" {
		t.Fatalf("touched: %d GiB, note %q", c.high/gib, c.note)
	}
}

// A command whose own code still gets CPU time is raised like any other, but
// never stopped.
func TestACommandWhoseCodeStillRunsIsNotStopped(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	c.user, c.kernel = 0.2, 0.4
	m := newFake(t, Config{}, c)
	m.available = 0
	m.run(5 * DefaultWindow)
	if c.note != "" {
		t.Fatalf("stopped while its own code ran: %q", c.note)
	}
	m.available = 64 * gib
	m.run(DefaultInterval)
	if c.high != 18*gib {
		t.Fatalf("memory.high is %d GiB with room to raise it, want 18", c.high/gib)
	}
}

// A limit the machine's operator set is not raised.
func TestAnOperatorsLimitIsNotRaised(t *testing.T) {
	c := atItsLimit(t, 4*gib)
	m := newFake(t, Config{MaxRaise: 1}, c)
	m.run(DefaultWindow + DefaultInterval)
	if c.high != 4*gib || !strings.Contains(c.note, "this machine is set up not to raise it") {
		t.Fatalf("%d GiB, note %q; want 4 GiB and a stop", c.high/gib, c.note)
	}
}

// Nothing is raised when the machine's free memory is not known, and a raise
// that fails stops nothing: the next check tries again.
func TestUnknownMemoryAndAFailedRaise(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	m := newFake(t, Config{}, c)
	m.raiseErr = errors.New("read-only file system")
	m.run(2 * DefaultWindow)
	if c.high != 12*gib || c.note != "" {
		t.Fatalf("after failed raises: %d GiB, note %q", c.high/gib, c.note)
	}
	m.raiseErr, m.unknown = nil, true
	m.run(DefaultInterval)
	if c.high != 12*gib || !strings.Contains(c.note, "free memory is not known") {
		t.Fatalf("%d GiB, note %q; want a stop that says why", c.high/gib, c.note)
	}
}

// A command without a limit is not tracked, and one that ended is forgotten.
func TestOnlyLimitedRunningCommandsAreTracked(t *testing.T) {
	c := atItsLimit(t, 12*gib)
	m := newFake(t, Config{}, c)
	m.run(DefaultInterval)
	if len(m.w.tracked) != 1 {
		t.Fatalf("%d tracked, want 1", len(m.w.tracked))
	}
	if err := os.WriteFile(filepath.Join(c.dir, "memory.high"), []byte("max\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.w.Check()
	if len(m.w.tracked) != 0 {
		t.Fatalf("%d tracked without a limit, want none", len(m.w.tracked))
	}
}

// In a container the memory is its limit's, and what its files hold can be
// had back.
func TestMachineMemoryIsTheContainersWhereThatIsLess(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) string {
		t.Helper()
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	meminfo := write("meminfo", "MemTotal:       134217728 kB\nMemFree: 1 kB\nMemAvailable:   67108864 kB\n")
	self := write("self", "0::/daemon/self\n")
	if total, available, ok := memoryFrom(meminfo, filepath.Join(root, "none"), self); !ok || total != 128*gib || available != 64*gib {
		t.Fatalf("the machine's: %d, %d, %v", total/gib, available/gib, ok)
	}
	write("fs/daemon/memory.max", fmt.Sprint(16*gib))
	write("fs/daemon/memory.current", fmt.Sprint(14*gib))
	write("fs/daemon/memory.stat", fmt.Sprintf("anon %d\ninactive_file %d\n", 10*gib, 4*gib))
	total, available, ok := memoryFrom(meminfo, filepath.Join(root, "fs"), self)
	if !ok || total != 16*gib || available != 6*gib {
		t.Fatalf("the container's: %d, %d, %v; want 16 and 6 GiB", total/gib, available/gib, ok)
	}
	if _, _, ok := memoryFrom(filepath.Join(root, "missing"), root, self); ok {
		t.Fatal("known without /proc/meminfo")
	}
}
