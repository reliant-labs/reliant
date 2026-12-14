package hostslot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakePressure replaces the PSI reader and the cgroup priority probe for one
// test. Tests that use it do not run in parallel: both are package vars.
func fakePressure(t *testing.T, cpu func() float64, priority bool) {
	t.Helper()
	oldRead, oldPrio, oldSpacing := readCPUPressure, priorityWeight, pressureSpacing
	readCPUPressure = func() (float64, bool) { return cpu(), true }
	priorityWeight = func() (int, bool) {
		if priority {
			return 400, true
		}
		return 100, false
	}
	t.Cleanup(func() { readCPUPressure, priorityWeight, pressureSpacing = oldRead, oldPrio, oldSpacing })
}

func pressureOpts(t *testing.T, setting string) Options {
	t.Helper()
	opt := testOpts(t, 4)
	opt.Env = []string{CPUPressureEnv(Heavy) + "=" + setting}
	return opt
}

func TestParsePSISomeAvg10(t *testing.T) {
	got, ok := parsePSISomeAvg10("some avg10=21.05 avg60=32.51 avg300=37.21 total=153338964735\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
	if !ok || got != 21.05 {
		t.Errorf("= %v, %v; want 21.05", got, ok)
	}
	if _, ok := parsePSISomeAvg10("full avg10=3.00\n"); ok {
		t.Error("a file with no some line must be unknown")
	}
}

func TestPressureFor(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		env, file string
		want      float64
		wait      time.Duration
	}{
		{"", "", 0, 0},
		{"40", "", 40, DefaultPressureMaxWait},
		{"40%,10m", "", 40, 10 * time.Minute},
		{"off", "60", 0, 0}, // the process's override wins over the machine's file
		{"", "60,2m", 60, 2 * time.Minute},
		{"", "garbage", 0, 0},
		{"150", "", 0, 0},
		{"40,soon", "", 0, 0},
	} {
		opt := Options{Dir: filepath.Join(dir, tc.env+"_"+strings.ReplaceAll(tc.file, ",", "_"))}
		if tc.env != "" {
			opt.Env = []string{CPUPressureEnv(Heavy) + "=" + tc.env}
		}
		if tc.file != "" {
			if err := os.MkdirAll(filepath.Join(opt.Dir, Heavy), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(opt.Dir, Heavy, PressureFile), []byte(tc.file+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		p := PressureFor(Heavy, opt)
		if p.Threshold != tc.want || (p.On() && p.MaxWait != tc.wait) {
			t.Errorf("env %q file %q: %+v, want threshold %v wait %v", tc.env, tc.file, p, tc.want, tc.wait)
		}
		if p.Source == "" {
			t.Errorf("env %q file %q: no source", tc.env, tc.file)
		}
	}
}

func TestSetPressure_RoundTrips(t *testing.T) {
	opt := Options{Dir: t.TempDir()}
	if err := SetPressure(Heavy, opt, 45, 3*time.Minute); err != nil {
		t.Fatal(err)
	}
	if p := PressureFor(Heavy, opt); p.Threshold != 45 || p.MaxWait != 3*time.Minute {
		t.Errorf("after set: %+v", p)
	}
	if err := SetPressure(Heavy, opt, 0, 0); err != nil {
		t.Fatal(err)
	}
	if p := PressureFor(Heavy, opt); p.On() {
		t.Errorf("after off: %+v", p)
	}
	if err := SetPressure(Heavy, opt, 100, 0); err == nil {
		t.Error("100% accepted")
	}
}

// A bulk waiter holds while the pressure is high and takes a slot once it
// falls; it files no slot ticket meanwhile, and Status lists it as held.
func TestAcquire_BulkWaitsOnCPUPressure(t *testing.T) {
	var cpu atomic.Value
	cpu.Store(90.0)
	fakePressure(t, func() float64 { return cpu.Load().(float64) }, false)
	opt := pressureOpts(t, "40,1m")
	var out bytes.Buffer
	var mu sync.Mutex
	opt.Out = writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(p) })

	got := make(chan *Slot, 1)
	go func() { got <- acquire(t, opt) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rep, err := Status(Heavy, opt)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Held) == 1 {
			if len(rep.Waiting) != 0 || len(rep.Holders) != 0 {
				t.Fatalf("a waiter held for pressure must not queue for a slot: %+v", rep)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the bulk waiter never showed as held for pressure")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-got:
		t.Fatal("a bulk waiter took a slot at 90% CPU pressure, threshold 40%")
	case <-time.After(50 * time.Millisecond):
	}
	cpu.Store(10.0)
	s := <-got
	defer func() { _ = s.Release() }()
	if s.Index() < 0 || s.Waited() <= 0 {
		t.Errorf("slot %d after %s: want a slot and the wait counted", s.Index(), s.Waited())
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(out.String(), "CPU pressure 90%") || !strings.Contains(out.String(), "express lane") {
		t.Errorf("the waiting line does not say why or what to do instead:\n%s", out.String())
	}
}

// Express waiters, priority waiters (cgroup cpu.weight above 100) and a
// process that turned it off never wait on pressure.
func TestAcquire_PressureNeverHoldsExpressOrPriority(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lane     string
		priority bool
		setting  string
	}{
		{"express", LaneExpress, false, "40"},
		{"priority cgroup", LaneBulk, true, "40"},
		{"off in the environment", LaneBulk, false, "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePressure(t, func() float64 { return 99 }, tc.priority)
			opt := pressureOpts(t, tc.setting)
			opt.Lane = tc.lane
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s, err := Acquire(ctx, Heavy, opt)
			if err != nil {
				t.Fatalf("held at 99%% pressure: %v", err)
			}
			_ = s.Release()
		})
	}
}

// The wait is bounded: a machine that stays saturated delays a bulk job by
// the max wait, never starves it.
func TestAcquire_PressureWaitIsBounded(t *testing.T) {
	fakePressure(t, func() float64 { return 99 }, false)
	opt := pressureOpts(t, "40,30ms")
	s := acquire(t, opt)
	defer func() { _ = s.Release() }()
	if s.Waited() < 30*time.Millisecond {
		t.Errorf("waited %s, want at least the 30ms bound", s.Waited())
	}
}

// While warm (above half the threshold) the gate releases one bulk waiter
// per spacing machine-wide: a burst starts staggered. The bound asserted is
// half the spacing, so scheduling delay under load cannot fail it.
func TestAcquire_PressureReleasesABurstOneAtATime(t *testing.T) {
	fakePressure(t, func() float64 { return 30 }, false) // warm: above 40/2, below 40
	pressureSpacing = time.Second
	opt := pressureOpts(t, "40,1m")
	got := make(chan time.Time, 2)
	for i := 0; i < 2; i++ {
		go func() {
			s := acquire(t, opt)
			got <- time.Now()
			_ = s.Release()
		}()
	}
	a, b := <-got, <-got
	if gap := b.Sub(a); gap < pressureSpacing/2 {
		t.Errorf("2 bulk waiters released %s apart, want about %s", gap, pressureSpacing)
	}
}

// Turning the machine's setting off reaches a waiter already held: it is
// re-read on every poll, so the waiter takes a slot with the pressure still high.
func TestAcquire_PressureOffReleasesHeldWaiters(t *testing.T) {
	fakePressure(t, func() float64 { return 99 }, false)
	opt := testOpts(t, 4)
	if err := SetPressure(Heavy, opt, 40, time.Hour); err != nil {
		t.Fatal(err)
	}
	got := make(chan *Slot, 1)
	go func() { got <- acquire(t, opt) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rep, err := Status(Heavy, opt)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Held) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the bulk waiter never showed as held for pressure")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := SetPressure(Heavy, opt, 0, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		_ = s.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("a held waiter kept waiting after the machine's setting was turned off")
	}
}

func TestCgroupPriorityWeight(t *testing.T) {
	root := t.TempDir()
	mk := func(rel, weight string) {
		t.Helper()
		d := filepath.Join(root, rel)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if weight != "" {
			if err := os.WriteFile(filepath.Join(d, "cpu.weight"), []byte(weight+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("system.slice", "400")
	mk("system.slice/daemon.service", "100")
	mk("system.slice/daemon.service/commands", "100")
	mk("system.slice/daemon.service/commands/cmd-1", "100")
	mk("system.slice/daemon.service/commands/cmd-2", "500")
	mk("system.slice/daemon.service/pipeline", "800")
	mk("system.slice/daemon.service/pipeline/cmd-3", "100")
	mk("user.slice/shell", "100")
	// reliant's layout: the daemon weights a pipeline command's cmd-* cgroup,
	// and its heavy-slot wrapper splits it into children at the default 100.
	mk("system.slice/daemon.service/commands/cmd-7", "600")
	mk("system.slice/daemon.service/commands/cmd-7/heavy-123-caller", "100")
	mk("system.slice/daemon.service/commands/cmd-7/heavy-123-command", "100")
	mk("system.slice/daemon.service/commands/cmd-8", "100")
	mk("system.slice/daemon.service/commands/cmd-8/heavy-124-caller", "100")
	mk("user.slice/ci.scope", "300")
	mk("user.slice/ci.scope/job/heavy-125-command", "100")
	delegated := func(dir string) bool { return dir == filepath.Join(root, "system.slice/daemon.service") }
	self := func(rel string) string {
		p := filepath.Join(t.TempDir(), "cgroup")
		if err := os.WriteFile(p, []byte("0::/"+rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		rel       string
		delegated func(string) bool
		want      bool
	}{
		{"system.slice/daemon.service/commands/cmd-1", delegated, false}, // above the boundary does not count
		{"system.slice/daemon.service/commands/cmd-2", delegated, true},
		{"system.slice/daemon.service/pipeline/cmd-3", delegated, true}, // an ancestor below the boundary
		{"system.slice/daemon.service", delegated, false},               // the boundary itself
		{"user.slice/shell", nil, false},
		{"system.slice/daemon.service/commands/cmd-7/heavy-123-caller", delegated, true},  // the weighted cmd-* is its parent
		{"system.slice/daemon.service/commands/cmd-7/heavy-123-command", delegated, true}, // and the command's
		{"system.slice/daemon.service/commands/cmd-8/heavy-124-caller", delegated, false}, // an agent's: 100 all the way up
		{"user.slice/ci.scope/job/heavy-125-command", nil, true},                          // no boundary: every ancestor up to root
		{"system.slice/daemon.service/pipeline/cmd-3", nil, true},                         // no boundary reaches daemon.service's ancestors too
	} {
		if _, got := cgroupPriorityWeight(root, self(tc.rel), tc.delegated); got != tc.want {
			t.Errorf("%s: priority = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
