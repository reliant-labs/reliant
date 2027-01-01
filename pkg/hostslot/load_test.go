package hostslot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeLoad replaces the load average reader and the online CPU count for one
// test; known false is a machine without /proc/loadavg. Like fakePressure, a
// test that uses it does not run in parallel.
func fakeLoad(t *testing.T, load func() float64, known bool, cpus int) {
	t.Helper()
	oldRead, oldCPUs := readLoadAvg, onlineCPUs
	readLoadAvg = func() (float64, bool) { return load(), known }
	onlineCPUs = func() int { return cpus }
	t.Cleanup(func() { readLoadAvg, onlineCPUs = oldRead, oldCPUs })
}

func TestParseLoadAvg(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
		ok   bool
	}{
		{"149.71 139.37 307.43 272/12944 3872562\n", 149.71, true},
		{"0.00 0.01 0.05 1/100 42", 0, true},
		{"", 0, false},
		{"busy 1 2", 0, false},
	} {
		got, ok := parseLoadAvg(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseLoadAvg(%q) = %v, %v; want %v, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseCPUList(t *testing.T) {
	for in, want := range map[string]int{"0-47\n": 48, "0": 1, "0-3,8-11": 8, "0,2,4": 3, "": 0, "x": 0, "3-1": 0} {
		if got := parseCPUList(in); got != want {
			t.Errorf("parseCPUList(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestLoadCeilingFor(t *testing.T) {
	fakeLoad(t, func() float64 { return 0 }, true, 48)
	dir := t.TempDir()
	for i, tc := range []struct {
		env, file string
		want      float64
	}{
		{"", "", 0},
		{"", "1.5", 1.5},
		{"", "2\nanything after the first line\n", 2},
		{"", "off", 0},
		{"", "garbage", 0},
		{"", "-1", 0},
		{"", "1.5,10m", 0}, // a factor alone: anything else is garbage, off
		{"2", "1.5", 2},    // the process's override wins over the machine's file
		{"off", "1.5", 0},
		{"soon", "1.5", 0}, // an override that does not parse is off, not the file
		{"Inf", "", 0},
		{"NaN", "", 0},
	} {
		opt := Options{Dir: filepath.Join(dir, strings.Repeat("d", i+1))}
		if tc.env != "" {
			opt.Env = []string{LoadCeilingEnv(Heavy) + "=" + tc.env}
		}
		if tc.file != "" {
			if err := os.MkdirAll(filepath.Join(opt.Dir, Heavy), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(opt.Dir, Heavy, LoadCeilingFile), []byte(tc.file+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		l := LoadCeilingFor(Heavy, opt)
		if l.Factor != tc.want {
			t.Errorf("env %q file %q: %+v, want factor %v", tc.env, tc.file, l, tc.want)
		}
		if l.On() && l.Limit() != tc.want*48 {
			t.Errorf("env %q file %q: limit %v, want %v × 48 CPUs", tc.env, tc.file, l.Limit(), tc.want)
		}
		if l.Source == "" {
			t.Errorf("env %q file %q: no source", tc.env, tc.file)
		}
	}
	if got := LoadCeilingEnv("heavy-gpu"); got != "FORGE_HEAVY_GPU_LOAD_CEILING" {
		t.Errorf("LoadCeilingEnv = %s", got)
	}
}

// The load ceiling lives in its own file: setting it leaves the cpu-pressure
// file byte for byte as older forge binaries parse it, and PressureFor reads
// that file the same with or without a load-ceiling beside it.
func TestSetLoadCeiling_LeavesCPUPressureAlone(t *testing.T) {
	opt := Options{Dir: t.TempDir()}
	if err := SetPressure(Heavy, opt, 40, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	pressurePath := filepath.Join(opt.Dir, Heavy, PressureFile)
	before, err := os.ReadFile(pressurePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != "40,10m0s\n" {
		t.Fatalf("cpu-pressure file = %q: its format must not change, older binaries parse it", before)
	}
	want := PressureFor(Heavy, opt)
	if err := SetLoadCeiling(Heavy, opt, 1.5); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(pressurePath); !bytes.Equal(after, before) {
		t.Errorf("setting the load ceiling rewrote cpu-pressure: %q, was %q", after, before)
	}
	if got := PressureFor(Heavy, opt); got != want {
		t.Errorf("PressureFor beside a load-ceiling file = %+v, want %+v", got, want)
	}
	if l := LoadCeilingFor(Heavy, opt); l.Factor != 1.5 {
		t.Errorf("after set: %+v", l)
	}
	if err := SetLoadCeiling(Heavy, opt, 0); err != nil {
		t.Fatal(err)
	}
	if l := LoadCeilingFor(Heavy, opt); l.On() {
		t.Errorf("after off: %+v", l)
	}
	if err := SetLoadCeiling(Heavy, opt, 0); err != nil {
		t.Errorf("turning off a ceiling already off: %v", err)
	}
}

func TestAdmission_MaxWait(t *testing.T) {
	fakeLoad(t, func() float64 { return 0 }, true, 48)
	for _, tc := range []struct {
		name string
		env  []string
		want time.Duration
	}{
		{"load alone: the default bound", []string{LoadCeilingEnv(Heavy) + "=1.5"}, DefaultPressureMaxWait},
		{"cpu pressure's bound applies to both", []string{LoadCeilingEnv(Heavy) + "=1.5", CPUPressureEnv(Heavy) + "=40,2m"}, 2 * time.Minute},
		{"cpu pressure off: the default", []string{LoadCeilingEnv(Heavy) + "=1.5", CPUPressureEnv(Heavy) + "=off"}, DefaultPressureMaxWait},
	} {
		a := admissionFor(Heavy, Options{Dir: t.TempDir(), Env: tc.env})
		if !a.on() || a.maxWait() != tc.want {
			t.Errorf("%s: on %v, max wait %s; want on, %s", tc.name, a.on(), a.maxWait(), tc.want)
		}
	}
}

// awaitHeld waits until Status lists one waiter held for pressure or load.
func awaitHeld(t *testing.T, opt Options) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rep, err := Status(Heavy, opt)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Held) == 1 {
			if len(rep.Waiting) != 0 || len(rep.Holders) != 0 {
				t.Fatalf("a waiter held for load must not queue for a slot: %+v", rep)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the bulk waiter never showed as held")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A bulk waiter holds while the load average is above the ceiling though
// CPU pressure is low (or unknown), and takes a slot once the load falls.
func TestAcquire_BulkWaitsOnLoadCeiling(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   []string
		noPSI bool
	}{
		{"load alone", []string{LoadCeilingEnv(Heavy) + "=1.5"}, false},
		{"with cpu pressure on and low", []string{LoadCeilingEnv(Heavy) + "=1.5", CPUPressureEnv(Heavy) + "=40,1m"}, false},
		{"no PSI on the machine", []string{LoadCeilingEnv(Heavy) + "=1.5", CPUPressureEnv(Heavy) + "=40,1m"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePressure(t, func() float64 { return 5 }, false)
			if tc.noPSI {
				readCPUPressure = func() (float64, bool) { return 0, false }
			}
			var load atomic.Value
			load.Store(760.0)
			fakeLoad(t, func() float64 { return load.Load().(float64) }, true, 48) // ceiling 72
			opt := testOpts(t, 4)
			opt.Env = tc.env
			var out bytes.Buffer
			var mu sync.Mutex
			opt.Out = writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(p) })

			got := make(chan *Slot, 1)
			go func() { got <- acquire(t, opt) }()
			awaitHeld(t, opt)
			select {
			case <-got:
				t.Fatal("a bulk waiter took a slot at load 760, ceiling 72")
			case <-time.After(50 * time.Millisecond):
			}
			load.Store(10.0) // below half the ceiling: released without a turn
			s := <-got
			defer func() { _ = s.Release() }()
			if s.Index() < 0 || s.Waited() <= 0 {
				t.Errorf("slot %d after %s: want a slot and the wait counted", s.Index(), s.Waited())
			}
			mu.Lock()
			defer mu.Unlock()
			if !strings.Contains(out.String(), "load average 760 > 72 (1.5 × 48 CPUs)") || !strings.Contains(out.String(), "express lane") {
				t.Errorf("the waiting line does not say why or what to do instead:\n%s", out.String())
			}
		})
	}
}

// Express and priority waiters never wait on the load ceiling, nor does
// anyone where the ceiling is off or there is no load average to judge by.
func TestAcquire_LoadCeilingNeverHolds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lane     string
		priority bool
		setting  string
		known    bool
	}{
		{"express", LaneExpress, false, "1.5", true},
		{"priority cgroup", LaneBulk, true, "1.5", true},
		{"off in the environment", LaneBulk, false, "off", true},
		{"garbage in the environment", LaneBulk, false, "lots", true},
		{"no /proc/loadavg", LaneBulk, false, "1.5", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePressure(t, func() float64 { return 0 }, tc.priority)
			fakeLoad(t, func() float64 { return 1000 }, tc.known, 48)
			opt := testOpts(t, 4)
			opt.Env = []string{LoadCeilingEnv(Heavy) + "=" + tc.setting}
			opt.Lane = tc.lane
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s, err := Acquire(ctx, Heavy, opt)
			if err != nil {
				t.Fatalf("held at load 1000: %v", err)
			}
			_ = s.Release()
		})
	}
}

// A process already inside a slot never waits on the load ceiling.
func TestAcquire_LoadCeilingNeverHoldsAReentrantHolder(t *testing.T) {
	fakePressure(t, func() float64 { return 0 }, false)
	fakeLoad(t, func() float64 { return 1000 }, true, 48)
	opt := testOpts(t, 4)
	parent := acquire(t, opt)
	defer func() { _ = parent.Release() }()
	opt.Env = append(parent.Env(), LoadCeilingEnv(Heavy)+"=1.5")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s, err := Acquire(ctx, Heavy, opt)
	if err != nil {
		t.Fatalf("a nested heavy command waited on load: %v", err)
	}
	if s.Reentrant() == "" {
		t.Errorf("a nested heavy command took slot %d, want it re-entrant", s.Index())
	}
	_ = s.Release()
}

// The wait on load is bounded by the cpu-pressure setting's max wait.
func TestAcquire_LoadCeilingWaitIsBounded(t *testing.T) {
	fakePressure(t, func() float64 { return 5 }, false)
	fakeLoad(t, func() float64 { return 1000 }, true, 48)
	opt := testOpts(t, 4)
	opt.Env = []string{LoadCeilingEnv(Heavy) + "=1.5", CPUPressureEnv(Heavy) + "=40,30ms"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Acquire(ctx, Heavy, opt)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("the load ceiling held a waiter past its 30ms bound")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Release() }()
	if s.Waited() < 30*time.Millisecond {
		t.Errorf("waited %s, want at least the 30ms bound", s.Waited())
	}
}

// Status reports the load ceiling, the load now and the online CPUs.
func TestStatus_ReportsLoad(t *testing.T) {
	fakeLoad(t, func() float64 { return 149.7 }, true, 48)
	opt := testOpts(t, 4)
	opt.Env = []string{LoadCeilingEnv(Heavy) + "=1.5"}
	rep, err := Status(Heavy, opt)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Load.Factor != 1.5 || rep.Load.Limit() != 72 || !rep.LoadKnown || rep.LoadAvg != 149.7 || rep.OnlineCPUs != 48 {
		t.Errorf("status = load %+v avg %v known %v cpus %d", rep.Load, rep.LoadAvg, rep.LoadKnown, rep.OnlineCPUs)
	}
	if !strings.Contains(rep.Load.String(), "above 72 (1.5 × 48 online CPUs)") {
		t.Errorf("load ceiling reads %q", rep.Load)
	}
}

// Waiters read the settings on every poll, so one is always being read while it
// is changed. Windows refuses a plain os.Remove or os.Rename then.
func TestSetAdmission_WhileWaitersReadIt(t *testing.T) {
	opt := testOpts(t, 1)
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					admissionFor(Heavy, opt)
				}
			}
		})
	}
	defer readers.Wait()
	defer close(stop)
	for i := range 40 {
		on := float64((i + 1) % 2) // set, then off
		if err := SetPressure(Heavy, opt, 40*on, time.Minute); err != nil {
			t.Fatalf("SetPressure(%v): %v", 40*on, err)
		}
		if err := SetLoadCeiling(Heavy, opt, 2*on); err != nil {
			t.Fatalf("SetLoadCeiling(%v): %v", 2*on, err)
		}
	}
}
