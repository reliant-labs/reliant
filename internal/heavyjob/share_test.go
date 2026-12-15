// Copyright (c) 2025 Reliant Labs
package heavyjob

import (
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/hostslot"
)

// pinned is the FORGE_HEAVY_SHARE opt carries for forge ("" when none), and
// the share the slot it acquires would run on: forge's own resolution.
func pinned(t *testing.T, opt hostslot.Options) (string, int) {
	t.Helper()
	v, _ := lookup(opt.Env, shareEnvVar)
	if v == "" {
		return "", 0
	}
	capy, err := hostslot.CapacityFor(hostslot.Heavy, opt.Env)
	if err != nil {
		t.Fatalf("forge refuses the pinned environment %q: %v", opt.Env, err)
	}
	return v, capy.ShareFor(1)
}

func noCap() (float64, bool) { return 0, false }

func TestPinShare(t *testing.T) {
	fourSlots, err := hostslot.CapacityFor(hostslot.Heavy, []string{"FORGE_HEAVY_SLOTS=4"})
	if err != nil {
		t.Fatal(err)
	}
	// The full pool's share, forge's formula for every slot held.
	if want := hostslot.DefaultShare(fourSlots.Machine, 4); fourSlots.Share != want {
		t.Fatalf("four slots share %d, want DefaultShare %d", fourSlots.Share, want)
	}
	full := strconv.Itoa(fourSlots.Share)
	for _, tc := range []struct {
		name string
		opt  hostslot.Options
		want int
		cap  func() (float64, bool)
		pin  string // "" pins nothing
	}{
		{"configured share", hostslot.Options{}, 5, noCap, "5"},
		{"configured share over the inherited cap", hostslot.Options{}, 5, func() (float64, bool) { return 3.5, true }, "3"},
		{"inherited cap under one CPU", hostslot.Options{}, 5, func() (float64, bool) { return 0.5, true }, "1"},
		{"configured share beats forge's knob", hostslot.Options{Env: []string{"FORGE_HEAVY_SHARE=off"}}, 6, noCap, "6"},
		{"configured share replaces duplicate knobs", hostslot.Options{Env: []string{"FORGE_HEAVY_SHARE=off", "OTHER=kept", "FORGE_HEAVY_SHARE=9"}}, 6, noCap, "6"},
		// Derived: the share every slot held gives, never the wider one a
		// holder alone on the machine would get from forge's busy count.
		{"derived from FORGE_HEAVY_SLOTS", hostslot.Options{Env: []string{"FORGE_HEAVY_SLOTS=4"}}, 0, noCap, full},
		{"derived from --slots", hostslot.Options{Env: []string{"FORGE_HEAVY_SLOTS=9"}, Slots: 4}, 0, noCap, full},
		{"forge's knob fixes it", hostslot.Options{Env: []string{"FORGE_HEAVY_SLOTS=4", "FORGE_HEAVY_SHARE=7"}}, 0, noCap, "7"},
		{"forge's knob switches it off", hostslot.Options{Env: []string{"FORGE_HEAVY_SLOTS=4", "FORGE_HEAVY_SHARE=off"}}, 0, noCap, ""},
		{"slots off", hostslot.Options{Env: []string{"FORGE_HEAVY_SLOTS=off"}}, 0, noCap, ""},
		{"a value forge refuses is left for Acquire to report", hostslot.Options{Env: []string{"FORGE_HEAVY_SHARE=lots"}}, 0, noCap, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := slices.Clone(tc.opt.Env)
			got := pinShare(tc.opt, tc.want, tc.cap)
			if !slices.Equal(tc.opt.Env, env) {
				t.Fatalf("pinShare changed the caller's environment: %q", tc.opt.Env)
			}
			if got.Slots != tc.opt.Slots {
				t.Fatalf("Slots %d, want %d", got.Slots, tc.opt.Slots)
			}
			if tc.pin == "" {
				if v, _ := lookup(got.Env, shareEnvVar); len(got.Env) != len(env) {
					t.Fatalf("pinned %s=%s, want nothing", shareEnvVar, v)
				}
				return
			}
			wantEnv := make([]string, 0, len(env)+1)
			for _, kv := range env {
				if k, _, _ := strings.Cut(kv, "="); k != shareEnvVar {
					wantEnv = append(wantEnv, kv)
				}
			}
			wantEnv = append(wantEnv, shareEnvVar+"="+tc.pin)
			if !slices.Equal(got.Env, wantEnv) {
				t.Fatalf("environment %q, want exactly one pin and unchanged other entries %q", got.Env, wantEnv)
			}
			v, share := pinned(t, got)
			if v != tc.pin || strconv.Itoa(share) != tc.pin {
				t.Fatalf("pinned %s=%q (forge resolves %d), want %s", shareEnvVar, v, share, tc.pin)
			}
		})
	}
}

// A holder alone on the machine is given the full pool's share, not the
// wider one forge would give it for one busy holder: its cpu.max is set once
// and would otherwise outlive the idle machine it was sized for.
func TestPinnedSlotKeepsTheFullPoolsShare(t *testing.T) {
	opt := pinShare(hostslot.Options{Dir: t.TempDir(), Env: []string{"FORGE_HEAVY_SLOTS=16"}}, 0, noCap)
	slot, err := hostslot.Acquire(t.Context(), hostslot.Heavy, opt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slot.Release() }()
	capy := slot.Capacity()
	if want := hostslot.DefaultShare(capy.Machine, 16); slot.Share() != want || capy.Share != want {
		t.Fatalf("alone in a 16-slot pool: Share %d, Capacity().Share %d, want %d for all 16 held", slot.Share(), capy.Share, want)
	}
}

func TestPreparePassesAConfiguredShare(t *testing.T) {
	g, err := New(Config{Env: []string{"FORGE_SLOTS_DIR=" + t.TempDir(), "FORGE_HEAVY_SLOTS=3"}, Self: testSelf(t), Share: 5})
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", "go test ./...")
	if ok, err := g.Prepare(c, Job{Command: "go test ./..."}); !ok || err != nil {
		t.Fatalf("not rewritten: %v", err)
	}
	if i := slices.Index(c.Args, "--share"); i < 0 || c.Args[i+1] != "5" || i > slices.Index(c.Args, "--") {
		t.Fatalf("wrapper args %q carry no --share 5", c.Args)
	}
}

func TestParseWrapperArgsShare(t *testing.T) {
	w, err := parseWrapperArgs([]string{"--dir", "d", "--slots", "2", "--share", "6", "--child-gomaxprocs", "", "--", "go", "test"})
	if err != nil || w.share != 6 || w.opt.Slots != 2 || !slices.Equal(w.argv, []string{"go", "test"}) {
		t.Fatalf("parsed %+v err %v", w, err)
	}
	if w.childGOMAXPROCS == nil || *w.childGOMAXPROCS != "" {
		t.Fatalf("--child-gomaxprocs \"\" parsed as %v", w.childGOMAXPROCS)
	}
	if w, _ := parseWrapperArgs([]string{"--", "x"}); w.childGOMAXPROCS != nil {
		t.Fatal("no --child-gomaxprocs parsed as one")
	}
	if _, err := parseWrapperArgs([]string{"--share", "0", "--", "x"}); err == nil {
		t.Fatal("--share 0 accepted")
	}
}

func TestChildEnvRestoresTheCommandsGOMAXPROCS(t *testing.T) {
	wrapper := []string{"A=1", "GOMAXPROCS=6", "GOMAXPROCS=1"}
	for _, tc := range []struct {
		name  string
		child *string
		want  []string
	}{
		{"not started on one P by the gate", nil, wrapper},
		{"command had none", ptr(""), []string{"A=1"}},
		{"command had its own", ptr("6"), []string{"A=1", "GOMAXPROCS=6"}},
	} {
		if got := childEnv(wrapper, tc.child); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func ptr(s string) *string { return &s }

// childReport is a heavy command that outlives a few of the wrapper's
// schedtrace lines, then prints what its environment says.
const childReport = `sleep 0.3; echo "child GOMAXPROCS=[$GOMAXPROCS] UV=[$UV_THREADPOOL_SIZE] GOFLAGS=[$GOFLAGS]"`

var schedLine = regexp.MustCompile(`SCHED \d+ms: gomaxprocs=(\d+)`)

// The wrapper runs on one P — GODEBUG=schedtrace makes the runtime report
// its own gomaxprocs — while the command it runs gets the pool's share, not
// the wrapper's one.
func TestWrapperRunsLeanAndItsCommandGetsItsShare(t *testing.T) {
	g, _ := oneSlotGate(t)
	// The machine as the wrapper sees it: this process's affinity and the
	// cpu.max on its cgroup's path, which the wrapper (a child, in the same
	// cgroup) inherits and never rewrites.
	cpus := max(1, int(math.Floor(hostslot.DetectMachine().CPUs)))
	s := start(t, g, childReport, true, "GODEBUG=schedtrace=20")
	s.wait(t, 10*time.Second)
	out := s.out.String()
	if s.err != nil {
		t.Fatalf("command failed: %v\n%s", s.err, out)
	}
	sched := schedLine.FindAllStringSubmatch(out, -1)
	if len(sched) == 0 {
		t.Fatalf("no schedtrace from the wrapper:\n%s", out)
	}
	// Every line, the first included: the wrapper is on one P from its
	// start, before package init could grow threads.
	for _, m := range sched {
		if m[1] != "1" {
			t.Fatalf("wrapper ran at gomaxprocs=%s, want 1 throughout:\n%s", m[1], out)
		}
	}
	// forge's share for one slot, but never above the cpu.max the wrapper
	// inherited (under an agent's daemon, a cgroup capped at a share), and
	// exported as forge's Slot.CPUEnv does: GOMAXPROCS only when narrower
	// than the pool's machine, UV_THREADPOOL_SIZE only below libuv's 4.
	capy, err := hostslot.CapacityFor(hostslot.Heavy, []string{"FORGE_HEAVY_SLOTS=1"})
	if err != nil {
		t.Fatal(err)
	}
	share := inheritedShare(capy.Share)
	gomaxprocs, uv := "", ""
	if share < max(1, int(math.Floor(capy.Machine.CPUs))) {
		gomaxprocs = strconv.Itoa(share)
	}
	if share < 4 {
		uv = strconv.Itoa(share)
	}
	if line := fmt.Sprintf("child GOMAXPROCS=[%s] UV=[%s] GOFLAGS=[]", gomaxprocs, uv); !strings.Contains(out, line) {
		t.Fatalf("want %q (share %d on %d CPUs, 1 slot, clamped to the inherited cap) in:\n%s", line, share, cpus, out)
	}
}

func TestWrapperKeepsTheCommandsOwnSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("drives sh")
	}
	g, err := New(Config{Env: []string{"FORGE_SLOTS_DIR=" + t.TempDir(), "FORGE_HEAVY_SLOTS=1"}, Self: testSelf(t), Share: 3})
	if err != nil {
		t.Fatal(err)
	}
	// The configured share, unless the cpu.max this process inherited is
	// lower still.
	share := inheritedShare(3)
	s := start(t, g, childReport, true)
	s.wait(t, 10*time.Second)
	if want := fmt.Sprintf("child GOMAXPROCS=[%d] UV=[%d] GOFLAGS=[]", share, share); !strings.Contains(s.out.String(), want) {
		t.Fatalf("configured share: want %q in:\n%s", want, s.out)
	}

	s = start(t, g, childReport, true, "GOMAXPROCS=5", "GOFLAGS=-p=2")
	s.wait(t, 10*time.Second)
	if want := fmt.Sprintf("child GOMAXPROCS=[5] UV=[%d] GOFLAGS=[-p=2]", share); !strings.Contains(s.out.String(), want) {
		t.Fatalf("own settings: want %q in:\n%s", want, s.out)
	}
}
