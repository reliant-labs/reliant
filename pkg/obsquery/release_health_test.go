package obsquery

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func healthScope(envs ...string) Scope {
	start := time.Date(2026, 3, 16, 10, 0, 0, 0, time.UTC)
	return Scope{Database: "t_org", Start: start, End: start.Add(15 * time.Minute), EnvIDs: envs, EnvRestricted: true}
}

// probeRow is one row of UptimeProbes: a probe of check at second at.
func probeRow(check string, at uint64, up uint8, status, errType string, maintenance uint8, ms float64) []any {
	return []any{check, at, up, status, errType, maintenance, ms}
}

func TestScanUptimeProbes(t *testing.T) {
	got, err := ScanUptimeProbes(&fakeRows{rows: [][]any{
		// api: two passes, one failure, a 404 that passes, a probe in
		// maintenance, then two failures.
		probeRow("api", 100, 1, "200", "", 0, 30),
		probeRow("api", 160, 1, "200", "", 0, 10),
		probeRow("api", 220, 0, "503", "status", 0, 20),
		probeRow("api", 280, 1, "404", "", 0, 40),
		probeRow("api", 340, 0, "503", "status", 1, 50),
		probeRow("api", 400, 0, "", "timeout", 0, -1),
		probeRow("api", 460, 0, "", "dns", 0, -1),
		// site: a failure it recovered from.
		probeRow("site", 100, 0, "500", "status", 0, 5),
		probeRow("site", 160, 1, "301", "", 0, 5),
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]CheckFigures{
		"api": {
			Probes: 7, Samples: 6, Passed: 3, FailureRun: 2, NewestFailures: 2,
			FailingSince: time.Unix(400, 0).UTC(), Answered4xx: 1, Or4xxRun: 4, PassStatus: "404", LastStatus: "dns", P50Ms: 20,
		},
		"site": {
			Probes: 2, Samples: 2, Passed: 1, FailureRun: 1, NewestPasses: 1, Or4xxRun: 1, NewestNon4xx: 1,
			PassStatus: "301", LastStatus: "301", P50Ms: 5,
		},
	}
	if len(got) != len(want) {
		t.Fatalf("checks = %+v", got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %+v\nwant %+v", name, got[name], w)
		}
	}
}

// A check or a workload with no row is absent, never a zero that reads as
// healthy.
func TestHealthReadsSayWhatWasNotMeasured(t *testing.T) {
	checks, err := ScanUptimeProbes(&fakeRows{})
	if err != nil || len(checks) != 0 {
		t.Errorf("checks = %v %v", checks, err)
	}
	states, err := ScanContainerStates(&fakeRows{})
	if _, measured := states["api"]; err != nil || measured {
		t.Errorf("states = %v %v", states, err)
	}
}

// A truncated read is refused: figures from part of a window could read as a
// check that recovered, or as one that never failed.
func TestScanUptimeProbesRefusesATruncatedRead(t *testing.T) {
	rows := make([][]any, MaxUptimeProbeRows+1)
	for i := range rows {
		rows[i] = probeRow("api", uint64(i), 1, "200", "", 0, 1)
	}
	if _, err := ScanUptimeProbes(&fakeRows{rows: rows}); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

func TestScanContainerStatesFoldsEnvironmentsToTheWorst(t *testing.T) {
	got, err := ScanContainerStates(&fakeRows{rows: [][]any{
		{"e1", "api", uint64(900), uint64(1), uint64(1), uint8(0), ContainerReady},
		{"e2", "api", uint64(600), uint64(3), uint64(2), uint8(1), ContainerNotReady},
		{"e1", "web", uint64(900), uint64(0), uint64(0), uint8(0), ContainerReadinessUnreported},
		{"e2", "web", uint64(900), uint64(0), uint64(0), uint8(0), ContainerReady},
		{"e1", "jobs", uint64(900), uint64(0), uint64(0), uint8(0), ContainerReadinessUnreported},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]ContainerFigures{
		"api":  {LastSeen: time.Unix(600, 0).UTC(), Restarts: 4, MaxContainerRestarts: 2, OOMKilled: true, Readiness: ContainerNotReady},
		"web":  {LastSeen: time.Unix(900, 0).UTC(), Readiness: ContainerReady},
		"jobs": {LastSeen: time.Unix(900, 0).UTC(), Readiness: ContainerReadinessUnreported},
	} {
		if got[name] != want {
			t.Errorf("%s = %+v, want %+v", name, got[name], want)
		}
	}
}

func TestUptimeProbesReadsOneEnvironment(t *testing.T) {
	st, err := Overview{Scope: healthScope("env-1")}.UptimeProbes()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.SQL, "reliant.env.id") || !strings.Contains(st.SQL, "t_org.otel_metrics_gauge") {
		t.Errorf("SQL = %s", st.SQL)
	}
	unrestricted := healthScope()
	unrestricted.EnvRestricted = false
	for _, s := range []Scope{unrestricted, healthScope(), healthScope("env-1", "env-2")} {
		if _, err := (Overview{Scope: s}).UptimeProbes(); !errors.Is(err, ErrInvalid) {
			t.Errorf("envs %v restricted %v: err = %v, want ErrInvalid", s.EnvIDs, s.EnvRestricted, err)
		}
	}
}
