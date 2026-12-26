package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testreport"
)

// costLane is one recorded lane run: its wall time, its CPU time (none when
// cpuS is negative), and its cases in package example.com/m/a; no cases is
// a lane with no tests (format none).
type costLane struct {
	id         string
	at         time.Time
	lane, tree string
	wallS      float64
	cpuS       float64
	cases      []slowCase
}

// costLaneRun writes c as `forge test capture` records it.
func costLaneRun(t *testing.T, root string, c costLane) {
	t.Helper()
	id, at, lane, tree, wallS, cpuS, cases := c.id, c.at, c.lane, c.tree, c.wallS, c.cpuS, c.cases
	run := filepath.Join(testreport.RunsRoot(root), id)
	trJSON(t, filepath.Join(run, testreport.RunManifestFile), testreport.RunManifest{
		Schema: testreport.RunManifestSchema, ID: id, CreatedAt: at, Commit: trCommit, TreeHash: tree, Project: "shop", Lanes: []string{lane},
	})
	lm := testreport.LaneManifest{Schema: testreport.LaneManifestSchema, Lane: lane, StartedAt: at.Add(-time.Duration(wallS * float64(time.Second))), FinishedAt: at,
		Format: testreport.LaneFormatNone, Results: testreport.LaneResultsNone}
	if cpuS >= 0 {
		lm.Resources = &testreport.LaneResources{CPUUserMS: int64(cpuS*1000) - 1000, CPUSystemMS: 1000}
	}
	if len(cases) > 0 {
		var s strings.Builder
		pkg := "pass"
		for _, c := range cases {
			fmt.Fprintf(&s, `{"Action":"run","Package":"example.com/m/a","Test":%q}`+"\n", c.name)
			if c.status == "fail" {
				pkg = "fail"
			}
			fmt.Fprintf(&s, `{"Action":%q,"Package":"example.com/m/a","Test":%q,"Elapsed":%g}`+"\n", c.status, c.name, c.elapsed)
		}
		fmt.Fprintf(&s, `{"Action":%q,"Package":"example.com/m/a","Elapsed":1}`+"\n", pkg)
		trWrite(t, filepath.Join(run, lane, "results.json"), s.String())
		if pkg == "fail" {
			lm.ExitCode = 1
		}
		lm.Format, lm.Results, lm.ResultsFile = testreport.LaneFormatGoJSON, testreport.LaneResultsParsed, "results.json"
	}
	trJSON(t, filepath.Join(run, lane, testreport.LaneManifestFile), lm)
}

// costProject is a checkout whose local record holds, in the 30 days before
// slowNow: two unit runs on one tree (TestB failing in the first and
// passing in the second: a flake), a lint lane with no tests, an
// integration run TestC really failed, a confirm rerun and a run older than
// the window. Every lane run recorded its CPU time. No control plane.
func costProject(t *testing.T) string {
	t.Helper()
	root := trProject(t, trStream("pass"), 0)
	if err := os.RemoveAll(filepath.Join(testreport.RunsRoot(root), "01RUN")); err != nil {
		t.Fatal(err)
	}
	trWrite(t, filepath.Join(root, "a", "a_test.go"), "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {}\nfunc TestC(t *testing.T) {}\n")
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	for _, c := range []costLane{
		{"02R1", day(21), "unit", "t1", 60, 240, []slowCase{{"TestA", "pass", 30}, {"TestA/sub", "pass", 29}, {"TestB", "fail", 5}}},
		{"03R2", day(22), "unit", "t1", 60, 240, []slowCase{{"TestA", "pass", 30}, {"TestB", "pass", 5}}},
		{"04R3", day(23), "lint", "t2", 120, 60, nil},
		{"05R4", day(24), "integration", "t2", 30, 30, []slowCase{{"TestC", "fail", 20}}},
		{"06R5", day(24), "confirm", "t1", 500, 500, []slowCase{{"TestA", "pass", 50}}},
		{"00OLD", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), "unit", "t0", 900, 900, []slowCase{{"TestA", "pass", 100}}},
	} {
		costLaneRun(t, root, c)
	}

	prevNow, prevCP := testSlowNow, testSlowControlPlane
	testSlowNow = func() time.Time { return slowNow }
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return nil, errors.New("this test declares no control plane")
	}
	t.Cleanup(func() { testSlowNow, testSlowControlPlane = prevNow, prevCP })
	return root
}

func costReport(t *testing.T, args ...string) (testCostDoc, int) {
	t.Helper()
	out, code := trRun(t, newTestReportCmd(), append([]string{"--cost", "--json"}, args...)...)
	var doc testCostDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document (exit %d): %v\n%s", code, err, out)
	}
	return doc, code
}

// costLaneWant and costTestWant are a row as a case expects it.
type costLaneWant struct {
	lane                    string
	runs                    int64
	wallMS                  int64
	cpuMS                   int64 // 0: no cpu figures
	failed, real, pr, flaky int64
	share                   float64
	candidate               bool
	hint                    string
}

type costTestWant struct {
	name      string
	runs      int64
	totalMS   int64
	failures  int64
	real, pr  int64
	state     string
	share     float64
	candidate bool
	hint      string
}

func checkCostRows(t *testing.T, doc testCostDoc, lanes []costLaneWant, tests []costTestWant) {
	t.Helper()
	if len(doc.Lanes) != len(lanes) {
		t.Fatalf("lanes %+v, want %d", doc.Lanes, len(lanes))
	}
	for i, w := range lanes {
		g := doc.Lanes[i]
		var cpu int64
		if g.CPU != nil {
			cpu = g.CPU.TotalMS
		}
		if g.Lane != w.lane || g.Runs != w.runs || g.Wall.TotalMS != w.wallMS || cpu != w.cpuMS || g.FailedRuns != w.failed || g.RealFailedRuns != w.real ||
			g.PRFailedRuns != w.pr || g.FlakyRuns != w.flaky || g.CostShare != w.share || g.Candidate != w.candidate || !strings.Contains(g.Hint, w.hint) || (w.hint == "" && g.Hint != "") {
			t.Errorf("lane %d: %+v\nwant %+v", i, g, w)
		}
	}
	if len(doc.Tests) != len(tests) {
		t.Fatalf("tests %+v, want %d", doc.Tests, len(tests))
	}
	for i, w := range tests {
		g := doc.Tests[i]
		if g.Test.Name != w.name || g.Runs != w.runs || g.Duration.TotalMS != w.totalMS || g.Failures != w.failures || g.RealFailures != w.real || g.PRFailures != w.pr ||
			g.FlakeState != w.state || g.CostShare != w.share || g.Candidate != w.candidate || !strings.Contains(g.Hint, w.hint) || (w.hint == "" && g.Hint != "") {
			t.Errorf("test %d: %+v\nwant %+v", i, g, w)
		}
	}
}

func costHasNote(doc testCostDoc, want string) bool {
	for _, n := range doc.Notes {
		if strings.Contains(n, want) {
			return true
		}
	}
	return false
}

func costRun1(id, lane, event string, d int, wallMin, exit int, extra map[string]any) map[string]any {
	end := time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC)
	r := map[string]any{"runId": id, "lane": lane, "source": "TEST_RUN_SOURCE_CI", "ingestState": "TEST_RUN_INGEST_STATE_INGESTED", "createdAt": slowAt(d),
		"startedAt": end.Add(-time.Duration(wallMin) * time.Minute).Format(time.RFC3339), "finishedAt": end.Format(time.RFC3339), "exitCode": exit}
	if event != "" {
		r["event"] = event
	}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func costTiming(name string, ms int) map[string]any {
	return map[string]any{"test": slowKey(name), "durationMs": fmt.Sprint(ms)}
}

const quarantineA = `reliant forge test quarantine add go:example.com/m/a:TestA --reason`

// The three sources --cost reads, each answering lanes, tests and the
// "expensive, never caught anything" candidates with their hints.
func TestTestReportCostSources(t *testing.T) {
	// A control plane that serves GetTestCost answers in one call; its
	// rows, shares and candidates stand as it judged them.
	serverCost := func(proc string, req map[string]any) (any, error) {
		switch proc {
		case procDeployCapabilities:
			return map[string]any{"testFeatures": []string{hostedTestFeatureResults, hostedTestFeatureLaneResources, hostedTestFeatureCost}}, nil
		case procGetTestCost:
			if req["window"] != "604800s" || req["project"] != "shop" || req["top"] != float64(1) || req["event"] != "main" {
				return nil, fmt.Errorf("GetTestCost request %v", req)
			}
			return map[string]any{
				"since": slowAt(18),
				"lanes": []any{
					map[string]any{"project": "shop", "lane": "e2e", "event": "main", "runs": "14", "runsPerDay": 2, "wall": map[string]any{"totalMs": "8400000", "medianMs": "600000", "p90Ms": "700000"},
						"cpu": map[string]any{"totalMs": "16800000", "medianMs": "1200000", "p90Ms": "1300000"}, "cpuRuns": "14", "failedRuns": "1", "flakyRuns": "1",
						"costShare": 0.9, "costBasis": "cpu", "candidate": true, "hosts": []string{"gate-1"}},
					map[string]any{"project": "shop", "lane": "unit", "event": "main", "runs": "14", "runsPerDay": 2, "wall": map[string]any{"totalMs": "840000"}, "costShare": 0.1, "costBasis": "cpu", "realFailedRuns": "2", "failedRuns": "2"},
				},
				"tests": []any{
					map[string]any{"test": slowKey("TestA"), "project": "shop", "lanes": []string{"e2e"}, "runs": "14", "runsPerDay": 2, "duration": map[string]any{"totalMs": "1400000", "medianMs": "100000", "p90Ms": "110000"},
						"flakeState": "TEST_FLAKE_STATE_HEALTHY", "costShare": 0.7, "candidate": true},
				},
				"totals":    map[string]any{"runs": "28", "wallMs": "9240000", "cpuMs": "16800000", "cpuRuns": "14", "testMs": "2000000"},
				"minTestMs": "100",
				"notes":     []string{"pr-check runs carry no pull request number"},
			}, nil
		}
		return nil, fmt.Errorf("unexpected %s: the server answers GetTestCost alone", proc)
	}

	// A control plane without it: the answer composed from ListTestRuns and
	// GetTestRun (one run recorded CPU, so wall time ranks), GetTest
	// reading the listed tests' flake states.
	composed := func(proc string, req map[string]any) (any, error) {
		switch proc {
		case procDeployCapabilities:
			return map[string]any{"testFeatures": []string{hostedTestFeatureResults}}, nil
		case procListTestRuns:
			return map[string]any{"runs": []any{
				costRun1("r1", "unit", "main", 24, 10, 0, map[string]any{"resources": map[string]any{"cpuUserMs": "1500000", "cpuSystemMs": "300000"}, "host": "gate-1"}),
				costRun1("r2", "unit", "pr", 24, 10, 1, nil),
				costRun1("r3", "e2e", "main", 23, 30, 0, map[string]any{"outcome": "TEST_RUN_OUTCOME_FAILED"}),
				costRun1("r4", "lint", "main", 23, 1, 0, map[string]any{"noTests": true}),
				costRun1("r5", "unit", "main", 23, 99, 0, map[string]any{"dirty": true}),
			}}, nil
		case procGetTestRun:
			switch req["runId"] {
			case "r1":
				return map[string]any{"slowest": []any{costTiming("TestA", 100000), costTiming("TestB", 10000)}}, nil
			case "r2":
				return map[string]any{"slowest": []any{costTiming("TestA", 100000), costTiming("TestB", 12000)},
					"failures": []any{map[string]any{"test": slowKey("TestB/sub"), "verdict": "TEST_FLAKE_VERDICT_UNSPECIFIED"}}}, nil
			case "r3":
				return map[string]any{"slowest": []any{costTiming("TestE", 200000), costTiming("TestE/sub", 199000)},
					"failures": []any{map[string]any{"test": slowKey("TestE"), "verdict": "TEST_FLAKE_VERDICT_CONFIRMED"}}}, nil
			case "r4":
				return map[string]any{}, nil
			}
			return nil, fmt.Errorf("GetTestRun of %v: a run the list skipped was read", req["runId"])
		case procGetTest:
			switch req["testId"] {
			case "go:example.com/m/a:TestA":
				return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_HEALTHY"}}, nil
			case "go:example.com/m/a:TestE":
				return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_FLAKY"}}, nil
			}
			return nil, errors.New("unavailable: try later")
		}
		return nil, fmt.Errorf("unexpected %s", proc)
	}

	for _, tc := range []struct {
		name      string
		reply     func(proc string, req map[string]any) (any, error) // nil: no control plane
		args      []string
		source    string
		composed  bool
		basis     string
		totals    testCostTotals
		lanes     []costLaneWant
		tests     []costTestWant
		notes     []string
		noProcs   []string
		textLines []string
	}{
		{
			name: "control plane with test-cost", reply: serverCost, args: []string{"--since", "7d", "--event", "main", "--top", "1"},
			source: slowSourceControlPlane, basis: costBasisCPU,
			totals:    testCostTotals{Runs: 28, WallMS: 9240000, CPUMS: 16800000, CPURuns: 14, TestMS: 2000000},
			lanes:     []costLaneWant{{lane: "e2e", runs: 14, wallMS: 8400000, cpuMS: 16800000, failed: 1, flaky: 1, share: 0.9, candidate: true, hint: "review it or move it to a nightly lane"}},
			tests:     []costTestWant{{name: "TestA", runs: 14, totalMS: 1400000, state: "healthy", share: 0.7, candidate: true, hint: quarantineA}},
			notes:     []string{"pr-check runs carry no pull request number"},
			noProcs:   []string{procListTestRuns, procGetTestRun, procGetTest},
			textLines: []string{"Lanes, by cpu time a day:", "lane e2e (90.0% of the lanes' cost): review it or move it to a nightly lane"},
		},
		{
			name: "control plane composed from its run reads", reply: composed, args: []string{"--since", "7d"},
			source: slowSourceControlPlane, composed: true, basis: costBasisWall,
			totals: testCostTotals{Runs: 4, WallMS: 51 * 60000, CPUMS: 1800000, CPURuns: 1, TestMS: 422000},
			lanes: []costLaneWant{
				{lane: "e2e", runs: 1, wallMS: 30 * 60000, failed: 1, flaky: 1, share: 0.5882, candidate: true, hint: "nightly lane"},
				{lane: "unit", runs: 2, wallMS: 20 * 60000, cpuMS: 1800000, failed: 1, pr: 1, share: 0.3922},
				{lane: "lint", runs: 1, wallMS: 60000, share: 0.0196},
			},
			tests: []costTestWant{
				{name: "TestA", runs: 2, totalMS: 200000, state: "healthy", share: 0.4739, candidate: true, hint: quarantineA},
				{name: "TestE", runs: 1, totalMS: 200000, failures: 1, state: "flaky", share: 0.4739, candidate: true, hint: "quarantine add go:example.com/m/a:TestE"},
				{name: "TestB", runs: 2, totalMS: 22000, failures: 1, pr: 1, state: "unknown", share: 0.0521},
			},
			notes: []string{"composed from ListTestRuns and GetTestRun", "real or flaky is known only from ingest's classification", "names no pull request",
				"1 of 4 lane run(s) recorded CPU time", "1 test(s) could not be read (GetTest)"},
			noProcs:   []string{procGetTestCost},
			textLines: []string{"Lanes, by wall time a day:", "Expensive, never caught anything", "go:example.com/m/a:TestB [unit]"},
		},
		{
			name: "the local record", args: nil,
			source: slowSourceLocal, basis: costBasisCPU,
			totals: testCostTotals{Runs: 4, WallMS: 270000, CPUMS: 570000, CPURuns: 4, TestMS: 90000},
			lanes: []costLaneWant{
				{lane: "unit", runs: 2, wallMS: 120000, cpuMS: 480000, failed: 1, flaky: 1, share: 0.8421, candidate: true, hint: "nightly lane"},
				{lane: "lint", runs: 1, wallMS: 120000, cpuMS: 60000, share: 0.1053},
				{lane: "integration", runs: 1, wallMS: 30000, cpuMS: 30000, failed: 1, real: 1, share: 0.0526},
			},
			tests: []costTestWant{
				{name: "TestA", runs: 2, totalMS: 60000, state: "healthy", share: 0.6667, candidate: true, hint: quarantineA},
				{name: "TestC", runs: 1, totalMS: 20000, failures: 1, real: 1, state: "healthy", share: 0.2222},
				{name: "TestB", runs: 2, totalMS: 10000, failures: 1, state: "suspected", share: 0.1111},
			},
			notes:     []string{"the control plane was not read", "the local record keeps no run mark"},
			textLines: []string{"from the local record: 4 lane run(s)", "Lanes, by cpu time a day:"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			costProject(t)
			var fake *fakeSlowCaller
			if tc.reply != nil {
				fake = &fakeSlowCaller{reply: tc.reply}
				testSlowControlPlane = func(context.Context) (*slowRemote, error) {
					return &slowRemote{client: fake, project: "shop", url: "https://cp.test"}, nil
				}
			}
			doc, code := costReport(t, tc.args...)
			if code != exitOK || !doc.OK || doc.Schema != schemaTestCost || doc.Source != tc.source || doc.Composed != tc.composed || doc.CostBasis != tc.basis {
				t.Fatalf("exit %d: %+v", code, doc)
			}
			if doc.Totals != tc.totals {
				t.Errorf("totals %+v, want %+v", doc.Totals, tc.totals)
			}
			checkCostRows(t, doc, tc.lanes, tc.tests)
			for _, n := range tc.notes {
				if !costHasNote(doc, n) {
					t.Errorf("no note %q in %v", n, doc.Notes)
				}
			}
			if fake != nil {
				for _, p := range tc.noProcs {
					if len(fake.reqs[p]) > 0 {
						t.Errorf("%s was called: %v", p, fake.reqs[p])
					}
				}
			}
			if tc.composed && (doc.Bounds == nil || doc.Bounds.MaxRuns != slowMaxRuns || doc.Bounds.SlowestPerRun != slowSlowestPerRun) {
				t.Errorf("bounds %+v: the composed reads say their bounds", doc.Bounds)
			}
			out, code := trRun(t, newTestReportCmd(), append([]string{"--cost"}, tc.args...)...)
			for _, l := range tc.textLines {
				if code != exitOK || !strings.Contains(out, l) {
					t.Errorf("text (exit %d) lacks %q:\n%s", code, l, out)
				}
			}
		})
	}
}

func TestTestReportCostEmptyControlPlane(t *testing.T) {
	for _, proc := range []string{procListTestRuns, procGetTestCost} {
		t.Run(proc, func(t *testing.T) {
			costProject(t) // Local runs exist, but an explicitly required source cannot fall back.
			fake := &fakeSlowCaller{reply: func(p string, _ map[string]any) (any, error) {
				switch p {
				case procDeployCapabilities:
					features := []string{hostedTestFeatureResults}
					if proc == procGetTestCost {
						features = append(features, hostedTestFeatureCost)
					}
					return map[string]any{"testFeatures": features}, nil
				case proc:
					return map[string]any{}, nil
				default:
					t.Errorf("unexpected call %s", p)
					return nil, fmt.Errorf("unexpected %s", p)
				}
			}}
			testSlowControlPlane = func(context.Context) (*slowRemote, error) {
				return &slowRemote{client: fake, project: "shop", url: "https://cp.test"}, nil
			}
			doc, code := costReport(t, "--source", "control-plane")
			if code != exitUndetermined || doc.OK || doc.Source == slowSourceLocal || doc.Totals.Runs != 0 || len(doc.Lanes) != 0 || len(doc.Tests) != 0 {
				t.Fatalf("exit %d: %+v; want undetermined without local fallback", code, doc)
			}
			if len(fake.reqs[proc]) != 1 {
				t.Fatalf("%s requests: %v", proc, fake.reqs[proc])
			}
			// Auto may still answer from the local record when the server is empty.
			doc, code = costReport(t)
			if code != exitOK || !doc.OK || doc.Source != slowSourceLocal || doc.Totals.Runs != 4 {
				t.Fatalf("auto: exit %d: %+v; want local fallback", code, doc)
			}
		})
	}
}

// --cost refuses what it does not take, and --source control-plane never
// answers from the local record: not signed in is exit 4, nothing to read
// undetermined.
func TestTestReportCostRefusals(t *testing.T) {
	costProject(t)
	for _, args := range [][]string{
		{"--cost", "02R1"},
		{"--cost", "--slow"},
		{"--cost", "--commit", "HEAD"},
		{"--cost", "--upload"},
		{"--cost", "--format", "lcov"},
		{"--cost", "--since", "a while"},
		{"--cost", "--source", "s3"},
		{"--cost", "--top", "0"},
		{"--cost", "--event", "main", "--source", "local"},
	} {
		if _, code := trRun(t, newTestReportCmd(), args...); code == exitOK {
			t.Errorf("%v was accepted", args)
		}
	}
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"not signed in", &exitCodeError{code: exitRefused, msg: "not signed in to https://cp.test"}, exitRefused},
		{"no control plane", errors.New("this test declares no control plane"), exitUndetermined},
	} {
		testSlowControlPlane = func(context.Context) (*slowRemote, error) { return nil, tc.err }
		doc, code := costReport(t, "--source", "control-plane")
		if code != tc.code || doc.OK || doc.Source == slowSourceLocal {
			t.Errorf("%s: exit %d %+v; want exit %d and never the local record", tc.name, code, doc, tc.code)
		}
	}
}
