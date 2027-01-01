package observe

import (
	"context"
	"errors"
	"math"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/collector/pdata/pprofile"
)

const gib = 1 << 30

// ── the gate ─────────────────────────────────────────────────────────────

// gateClock drives a pressureGate through a scripted run of shares, one step
// per pressureCheckEvery unless the step says otherwise, and records which
// steps captured.
type gateClock struct {
	t    *testing.T
	gate pressureGate
	now  time.Time
}

func newGateClock(t *testing.T) *gateClock {
	return &gateClock{t: t, gate: pressureGate{threshold: 0.8}, now: time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)}
}

// at advances the clock by d and checks the gate at share; a due capture is
// recorded as delivered.
func (c *gateClock) at(d time.Duration, share float64) bool {
	c.t.Helper()
	c.now = c.now.Add(d)
	if !c.gate.due(c.now, share) {
		return false
	}
	c.gate.attempted(c.now, share, true)
	return true
}

func (c *gateClock) want(d time.Duration, share float64, want bool, why string) {
	c.t.Helper()
	if got := c.at(d, share); got != want {
		c.t.Fatalf("share %.3f after %s: captured=%v, want %v (%s)", share, d, got, want, why)
	}
}

func TestPressureGateCapturesOncePerCrossingAndEscalates(t *testing.T) {
	c := newGateClock(t)
	c.want(0, 0.5, false, "below the threshold")
	c.want(time.Minute, 0.79, false, "still below")
	c.want(time.Minute, 0.80, true, "the crossing")
	for range 20 {
		c.want(pressureCheckEvery, 0.85, false, "same episode, not 10% higher")
	}
	c.want(time.Minute, 0.8999, false, "short of the next step")
	c.want(time.Minute, 0.90, true, "10% of the limit above the last capture")
	c.want(time.Minute, 0.95, false, "short of the next step")
	c.want(time.Minute, 1.00, true, "the next step")
	c.want(time.Minute, 1.05, false, "short of the next step")
}

func TestPressureGateEpisodeEndsOnlyBelowTheHysteresis(t *testing.T) {
	c := newGateClock(t)
	c.want(0, 0.82, true, "the crossing")
	c.want(time.Minute, 0.75, false, "dipped, but above threshold - 10%")
	c.want(time.Minute, 0.85, false, "the dip did not end the episode")
	c.want(time.Minute, 0.69, false, "below threshold - 10%: the episode ends")
	c.want(time.Minute, 0.81, true, "a new crossing")
}

func TestPressureGateLowThresholdsResetAndRecross(t *testing.T) {
	for name, threshold := range map[string]float64{"1%": 0.01, "10%": 0.10} {
		t.Run(name, func(t *testing.T) {
			c := newGateClock(t)
			c.gate.threshold = threshold
			c.want(0, threshold, true, "first crossing")
			c.want(time.Minute, threshold*0.75, false, "dip within hysteresis")
			c.want(time.Minute, threshold, false, "still the same episode")
			c.want(time.Minute, threshold*0.25, false, "below reset boundary")
			if c.gate.inEpisode {
				t.Fatal("low usage must end the episode")
			}
			c.want(time.Minute, threshold, true, "recross starts a new episode")
		})
	}
}

func TestPressureGateSpacesCapturesByTheMinimumGap(t *testing.T) {
	c := newGateClock(t)
	c.want(0, 0.80, true, "the crossing")
	c.want(2*time.Second, 0.60, false, "episode over")
	c.want(2*time.Second, 0.95, false, "a new crossing, but only 4s after the last capture")
	c.want(20*time.Second, 0.95, false, "24s after")
	c.want(6*time.Second, 0.95, true, "30s after: the crossing is captured late, not lost")
}

func TestPressureGateCapsCapturesPerHour(t *testing.T) {
	c := newGateClock(t)
	// A process that swings across the threshold every minute.
	captured := 0
	for range 60 {
		if c.at(30*time.Second, 0.85) {
			captured++
		}
		c.at(30*time.Second, 0.5)
	}
	if captured != pressurePerHour {
		t.Fatalf("captured %d in the first hour, want %d", captured, pressurePerHour)
	}
	// The first six went out in minutes 0-5 of the hour; once an hour has
	// passed since the first, the budget frees one at a time.
	if !c.at(30*time.Second, 0.85) {
		t.Fatal("an hour after the first capture the budget should free a slot")
	}
}

func TestPressureGateRetriesAFailedCaptureAfterTheGap(t *testing.T) {
	c := newGateClock(t)
	if !c.gate.due(c.now, 0.9) {
		t.Fatal("the crossing should be due")
	}
	c.gate.attempted(c.now, 0.9, false)
	c.want(pressureCheckEvery, 0.9, false, "a failed try spaces the next by the gap")
	c.want(pressureMinGap, 0.9, true, "the crossing is still captured once delivery works")
	if len(c.gate.captured) != 1 {
		t.Fatalf("the failed try counted against the hourly budget: %v", c.gate.captured)
	}
}

// ── the limit ────────────────────────────────────────────────────────────

func TestMemoryReadingComparesTheLimitTheProcessIsNearer(t *testing.T) {
	cases := map[string]struct {
		r                     memoryReading
		wantUsage, wantLimit  uint64
		wantOK, wantHasLimits bool
	}{
		"no limit": {r: memoryReading{cgroupUsage: gib, goUsage: gib}},
		"cgroup only": {
			r:         memoryReading{cgroupUsage: gib, cgroupLimit: 2 * gib},
			wantUsage: gib, wantLimit: 2 * gib, wantOK: true, wantHasLimits: true,
		},
		"GOMEMLIMIT only": {
			r:         memoryReading{goUsage: gib, goLimit: 4 * gib},
			wantUsage: gib, wantLimit: 4 * gib, wantOK: true, wantHasLimits: true,
		},
		"both, Go memory fills the smaller GOMEMLIMIT": {
			// forge's default: GOMEMLIMIT at 90% of the container limit.
			r:         memoryReading{cgroupUsage: 800 << 20, cgroupLimit: gib, goUsage: 780 << 20, goLimit: 921 << 20},
			wantUsage: 780 << 20, wantLimit: 921 << 20, wantOK: true, wantHasLimits: true,
		},
		"both, non-Go memory fills the cgroup": {
			r:         memoryReading{cgroupUsage: 950 << 20, cgroupLimit: gib, goUsage: 500 << 20, goLimit: 921 << 20},
			wantUsage: 950 << 20, wantLimit: gib, wantOK: true, wantHasLimits: true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			usage, limit, ok := c.r.pressure()
			if usage != c.wantUsage || limit != c.wantLimit || ok != c.wantOK {
				t.Errorf("pressure() = %d/%d ok=%v, want %d/%d ok=%v", usage, limit, ok, c.wantUsage, c.wantLimit, c.wantOK)
			}
			if c.r.hasLimit() != c.wantHasLimits {
				t.Errorf("hasLimit() = %v, want %v", c.r.hasLimit(), c.wantHasLimits)
			}
		})
	}
}

// TestMemoryReaderReadsGOMEMLIMIT sets the process's own GOMEMLIMIT, so it is
// not parallel.
func TestMemoryReaderReadsGOMEMLIMIT(t *testing.T) {
	prev := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })

	debug.SetMemoryLimit(math.MaxInt64)
	if r := newMemoryReader(t.Context())(); r.goLimit != 0 || r.goUsage != 0 {
		t.Errorf("an unset GOMEMLIMIT read as %d (usage %d), want none", r.goLimit, r.goUsage)
	}
	debug.SetMemoryLimit(3 * gib)
	r := newMemoryReader(t.Context())()
	if r.goLimit != 3*gib {
		t.Errorf("GOMEMLIMIT read as %d, want %d", r.goLimit, uint64(3*gib))
	}
	if r.goUsage == 0 {
		t.Error("the Go runtime's mapped memory read as 0")
	}
	if r.cgroupLimit > 0 && r.cgroupUsage == 0 {
		t.Errorf("a cgroup limit %d with no working set", r.cgroupLimit)
	}
}

// ── the capture ──────────────────────────────────────────────────────────

// attrSender records, per exported sample type, the profile-level attributes
// of every profile sent.
type attrSender struct {
	mu    sync.Mutex
	sent  map[string][]map[string]string
	calls int
}

func (a *attrSender) send(_ context.Context, pd pprofile.Profiles) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sent == nil {
		a.sent = map[string][]map[string]string{}
	}
	a.calls++
	dic := pd.Dictionary()
	strs, attrs := dic.StringTable(), dic.AttributeTable()
	profs := pd.ResourceProfiles().At(0).ScopeProfiles().At(0).Profiles()
	for i := 0; i < profs.Len(); i++ {
		prof := profs.At(i)
		got := map[string]string{}
		for _, idx := range prof.AttributeIndices().All() {
			kv := attrs.At(int(idx))
			got[strs.At(int(kv.KeyStrindex()))] = kv.Value().AsString()
		}
		typ := strs.At(int(prof.SampleType().TypeStrindex()))
		a.sent[typ] = append(a.sent[typ], got)
	}
	return nil
}

func (a *attrSender) types() map[string][]map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string][]map[string]string{}
	for k, v := range a.sent {
		out[k] = append([]map[string]string(nil), v...)
	}
	return out
}

// pressureProfiler is a testProfiler with the default selection, a fake
// clock and a memory reader that returns *reading.
func pressureProfiler(t *testing.T, probe func(context.Context) error, send func(context.Context, pprofile.Profiles) error, reading *memoryReading) (*profiler, *time.Time) {
	t.Helper()
	clearProfilesEnv(t)
	p := testProfiler(probe, send)
	p.settings, _ = resolveProfileSettings(ProfilesConfig{})
	clock := time.Date(2026, 12, 17, 3, 28, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	p.pressure = &pressureWatch{read: func() memoryReading { return *reading }, gate: pressureGate{threshold: p.settings.memoryPressure}}
	return p, &clock
}

func TestPressureCaptureDeliversHeapAndGoroutineWithTheAttributes(t *testing.T) {
	rec := &attrSender{}
	reading := memoryReading{cgroupUsage: 700 << 20, cgroupLimit: gib}
	p, clock := pressureProfiler(t, func(context.Context) error { return nil }, rec.send, &reading)

	if err := p.safePressureCheck(context.Background()); err != nil || rec.calls != 0 {
		t.Fatalf("below the threshold: err=%v sends=%d, want nothing", err, rec.calls)
	}
	reading.cgroupUsage = 860 << 20
	*clock = clock.Add(pressureCheckEvery)
	if err := p.safePressureCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := rec.types()
	for _, typ := range []string{"inuse_space", "inuse_objects", "goroutine"} {
		if len(got[typ]) != 1 {
			t.Fatalf("%s profiles sent = %d, want 1; got %v", typ, len(got[typ]), got)
		}
		attrs := got[typ][0]
		if attrs[profileTriggerAttribute] != "memory_pressure" ||
			attrs[memoryUsageBytesAttribute] != "901775360" ||
			attrs[memoryLimitBytesAttribute] != "1073741824" {
			t.Errorf("%s attributes = %v, want trigger memory_pressure, usage 901775360, limit 1073741824", typ, attrs)
		}
		// The translator's own profile attributes are still there.
		if _, ok := attrs["pprof.profile.doc_url"]; !ok {
			t.Errorf("%s lost the translator's profile attributes: %v", typ, attrs)
		}
	}
	for _, off := range []string{"cpu", "alloc_space", "alloc_objects"} {
		if len(got[off]) > 0 {
			t.Errorf("a pressure capture sent %s", off)
		}
	}
	if !p.lastHeap.IsZero() {
		t.Error("a pressure capture moved the periodic heap cadence")
	}

	*clock = clock.Add(time.Minute)
	if err := p.safePressureCheck(context.Background()); err != nil || len(rec.types()["goroutine"]) != 1 {
		t.Fatalf("the same episode captured again: err=%v", err)
	}
}

func TestPressureCaptureFollowsTheSelection(t *testing.T) {
	rec := &attrSender{}
	reading := memoryReading{goUsage: 900, goLimit: 1000}
	p, _ := pressureProfiler(t, func(context.Context) error { return nil }, rec.send, &reading)
	p.settings.goroutine = false
	if err := p.safePressureCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := rec.types()
	if len(got["inuse_space"]) != 1 || len(got["goroutine"]) != 0 {
		t.Errorf("heap only selected: sent %v", got)
	}
}

func TestPressureCaptureSkipsWhenTheCollectorIsUnreachable(t *testing.T) {
	rec := &attrSender{}
	reading := memoryReading{cgroupUsage: 95, cgroupLimit: 100}
	reachable := false
	p, clock := pressureProfiler(t, func(context.Context) error {
		if !reachable {
			return errors.New("connection refused")
		}
		return nil
	}, rec.send, &reading)

	if err := p.safePressureCheck(context.Background()); err == nil || rec.calls != 0 {
		t.Fatalf("unreachable collector: err=%v sends=%d, want an error and nothing captured", err, rec.calls)
	}
	reachable = true
	*clock = clock.Add(pressureMinGap)
	if err := p.safePressureCheck(context.Background()); err != nil || rec.calls == 0 {
		t.Fatalf("once the collector answers the crossing is captured: err=%v sends=%d", err, rec.calls)
	}
}

func TestPressureCheckSurvivesAPanic(t *testing.T) {
	reading := memoryReading{}
	p, _ := pressureProfiler(t, nil, nil, &reading)
	p.pressure.read = func() memoryReading { panic("boom") }
	if err := p.safePressureCheck(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("a panicking check must come back as an error, got %v", err)
	}
}

func TestPeriodicProfilesCarryNoTrigger(t *testing.T) {
	clearProfilesEnv(t)
	t.Setenv(EnvProfiles, "heap,goroutine")
	rec := &attrSender{}
	p := testProfiler(func(context.Context) error { return nil }, rec.send)
	if err := p.safeCycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for typ, profs := range rec.types() {
		for _, attrs := range profs {
			for _, k := range []string{profileTriggerAttribute, memoryUsageBytesAttribute, memoryLimitBytesAttribute} {
				if _, ok := attrs[k]; ok {
					t.Errorf("periodic %s profile carries %s", typ, k)
				}
			}
		}
	}
}

// ── configuration ────────────────────────────────────────────────────────

func TestParseMemoryPressure(t *testing.T) {
	for in, want := range map[string]float64{"0.8": 0.8, " 0.95 ": 0.95, "1": 1, "80%": 0.8, "90 %": 0.9, "100%": 1, "off": 0, "OFF": 0} {
		if got, err := parseMemoryPressure(in); err != nil || math.Abs(got-want) > 1e-12 {
			t.Errorf("parseMemoryPressure(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "0%", "-0.5", "1.5", "150%", "80", "eighty", "NaN", "Inf", "%"} {
		if got, err := parseMemoryPressure(in); err == nil {
			t.Errorf("parseMemoryPressure(%q) = %v, want an error", in, got)
		}
	}
}

func TestMemoryPressureSettings(t *testing.T) {
	cases := map[string]struct {
		cfg      float64
		types    []ProfileType
		env      string
		want     float64
		capture  bool
		wantWarn string
	}{
		"default":                   {want: 0.8, capture: true},
		"config sets it":            {cfg: 0.9, want: 0.9, capture: true},
		"config turns it off":       {cfg: MemoryPressureOff, want: 0},
		"config above 1 warns":      {cfg: 1.5, want: 0.8, capture: true, wantWarn: "MemoryPressure"},
		"env wins over config":      {cfg: 0.9, env: "70%", want: 0.7, capture: true},
		"env turns it off":          {env: "off", want: 0},
		"env turns it back on":      {cfg: MemoryPressureOff, env: "0.85", want: 0.85, capture: true},
		"an invalid env is ignored": {cfg: 0.9, env: "lots", want: 0.9, capture: true, wantWarn: EnvProfilesMemoryPressure},
		"nothing to capture":        {types: []ProfileType{ProfileCPU, ProfileMutex}, want: 0.8},
		"goroutine alone":           {types: []ProfileType{ProfileGoroutine}, want: 0.8, capture: true},
		"alloc alone":               {types: []ProfileType{ProfileAlloc}, want: 0.8, capture: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			clearProfilesEnv(t)
			t.Setenv(EnvProfilesMemoryPressure, c.env)
			s, warns := resolveProfileSettings(ProfilesConfig{Types: c.types, MemoryPressure: c.cfg})
			if math.Abs(s.memoryPressure-c.want) > 1e-12 || s.pressureCapture() != c.capture {
				t.Errorf("memory pressure = %v capture=%v, want %v capture=%v", s.memoryPressure, s.pressureCapture(), c.want, c.capture)
			}
			if c.wantWarn == "" && len(warns) > 0 {
				t.Errorf("unexpected warnings: %v", warns)
			}
			if c.wantWarn != "" && (len(warns) != 1 || !strings.Contains(warns[0].Error(), c.wantWarn)) {
				t.Errorf("warnings = %v, want one naming %q", warns, c.wantWarn)
			}
		})
	}
}
