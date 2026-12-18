package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testreport"
)

// slowNow is the clock of these tests: a 30-day window starts 2026-10-26.
var slowNow = time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)

// slowCase is one test's result in a fixture run.
type slowCase struct {
	name    string
	status  string
	elapsed float64
}

// slowRun writes one recorded run of lane on tree, its cases in package
// example.com/m/a as `go test -json` reports them.
func slowRun(t *testing.T, root, id string, at time.Time, lane, tree string, cases ...slowCase) {
	t.Helper()
	run := filepath.Join(testreport.RunsRoot(root), id)
	trJSON(t, filepath.Join(run, testreport.RunManifestFile), testreport.RunManifest{
		Schema: testreport.RunManifestSchema, ID: id, CreatedAt: at, Commit: trCommit, TreeHash: tree, Project: "shop", Lanes: []string{lane},
	})
	var s strings.Builder
	pkg := "pass"
	for _, c := range cases {
		fmt.Fprintf(&s, `{"Action":"run","Package":"example.com/m/a","Test":%q}`+"\n", c.name)
		if c.status == "fail" {
			fmt.Fprintf(&s, `{"Action":"output","Package":"example.com/m/a","Test":%q,"Output":"    a_test.go:9: boom\n"}`+"\n", c.name)
			pkg = "fail"
		}
		fmt.Fprintf(&s, `{"Action":%q,"Package":"example.com/m/a","Test":%q,"Elapsed":%g}`+"\n", c.status, c.name, c.elapsed)
	}
	fmt.Fprintf(&s, `{"Action":%q,"Package":"example.com/m/a","Elapsed":1}`+"\n", pkg)
	trWrite(t, filepath.Join(run, lane, "results.json"), s.String())
	exit := 0
	if pkg == "fail" {
		exit = 1
	}
	trJSON(t, filepath.Join(run, lane, testreport.LaneManifestFile), testreport.LaneManifest{
		Schema: testreport.LaneManifestSchema, Lane: lane, ExitCode: exit, StartedAt: at, FinishedAt: at,
		Format: testreport.LaneFormatGoJSON, Results: testreport.LaneResultsParsed, ResultsFile: "results.json",
	})
}

// slowProject is trProject's checkout with a local record spanning the
// window: three unit runs (TestB failing once on a tree another run passed:
// a flake), an integration run, a confirm rerun and a run older than the
// window, and no control plane.
func slowProject(t *testing.T) string {
	t.Helper()
	root := trProject(t, trStream("pass"), 0) // 01RUN, 11-20: TestF
	trWrite(t, filepath.Join(root, "a", "a_test.go"), "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {}\nfunc TestC(t *testing.T) {}\nfunc TestF(t *testing.T) {}\n")
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	slowRun(t, root, "02R1", day(21), "unit", "t1", slowCase{"TestA", "pass", 1}, slowCase{"TestA/sub", "pass", 0.9}, slowCase{"TestB", "fail", 0.5})
	slowRun(t, root, "03R2", day(22), "unit", "t1", slowCase{"TestA", "pass", 3}, slowCase{"TestB", "pass", 0.7})
	slowRun(t, root, "04R3", day(23), "unit", "t2", slowCase{"TestA", "pass", 2}, slowCase{"TestB", "pass", 0.6})
	slowRun(t, root, "05R4", day(24), "integration", "t2", slowCase{"TestC", "pass", 10})
	slowRun(t, root, "06R5", day(24), "confirm", "t1", slowCase{"TestA", "pass", 50})
	slowRun(t, root, "00OLD", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), "unit", "t0", slowCase{"TestA", "pass", 100})

	prevNow, prevCP := testSlowNow, testSlowControlPlane
	testSlowNow = func() time.Time { return slowNow }
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return nil, errors.New("this test declares no control plane")
	}
	t.Cleanup(func() { testSlowNow, testSlowControlPlane = prevNow, prevCP })
	return root
}

func slowReport(t *testing.T, args ...string) (testSlowDoc, int) {
	t.Helper()
	out, code := trRun(t, newTestReportCmd(), append([]string{"--slow", "--json"}, args...)...)
	var doc testSlowDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document (exit %d): %v\n%s", code, err, out)
	}
	return doc, code
}

func slowRow(t *testing.T, doc testSlowDoc, name string) testSlowTest {
	t.Helper()
	for _, r := range doc.Tests {
		if r.ID.Name == name {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", name, doc.Tests)
	return testSlowTest{}
}

// The local record, every run in the window: medians, p90s, failures and
// flake states of the top-level tests, slowest first, with neither a
// subtest, a confirm rerun nor a run older than the window counted.
func TestTestReportSlowRanksTheLocalRecord(t *testing.T) {
	slowProject(t)
	doc, code := slowReport(t)
	if code != exitOK || doc.Schema != schemaTestSlow || !doc.OK {
		t.Fatalf("exit %d: %+v", code, doc)
	}
	if doc.Source != slowSourceLocal || doc.Runs != 5 || doc.Window != "30d" || !doc.Since.Equal(slowNow.Add(-30*24*time.Hour)) {
		t.Errorf("source %q runs %d window %q since %v", doc.Source, doc.Runs, doc.Window, doc.Since)
	}
	if len(doc.Notes) == 0 || !strings.Contains(doc.Notes[0], "the control plane was not read") {
		t.Errorf("notes %v must say why the control plane did not answer", doc.Notes)
	}
	var names []string
	for _, r := range doc.Tests {
		names = append(names, r.ID.Name)
	}
	if got := strings.Join(names, ","); got != "TestC,TestA,TestB,TestF" {
		t.Fatalf("order %s, want TestC,TestA,TestB,TestF (no subtest, slowest median first)", got)
	}
	a := slowRow(t, doc, "TestA")
	if a.Runs != 3 || a.MedianMS != 2000 || a.P90MS != 3000 || a.MaxMS != 3000 || a.Failures != 0 || a.FlakeState != "healthy" {
		t.Errorf("TestA %+v: want 3 runs, median 2s, p90 3s (neither the confirm rerun's 50s nor the old run's 100s)", a)
	}
	b := slowRow(t, doc, "TestB")
	if b.Runs != 3 || b.MedianMS != 600 || b.Failures != 1 || b.FlakeState != string(testreport.StateSuspected) {
		t.Errorf("TestB %+v: want 3 runs, median 600ms, 1 failure, suspected (it failed on a tree another run passed)", b)
	}
	if c := slowRow(t, doc, "TestC"); strings.Join(c.Lanes, ",") != "integration" || c.MedianMS != 10000 {
		t.Errorf("TestC %+v", c)
	}

	doc, _ = slowReport(t, "--lane", "unit", "--top", "2", "--since", "72h")
	if doc.Runs != 2 || len(doc.Tests) != 2 || doc.Tests[0].ID.Name != "TestA" || doc.Tests[0].Runs != 2 || doc.Tests[0].MedianMS != 2500 {
		t.Errorf("--lane unit --top 2 --since 72h: runs %d tests %+v", doc.Runs, doc.Tests)
	}

	out, code := trRun(t, newTestReportCmd(), "--slow")
	if code != exitOK || !strings.Contains(out, "from the local record: 5 lane run(s)") || !strings.Contains(out, "go:example.com/m/a:TestB [unit]") {
		t.Errorf("text (exit %d):\n%s", code, out)
	}
}

func TestTestReportSlowRefusesReportFlags(t *testing.T) {
	slowProject(t)
	for _, args := range [][]string{
		{"--slow", "01RUN"},
		{"--slow", "--commit", "HEAD"},
		{"--slow", "--upload"},
		{"--slow", "--format", "lcov"},
		{"--slow", "--since", "a while"},
		{"--slow", "--source", "s3"},
		{"--slow", "--top", "0"},
		{"--top", "5"},
	} {
		if _, code := trRun(t, newTestReportCmd(), args...); code == exitOK {
			t.Errorf("%v was accepted", args)
		}
	}
	// --source control-plane with none to read is undetermined, never the
	// local record in its place.
	doc, code := slowReport(t, "--source", "control-plane")
	if code != exitUndetermined || doc.OK || !strings.Contains(doc.Error, "--source control-plane") {
		t.Errorf("exit %d %+v", code, doc)
	}
}

// fakeSlowCaller is the control plane's TestsService reads, answered from
// literal proto3 JSON (int64 as strings), the requests decoded the same way.
type fakeSlowCaller struct {
	mu    sync.Mutex
	reqs  map[string][]map[string]any
	reply func(proc string, req map[string]any) (any, error)
}

func (f *fakeSlowCaller) Call(_ context.Context, proc string, req, out any) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	f.mu.Lock()
	if f.reqs == nil {
		f.reqs = map[string][]map[string]any{}
	}
	f.reqs[proc] = append(f.reqs[proc], m)
	f.mu.Unlock()
	resp, err := f.reply(proc, m)
	if err != nil {
		return err
	}
	rb, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return json.Unmarshal(rb, out)
}

func slowKey(name string) map[string]any {
	return map[string]any{"id": "go:example.com/m/a:" + name, "lang": "go", "package": "example.com/m/a", "name": name}
}

func slowAt(d int) string { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC).Format(time.RFC3339) }

// The control plane answers when it can: ListTestRuns paged to the window's
// start (skipping dirty, pending and confirm runs), GetTestRun's slowest
// naming the candidates and its failures counting them, GetTest measuring
// each over its own runs in the window and giving its flake state.
func TestTestReportSlowComposesTheControlPlaneReads(t *testing.T) {
	slowProject(t)
	fake := &fakeSlowCaller{reply: func(proc string, req map[string]any) (any, error) {
		run := func(id string, d int, extra map[string]any) map[string]any {
			r := map[string]any{"runId": id, "lane": "unit", "source": "TEST_RUN_SOURCE_CI", "ingestState": "TEST_RUN_INGEST_STATE_INGESTED", "createdAt": slowAt(d)}
			for k, v := range extra {
				r[k] = v
			}
			return r
		}
		switch proc {
		case procDeployCapabilities:
			return map[string]any{"testFeatures": []string{hostedTestFeatureResults}}, nil
		case procListTestRuns:
			if req["pageToken"] == nil {
				return map[string]any{"runs": []any{
					run("r1", 24, nil),
					run("r2", 24, map[string]any{"dirty": true}),
					run("r3", 23, map[string]any{"ingestState": "TEST_RUN_INGEST_STATE_PENDING"}),
				}, "nextPageToken": "p2"}, nil
			}
			return map[string]any{"runs": []any{
				run("r4", 22, nil),
				run("r5", 22, map[string]any{"source": "TEST_RUN_SOURCE_CONFIRM"}),
				run("old", 1, nil), // 11-01: before the 7-day window
				run("older", 1, nil),
			}, "nextPageToken": "p3"}, nil
		case procGetTestRun:
			switch req["runId"] {
			case "r1":
				return map[string]any{
					"slowest":  []any{map[string]any{"test": slowKey("TestA"), "durationMs": "3000"}, map[string]any{"test": slowKey("TestA/sub"), "durationMs": "2900"}, map[string]any{"test": slowKey("TestB"), "durationMs": "500"}},
					"failures": []any{map[string]any{"test": slowKey("TestB/sub")}},
				}, nil
			case "r4":
				return map[string]any{"slowest": []any{map[string]any{"test": slowKey("TestA"), "durationMs": "1000"}, map[string]any{"test": slowKey("TestC"), "durationMs": "200"}}}, nil
			}
			return nil, fmt.Errorf("GetTestRun of %v: a run the list skipped was read", req["runId"])
		case procGetTest:
			switch req["testId"] {
			case "go:example.com/m/a:TestA":
				return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_HEALTHY"}, "outcomes": []any{
					map[string]any{"runId": "r1", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "3000", "at": slowAt(24)},
					map[string]any{"runId": "rx", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "2000", "at": slowAt(23)},
					map[string]any{"runId": "r4", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "1000", "at": slowAt(22)},
					map[string]any{"runId": "ry", "lane": "unit", "status": "TEST_CASE_STATUS_SKIP", "at": slowAt(22)},
					map[string]any{"runId": "old", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "99000", "at": slowAt(1)},
				}}, nil
			case "go:example.com/m/a:TestB":
				return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_FLAKY"}, "outcomes": []any{
					map[string]any{"runId": "r1", "lane": "unit", "status": "TEST_CASE_STATUS_FAIL", "durationMs": "500", "at": slowAt(24)},
				}}, nil
			}
			return nil, errors.New("unavailable: try later")
		}
		return nil, fmt.Errorf("unexpected %s", proc)
	}}
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return &slowRemote{client: fake, project: "shop", url: "https://cp.test"}, nil
	}

	doc, code := slowReport(t, "--since", "7d", "--lane", "unit")
	if code != exitOK || doc.Source != slowSourceControlPlane || doc.ControlPlane != "https://cp.test" || doc.Project != "shop" {
		t.Fatalf("exit %d: %+v", code, doc)
	}
	if doc.Runs != 2 || doc.Bounds != (testSlowBounds{MaxRuns: slowMaxRuns, SlowestPerRun: slowSlowestPerRun, MaxCandidates: slowMaxCandidates, OutcomesPerTest: slowOutcomesPerTest}) {
		t.Errorf("runs %d bounds %+v: want r1 and r4, and the bounds said", doc.Runs, doc.Bounds)
	}
	if lists := fake.reqs[procListTestRuns]; len(lists) != 2 || lists[0]["lane"] != "unit" || lists[1]["pageToken"] != "p2" || lists[0]["project"] != "shop" {
		t.Errorf("ListTestRuns requests %v: want two pages of lane unit, the second with the first's token, and none past the window", lists)
	}
	var names []string
	for _, r := range doc.Tests {
		names = append(names, r.ID.Name)
	}
	if got := strings.Join(names, ","); got != "TestA,TestB,TestC" {
		t.Fatalf("order %s, want TestA,TestB,TestC", got)
	}
	if a := doc.Tests[0]; a.Runs != 3 || a.MedianMS != 2000 || a.P90MS != 3000 || a.FlakeState != "healthy" || a.Sampled {
		t.Errorf("TestA %+v: want its three runs in the window from GetTest (not the skip, not the 99s run before it)", a)
	}
	if b := doc.Tests[1]; b.Failures != 1 || b.FlakeState != "flaky" || b.MedianMS != 500 {
		t.Errorf("TestB %+v: want one failure (its subtest's, counted once) and flaky", b)
	}
	if c := doc.Tests[2]; c.FlakeState != "unknown" || !c.Sampled || c.MedianMS != 200 {
		t.Errorf("TestC %+v: GetTest failed, so the run's time stands, sampled, state unknown", c)
	}
	if len(doc.Notes) != 1 || !strings.Contains(doc.Notes[0], "1 test(s) could not be read (GetTest)") {
		t.Errorf("notes %v", doc.Notes)
	}
}

// GetTest's outcomes may carry no duration (a control plane records none
// for a passing case): such an outcome is not a 0s run, and never replaces
// the times the runs measured. It still counts as a run seen, and its
// failures and the flake state still come from GetTest.
func TestTestReportSlowKeepsMeasuredTimesOverOutcomesWithout(t *testing.T) {
	slowProject(t)
	fake := &fakeSlowCaller{reply: func(proc string, req map[string]any) (any, error) {
		switch proc {
		case procDeployCapabilities:
			return map[string]any{"testFeatures": []string{hostedTestFeatureResults}}, nil
		case procListTestRuns:
			return map[string]any{"runs": []any{map[string]any{"runId": "r1", "lane": "unit", "source": "TEST_RUN_SOURCE_CI", "ingestState": "TEST_RUN_INGEST_STATE_INGESTED", "createdAt": slowAt(24)}}}, nil
		case procGetTestRun:
			return map[string]any{"slowest": []any{map[string]any{"test": slowKey("TestA"), "durationMs": "3000"}, map[string]any{"test": slowKey("TestB"), "durationMs": "800"}}}, nil
		case procGetTest:
			switch req["testId"] {
			case "go:example.com/m/a:TestA":
				return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_SUSPECTED"}, "outcomes": []any{
					map[string]any{"runId": "r1", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "at": slowAt(24)},
					map[string]any{"runId": "rx", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "0", "at": slowAt(23)},
					map[string]any{"runId": "rz", "lane": "unit", "status": "TEST_CASE_STATUS_FAIL", "durationMs": "9000", "at": slowAt(23)},
				}}, nil
			case "go:example.com/m/a:TestB":
				return map[string]any{"outcomes": []any{
					map[string]any{"runId": "r1", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "800", "at": slowAt(24)},
					map[string]any{"runId": "rx", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "600", "at": slowAt(23)},
				}}, nil
			}
		}
		return nil, fmt.Errorf("unexpected %s", proc)
	}}
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return &slowRemote{client: fake, project: "shop", url: "https://cp.test"}, nil
	}
	doc, code := slowReport(t, "--since", "7d")
	if code != exitOK || len(doc.Tests) != 2 {
		t.Fatalf("exit %d: %+v", code, doc)
	}
	for _, tc := range []struct {
		got         testSlowTest
		name        string
		runs, fails int
		median      int64
		sampled     bool
		state       string
	}{
		{doc.Tests[0], "TestA", 3, 1, 3000, true, "suspected"},
		{doc.Tests[1], "TestB", 2, 0, 700, false, "healthy"},
	} {
		g := tc.got
		if g.ID.Name != tc.name || g.Runs != tc.runs || g.Failures != tc.fails || g.MedianMS != tc.median || g.Sampled != tc.sampled || g.FlakeState != tc.state {
			t.Errorf("%s: %+v; want runs %d, failures %d, median %dms, sampled %v, %s", tc.name, g, tc.runs, tc.fails, tc.median, tc.sampled, tc.state)
		}
	}
}

func TestSlowStats(t *testing.T) {
	for _, c := range []struct {
		in             []int64
		med, p90, maxv int64
	}{
		{[]int64{5}, 5, 5, 5},
		{[]int64{4, 1}, 2, 4, 4},
		{[]int64{10, 1, 2, 3, 4, 5, 6, 7, 8, 9}, 5, 9, 10},
		{[]int64{3, 1, 2}, 2, 3, 3},
	} {
		med, p90, mx := slowStats(c.in)
		if med != c.med || p90 != c.p90 || mx != c.maxv {
			t.Errorf("slowStats(%v) = %d, %d, %d; want %d, %d, %d", c.in, med, p90, mx, c.med, c.p90, c.maxv)
		}
	}
}

// --slow --event asks ListTestRuns for the mark's runs and counts only runs
// that carry it: a control plane that predates the mark ignores the filter,
// and its unmarked runs are left out with a note, never counted as the
// mark's. The local record keeps no mark, so --event never falls back to it.
func TestTestReportSlowFiltersOnEvent(t *testing.T) {
	slowProject(t)
	ignoresFilter := false
	fake := &fakeSlowCaller{reply: func(proc string, req map[string]any) (any, error) {
		run := func(id, event string) map[string]any {
			r := map[string]any{"runId": id, "lane": "unit", "source": "TEST_RUN_SOURCE_CI", "ingestState": "TEST_RUN_INGEST_STATE_INGESTED", "createdAt": slowAt(24)}
			if event != "" {
				r["event"] = event
			}
			return r
		}
		switch proc {
		case procDeployCapabilities:
			return map[string]any{"testFeatures": []string{hostedTestFeatureResults}}, nil
		case procListTestRuns:
			if ignoresFilter {
				return map[string]any{"runs": []any{run("old1", ""), run("old2", "")}}, nil
			}
			if req["event"] != "release" {
				return nil, fmt.Errorf("ListTestRuns without the release filter: %v", req)
			}
			return map[string]any{"runs": []any{run("rel", "release")}}, nil
		case procGetTestRun:
			if req["runId"] != "rel" {
				return nil, fmt.Errorf("GetTestRun of %v: not a release run", req["runId"])
			}
			return map[string]any{"slowest": []any{map[string]any{"test": slowKey("TestA"), "durationMs": "4000"}}}, nil
		case procGetTest:
			return map[string]any{"flake": map[string]any{"state": "TEST_FLAKE_STATE_HEALTHY"}, "outcomes": []any{
				map[string]any{"runId": "rel", "lane": "unit", "status": "TEST_CASE_STATUS_PASS", "durationMs": "4000", "at": slowAt(24)},
			}}, nil
		}
		return nil, fmt.Errorf("unexpected %s", proc)
	}}
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return &slowRemote{client: fake, project: "shop", url: "https://cp.test"}, nil
	}

	doc, code := slowReport(t, "--event", "release")
	if code != exitOK || doc.Source != slowSourceControlPlane || doc.Event != "release" || doc.Runs != 1 {
		t.Fatalf("exit %d: %+v", code, doc)
	}
	if len(doc.Tests) != 1 || doc.Tests[0].ID.Name != "TestA" || doc.Tests[0].MedianMS != 4000 || len(doc.Notes) != 0 {
		t.Errorf("tests %+v notes %v: want TestA from the release run alone", doc.Tests, doc.Notes)
	}
	if lists := fake.reqs[procListTestRuns]; len(lists) != 1 || lists[0]["event"] != "release" {
		t.Errorf("ListTestRuns requests %v: want the release filter", lists)
	}
	out, code := trRun(t, newTestReportCmd(), "--slow", "--event", "release")
	if code != exitOK || !strings.Contains(out, "every lane, release runs") {
		t.Errorf("text (exit %d):\n%s", code, out)
	}

	// An older control plane answers every run, none marked.
	ignoresFilter = true
	doc, code = slowReport(t, "--event", "release")
	if code != exitOK || doc.Source != slowSourceControlPlane || doc.Runs != 0 || len(doc.Tests) != 0 {
		t.Fatalf("an older control plane: exit %d %+v; want no run counted, and never the local record", code, doc)
	}
	if len(doc.Notes) != 1 || !strings.Contains(doc.Notes[0], "2 run(s) in the window carry no release mark") {
		t.Errorf("notes %v: want the unmarked runs named", doc.Notes)
	}

	// No control plane to read: undetermined, not the local record's runs
	// of every mark.
	testSlowControlPlane = func(context.Context) (*slowRemote, error) {
		return nil, errors.New("this test declares no control plane")
	}
	if doc, code := slowReport(t, "--event", "release"); code != exitUndetermined || doc.Source == slowSourceLocal {
		t.Errorf("--event without a control plane: exit %d source %q", code, doc.Source)
	}
	for _, args := range [][]string{{"--slow", "--event", "release", "--source", "local"}, {"--slow", "--event", "nightly"}} {
		if _, code := trRun(t, newTestReportCmd(), args...); code == exitOK {
			t.Errorf("%v was accepted", args)
		}
	}
}
