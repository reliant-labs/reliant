package ciguard

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// gateThreadsGoStub stands in for go: each lane records the GOMAXPROCS it was
// given; e2e takes a moment (E2E_SECONDS) and then marks itself done, and an
// integration lane that starts before that fails.
const gateThreadsGoStub = `#!/usr/bin/env bash
[[ $1 == env ]] && exit 0
lane=${*: -1}
lane=${lane##*/}
[[ $* == *'-tags e2e'* ]] && lane=e2e
echo "$lane ${GOMAXPROCS:-unset}" >>"$FIXTURE_ROOT/procs"
case $lane in
  e2e) sleep "${E2E_SECONDS:-0}"; touch "$FIXTURE_ROOT/e2e.done" ;;
  integration*) [[ -e $FIXTURE_ROOT/e2e.done ]] || { echo "$lane started before e2e finished"; exit 1; } ;;
esac
`

// threadsFixture is a gate fixture whose cgroup (GATE_CGROUP_ROOT,
// GATE_PROC_CGROUP) allows pidsMax threads, on a 48-CPU machine.
func threadsFixture(t *testing.T, pidsMax string) (string, []string) {
	t.Helper()
	root := gateFixture(t)
	prepareGate(t, root)
	fixtureFile(t, root, "bin/go", gateThreadsGoStub)
	fixtureFile(t, root, "bin/nproc", "#!/usr/bin/env bash\necho 48\n")
	cg := filepath.Join(root, "cgroup", "gate")
	if err := os.MkdirAll(cg, 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, "cgroup/gate/pids.max", pidsMax+"\n")
	fixtureFile(t, root, "cgroup/gate/pids.current", "0\n")
	fixtureFile(t, root, "proc-cgroup", "0::/gate\n")
	return root, []string{
		"FORGE_TESTS=off",
		"GOMAXPROCS=", // the caller's own would win where lower
		"GATE_CGROUP_ROOT=" + filepath.Join(root, "cgroup"),
		"GATE_PROC_CGROUP=" + filepath.Join(root, "proc-cgroup"),
	}
}

// TestGateSizesItsLanesToItsThreadBudget: gate.sh gives every lane a
// GOMAXPROCS that fits its share of the threads its cgroup may still fork,
// and runs fewer lanes at once where even GATE_MIN_GOMAXPROCS does not fit.
// Twelve lanes at Go's defaults ran the main gate's 4096-thread command
// cgroup out of threads, and every lane's forks failed with EAGAIN (cp#4765).
func TestGateSizesItsLanesToItsThreadBudget(t *testing.T) {
	for _, tc := range []struct {
		name, pidsMax string
		env           []string
		atOnce, procs string
	}{
		// 4096 - 4096/8 - 64 = 3520 threads, 293 per lane: 8·(8+24) fits.
		{"the gate host's command limit", "4096", nil, "12 at once", "8"},
		// 811 threads: GOMAXPROCS 4 needs 112 per lane, so 7 lanes at once.
		{"a tighter limit runs fewer lanes", "1000", nil, "7 at once", "4"},
		{"GATE_THREADS overrides the cgroup", "max", []string{"GATE_THREADS=1000"}, "7 at once", "4"},
		{"no limit runs at Go's defaults", "max", nil, "12 at once", "unset"},
		{"off runs at Go's defaults", "4096", []string{"GATE_THREADS=off"}, "12 at once", "unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, env := threadsFixture(t, tc.pidsMax)
			code, out := runGateFixture(t, root, "gate.sh", append(env, tc.env...)...)
			if code != 0 || !strings.Contains(out, "12 lane(s), "+tc.atOnce+",") {
				t.Fatalf("exit %d, want 0 and %q: %s", code, tc.atOnce, out)
			}
			data, err := os.ReadFile(filepath.Join(root, "procs"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			sort.Strings(lines)
			// The eleven lanes that run go (scaffold's stub does not).
			if len(lines) != 11 {
				t.Fatalf("lanes that ran go: %q, want 11", lines)
			}
			for _, l := range lines {
				if _, procs, _ := strings.Cut(l, " "); procs != tc.procs {
					t.Errorf("lane %q, want GOMAXPROCS=%s", l, tc.procs)
				}
			}
		})
	}
}

// TestGateRunsIntegrationLanesAfterE2E: the docker-heavy integration lanes
// (OpenBao, MinIO, ClickStack, PgBouncer) never share the host with e2e's k3d
// clusters (owner, cp#4736); the stub's integration lanes fail if e2e has not
// finished when they start.
func TestGateRunsIntegrationLanesAfterE2E(t *testing.T) {
	root, env := threadsFixture(t, "max")
	code, out := runGateFixture(t, root, "gate.sh", append(env, "E2E_SECONDS=0.3")...)
	if code != 0 || strings.Contains(out, "started before e2e finished") {
		t.Fatalf("exit %d: %s", code, out)
	}
	e2e := strings.Index(out, "■ e2e:")
	for _, lane := range []string{"integration-storage", "integration-clickhouse", "integration"} {
		if start := strings.Index(out, "▶ "+lane+"\n"); start < e2e {
			t.Errorf("%s started (at %d) before e2e finished (at %d): %s", lane, start, e2e, out)
		}
	}
}
