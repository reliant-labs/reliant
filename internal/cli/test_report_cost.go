package cli

// `forge test report --cost`: where CI time goes. The lanes ranked by what
// they cost over a window (CPU time when every run recorded it, else wall
// time, never the two mixed), then the top-level tests by the time they
// took, then the "expensive, never caught anything" candidates: the rows
// among the most costly that together make 80% of the cost, with no real
// failure and no pull request failure in the window, each with what to do
// about it.
//
// Three sources answer it, in the order --slow reads them:
//
//   - a control plane that advertises "test-cost" (GetCapabilities
//     .test_features): one GetTestCost call, its rows as it ranked them;
//   - a control plane that records test runs but serves no GetTestCost: the
//     answer composed from ListTestRuns (each lane run's wall time, CPU time,
//     exit code and outcome) and GetTestRun (each run's failures with their
//     verdicts, and its 20 slowest tests), bounded like --slow, with GetTest
//     reading the listed tests' flake states;
//   - the local record (.forge/tests/runs/): capture.json's times and
//     resources, the results' durations, and the local flake states.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/testflakes"
	"github.com/reliant-labs/forge/internal/testlocal"
	"github.com/reliant-labs/forge/pkg/testreport"
)

// schemaTestCost is `forge test report --cost --json`'s document.
const schemaTestCost = "forge.test.cost/v1"

// procGetTestCost is the control plane's cost read, served where it
// advertises hostedTestFeatureCost.
const procGetTestCost = "controlplane.v1.TestsService/GetTestCost"

const (
	// costParetoShare is the share of the cost whose rows can be
	// candidates: the most costly rows that together make it.
	costParetoShare = 0.8
	// costMaxTop is GetTestCost's largest top.
	costMaxTop = 200

	costBasisCPU  = "cpu"
	costBasisWall = "wall"
)

// costHelp is --cost's part of `forge test report --help`.
const costHelp = `the lanes ranked by their cost a
day (CPU time when every lane run in the window recorded it, else wall time:
the document's cost_basis, never the two mixed), then the top-level tests by
their time a day, then the "expensive, never caught anything" candidates: the
most costly rows that together make 80% of the cost and failed neither
outside a pull request (a failure only ever classified a flake does not
count) nor in a pull request check in the window. Each candidate carries a
hint: for a lane, review it or move it to a nightly lane; for a test, delete
it or quarantine it (the exact ` + "`forge test quarantine add`" + ` command).
--since (default 30d), --lane, --event, --top (default 20, the length of each
list) and --source read as they do for --slow; --json prints a
` + schemaTestCost + ` document.

A control plane that serves the cost read ("test-cost" in its capabilities)
answers in one call (GetTestCost). One that records test runs without it is
read in --slow's bounded steps: at most 200 lane runs (ListTestRuns, newest
first; a lane run's wall time is its finish minus its start, its CPU time
its recorded resources), each run's failures and 20 slowest tests
(GetTestRun), and the flake state of the tests listed (GetTest, at most 50).
There, a test's time counts the runs it was among the 20 slowest of, and a
failure is a flake only when ingest classified it one (confirmed, host or
correlated); the notes say so. The local record reads every run in the
window, and a failure there is a flake when the test's flake state is
suspected, flaky or quarantined. --cost reads; it names no runs and takes
none of the report's other flags.`

// testCostDoc is forge.test.cost/v1: GetTestCostResponse in snake_case, with
// forge's head, where it was read and what was asked.
type testCostDoc struct {
	testreport.Head
	// Source is where the runs were read: control-plane or local.
	Source string `json:"source"`
	// ControlPlane is the control plane read, when it answered.
	ControlPlane string `json:"control_plane,omitempty"`
	Project      string `json:"project,omitempty"`
	// Composed says the control plane answered without GetTestCost: the
	// rows are composed from its run reads, within Bounds.
	Composed bool `json:"composed,omitempty"`
	// Since is the window's start; Window is --since as given.
	Since  time.Time `json:"since"`
	Window string    `json:"window"`
	Lane   string    `json:"lane,omitempty"`
	Event  string    `json:"event,omitempty"`
	Top    int       `json:"top"`
	// CostBasis is what the lanes are ranked by: cpu or wall.
	CostBasis string `json:"cost_basis"`
	// Lanes are the lanes, costliest a day first.
	Lanes []testCostLane `json:"lanes"`
	// Tests are the top-level tests, most time a day first. Their cost is
	// wall time: a test runner reports no per-test CPU.
	Tests  []testCostTest `json:"tests"`
	Totals testCostTotals `json:"totals"`
	// MinTestMS is the shortest test time counted (0: every one).
	MinTestMS int64 `json:"min_test_ms"`
	// Bounds are the composed reads' limits.
	Bounds *testCostBounds `json:"bounds,omitempty"`
	// Notes say what was not read, what a number means, or why the other
	// source did not answer.
	Notes []string `json:"notes,omitempty"`
}

// testCostStat is TestCostStat.
type testCostStat struct {
	TotalMS  int64 `json:"total_ms"`
	MedianMS int64 `json:"median_ms"`
	P90MS    int64 `json:"p90_ms"`
}

// testCostLane is TestLaneCost, with forge's hint.
type testCostLane struct {
	Project    string        `json:"project,omitempty"`
	Lane       string        `json:"lane"`
	Event      string        `json:"event,omitempty"`
	Runs       int64         `json:"runs"`
	RunsPerDay float64       `json:"runs_per_day"`
	Wall       testCostStat  `json:"wall"`
	CPU        *testCostStat `json:"cpu,omitempty"`
	CPURuns    int64         `json:"cpu_runs"`
	FailedRuns int64         `json:"failed_runs"`
	// RealFailedRuns failed outside a pull request check, not as a flake.
	RealFailedRuns int64 `json:"real_failed_runs"`
	// PRFailedRuns failed in a pull request check, not as a flake.
	PRFailedRuns      int64      `json:"pr_failed_runs"`
	FlakyRuns         int64      `json:"flaky_runs"`
	LastRealFailureAt *time.Time `json:"last_real_failure_at,omitempty"`
	Hosts             []string   `json:"hosts,omitempty"`
	CostShare         float64    `json:"cost_share"`
	CostBasis         string     `json:"cost_basis"`
	Candidate         bool       `json:"candidate"`
	NoTests           bool       `json:"no_tests,omitempty"`
	// Hint is what to do about a candidate.
	Hint string `json:"hint,omitempty"`
}

// testCostTest is TestCaseCost, with forge's hint.
type testCostTest struct {
	Test       testCostKey  `json:"test"`
	Project    string       `json:"project,omitempty"`
	Lanes      []string     `json:"lanes"`
	Runs       int64        `json:"runs"`
	RunsPerDay float64      `json:"runs_per_day"`
	Duration   testCostStat `json:"duration"`
	Failures   int64        `json:"failures"`
	// RealFailures failed outside a pull request check, not as a flake.
	RealFailures int64 `json:"real_failures"`
	// PRFailures failed in a pull request check, not as a flake.
	PRFailures int64 `json:"pr_failures"`
	// FlakeState is its flake state; "unknown" when it was not read.
	FlakeState        string     `json:"flake_state"`
	LastRealFailureAt *time.Time `json:"last_real_failure_at,omitempty"`
	CostShare         float64    `json:"cost_share"`
	Candidate         bool       `json:"candidate"`
	Hint              string     `json:"hint,omitempty"`
}

// testCostKey is TestKey.
type testCostKey struct {
	ID      string `json:"id"`
	Lang    string `json:"lang"`
	Package string `json:"package"`
	Name    string `json:"name"`
}

func costKey(id testreport.TestID) testCostKey {
	return testCostKey{ID: id.String(), Lang: string(id.Lang), Package: id.Package, Name: id.Name}
}

// testCostTotals is TestCostTotals.
type testCostTotals struct {
	Runs    int64 `json:"runs"`
	WallMS  int64 `json:"wall_ms"`
	CPUMS   int64 `json:"cpu_ms"`
	CPURuns int64 `json:"cpu_runs"`
	TestMS  int64 `json:"test_ms"`
}

// testCostBounds are the composed reads' limits.
type testCostBounds struct {
	MaxRuns int `json:"max_runs"`
	// RunsTruncated says the window held more runs than MaxRuns: the
	// oldest were not read.
	RunsTruncated bool `json:"runs_truncated"`
	SlowestPerRun int  `json:"slowest_per_run"`
	// MaxFlakeReads bounds the GetTest calls that read flake states.
	MaxFlakeReads int `json:"max_flake_reads"`
}

// costQuery is what --cost asks.
type costQuery struct {
	since  time.Time
	window time.Duration
	lane   string
	event  string
	top    int
	now    time.Time
}

// days is the window in days, the runs-a-day denominator.
func (q costQuery) days() float64 { return q.window.Hours() / 24 }

// runTestCost is `forge test report --cost`.
func runTestCost(cmd *cobra.Command, o testReportOptions) error {
	if len(o.sel.refs) > 0 || o.sel.commit != "" {
		return errors.New("--cost ranks every run in the window: name no runs and no --commit")
	}
	if o.slow {
		return errors.New("--cost and --slow are two reports: pass one")
	}
	for _, f := range []string{"base", "gate-json", "upload"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("--%s does not apply to --cost, which reads the runs and reports nothing about one commit", f)
		}
	}
	format := o.format
	if o.asJSON {
		format = "json"
	}
	if format != "text" && format != "json" {
		return fmt.Errorf("--cost prints text or --json, not --format %s", format)
	}
	window, err := testflakes.ParseStaleAfter(o.since)
	if err != nil {
		return fmt.Errorf("--since: %w", err)
	}
	if o.top < 1 {
		return fmt.Errorf("--top %d: list at least one row", o.top)
	}
	switch o.source {
	case slowSourceAuto, slowSourceLocal, slowSourceControlPlane:
	default:
		return fmt.Errorf("--source %q: use auto, control-plane or local", o.source)
	}
	event, err := parseTestEvent("--event", o.event)
	if err != nil {
		return err
	}
	source := o.source
	if event != "" {
		if source == slowSourceLocal {
			return errors.New("--event reads the control plane: the local record keeps no mark; drop --source local")
		}
		source = slowSourceControlPlane
	}

	ctx := cmd.Context()
	now := testSlowNow()
	doc := &testCostDoc{Head: testreport.Head{Schema: schemaTestCost}, Since: now.Add(-window).UTC(), Window: o.since, Lane: o.lane, Event: event, Top: o.top,
		CostBasis: costBasisWall, Lanes: []testCostLane{}, Tests: []testCostTest{}}
	q := costQuery{since: doc.Since, window: window, lane: o.lane, event: event, top: o.top, now: now}

	var answered bool
	if source != slowSourceLocal {
		answered, err = costFromControlPlane(ctx, doc, q, source == slowSourceControlPlane)
		if err != nil {
			return finishTestCost(cmd.OutOrStdout(), format, doc, err)
		}
	}
	if !answered {
		if err := costFromLocal(ctx, doc, q); err != nil {
			return finishTestCost(cmd.OutOrStdout(), format, doc, err)
		}
	}
	return finishTestCost(cmd.OutOrStdout(), format, doc, nil)
}

// finishTestCost writes the document (or its text) and exits as err says.
func finishTestCost(w io.Writer, format string, doc *testCostDoc, err error) error {
	if err != nil {
		doc.ExitCode, doc.Error = exitcode.Of(err), err.Error()
	}
	doc.OK = doc.ExitCode == exitOK
	if format == "json" {
		if werr := writeJSONDocument(w, doc); werr != nil {
			return werr
		}
	} else if err == nil {
		renderTestCost(w, doc)
	}
	if err != nil {
		return verdictErr(doc.ExitCode, doc.Error)
	}
	return nil
}

func renderTestCost(w io.Writer, doc *testCostDoc) {
	where := "the local record"
	if doc.Source == slowSourceControlPlane {
		where = doc.ControlPlane
	}
	lane := "every lane"
	if doc.Lane != "" {
		lane = "lane " + doc.Lane
	}
	if doc.Event != "" {
		lane += ", " + doc.Event + " runs"
	}
	head := "CI cost"
	if doc.Project != "" {
		head += " of " + doc.Project
	}
	t := doc.Totals
	fmt.Fprintf(w, "%s over %s (%s, since %s), from %s: %d lane run(s), wall %s", head, doc.Window, lane, doc.Since.Format("2006-01-02 15:04Z"), where, t.Runs, roundDuration(time.Duration(t.WallMS)*time.Millisecond))
	if t.CPURuns > 0 {
		fmt.Fprintf(w, ", cpu %s (%d of the runs recorded it)", roundDuration(time.Duration(t.CPUMS)*time.Millisecond), t.CPURuns)
	}
	fmt.Fprintln(w)

	days := costDays(doc)
	if len(doc.Lanes) == 0 {
		fmt.Fprintln(w, "No lane run in the window.")
	} else {
		fmt.Fprintf(w, "Lanes, by %s time a day:\n", doc.CostBasis)
		fmt.Fprintf(w, "  %-9s %6s %8s %-9s %-9s %5s %5s %5s %5s  %s\n", "a day", "share", "runs/day", "median", "p90", "fail", "real", "pr", "flaky", "lane")
		for _, l := range doc.Lanes {
			st := l.Wall
			if l.CostBasis == costBasisCPU && l.CPU != nil {
				st = *l.CPU
			}
			mark := ""
			if l.Candidate {
				mark = "  *"
			}
			name := l.Lane
			if l.Event != "" && doc.Event == "" {
				name += " (" + l.Event + ")"
			}
			fmt.Fprintf(w, "  %-9s %5.1f%% %8.1f %-9s %-9s %5d %5d %5d %5d  %s%s\n", slowDuration(perDay(st.TotalMS, days)), 100*l.CostShare, l.RunsPerDay,
				slowDuration(st.MedianMS), slowDuration(st.P90MS), l.FailedRuns, l.RealFailedRuns, l.PRFailedRuns, l.FlakyRuns, name, mark)
		}
	}
	if len(doc.Tests) == 0 {
		fmt.Fprintln(w, "No timed test in the window.")
	} else {
		fmt.Fprintln(w, "Tests, by wall time a day:")
		fmt.Fprintf(w, "  %-9s %6s %5s %-9s %-9s %5s %5s %5s  %-11s %s\n", "a day", "share", "runs", "median", "p90", "fail", "real", "pr", "flake", "test")
		for _, c := range doc.Tests {
			mark := ""
			if c.Candidate {
				mark = "  *"
			}
			fmt.Fprintf(w, "  %-9s %5.1f%% %5d %-9s %-9s %5d %5d %5d  %-11s %s [%s]%s\n", slowDuration(perDay(c.Duration.TotalMS, days)), 100*c.CostShare, c.Runs,
				slowDuration(c.Duration.MedianMS), slowDuration(c.Duration.P90MS), c.Failures, c.RealFailures, c.PRFailures, c.FlakeState, c.Test.ID, strings.Join(c.Lanes, ","), mark)
		}
	}
	var candidates []string
	for _, l := range doc.Lanes {
		if l.Candidate {
			candidates = append(candidates, fmt.Sprintf("lane %s (%.1f%% of the lanes' cost): %s", l.Lane, 100*l.CostShare, l.Hint))
		}
	}
	for _, c := range doc.Tests {
		if c.Candidate {
			candidates = append(candidates, fmt.Sprintf("%s (%.1f%% of the tests' time): %s", c.Test.ID, 100*c.CostShare, c.Hint))
		}
	}
	if len(candidates) > 0 {
		fmt.Fprintf(w, "Expensive, never caught anything (*: among the rows making %.0f%% of the cost, no real or pull request failure since %s):\n", 100*costParetoShare, doc.Since.Format("2006-01-02"))
		for _, c := range candidates {
			fmt.Fprintf(w, "  %s\n", c)
		}
	}
	if doc.Bounds != nil && doc.Bounds.RunsTruncated {
		fmt.Fprintf(w, "Note: the window holds more than %d lane runs; the newest %d were read\n", doc.Bounds.MaxRuns, doc.Bounds.MaxRuns)
	}
	for _, n := range doc.Notes {
		fmt.Fprintf(w, "Note: %s\n", n)
	}
}

// costDays is the window in days the document's rows were counted over.
func costDays(doc *testCostDoc) float64 {
	if w, err := testflakes.ParseStaleAfter(doc.Window); err == nil {
		return w.Hours() / 24
	}
	return testSlowNow().Sub(doc.Since).Hours() / 24
}

// perDay is ms spread over days.
func perDay(ms int64, days float64) int64 {
	if days <= 0 {
		return ms
	}
	return int64(float64(ms) / days)
}

// costRound is x to n decimals: the document's ratios stay readable.
func costRound(x float64, n int) float64 {
	p := math.Pow(10, float64(n))
	return math.Round(x*p) / p
}

// --- The rows, from runs: the composed control plane path and the local one ---

// costRun is one lane run as the cost counts it.
type costRun struct {
	lane  string
	event string
	host  string
	at    time.Time
	// wallMS is its finish minus its start; 0 when either is unknown.
	wallMS int64
	cpuMS  int64
	hasCPU bool
	failed bool
	// noTests is a lane with no test results by design: its red is real.
	noTests bool
	// failures are its failed top-level tests, true for one whose every
	// failure is a flake. Nil when they could not be read.
	failures map[testreport.TestID]bool
	// times are its top-level tests' durations.
	times map[testreport.TestID]int64
}

// failureKind is what a failure counts as: a flake, a pull request's, or
// real (outside a pull request check).
type failureKind int

const (
	failureReal failureKind = iota
	failurePR
	failureFlake
)

func (r *costRun) kind(flake bool) failureKind {
	switch {
	case flake:
		return failureFlake
	case r.event == testEventPR:
		return failurePR
	}
	return failureReal
}

// runKind is what the run's failure counts as: a flake when every test it
// failed failed as one (a no-tests lane's red never is).
func (r *costRun) runKind() failureKind {
	flake := !r.noTests && len(r.failures) > 0
	for _, f := range r.failures {
		flake = flake && f
	}
	return r.kind(flake)
}

// costLaneAgg gathers one lane's runs.
type costLaneAgg struct {
	lane                    string
	walls, cpus             []int64
	runs, cpuRuns           int64
	failed, real, pr, flaky int64
	lastReal                time.Time
	hosts                   map[string]bool
	noTests                 bool
}

// costTestAgg gathers one top-level test's runs.
type costTestAgg struct {
	id                 testreport.TestID
	lanes              map[string]bool
	durs               []int64
	failures, real, pr int64
	lastReal           time.Time
	state              string
}

// costRows turns the runs into the document's ranked rows, every one of
// them: lanes first, then tests. The flake states and the hints are the
// caller's; the lists are cut to --top after.
func costRows(doc *testCostDoc, runs []costRun, q costQuery) []*costTestAgg {
	lanes, tests := costAggregate(&doc.Totals, runs)
	// One basis for every lane: CPU only when every run recorded it.
	doc.CostBasis = costBasisWall
	if t := doc.Totals; t.Runs > 0 && t.CPURuns == t.Runs {
		doc.CostBasis = costBasisCPU
	}
	doc.Lanes = costLaneRows(doc, lanes, q)

	var ranked []*costTestAgg
	for _, a := range tests {
		if len(a.durs) > 0 {
			ranked = append(ranked, a)
		}
	}
	total := func(a *costTestAgg) int64 {
		var s int64
		for _, d := range a.durs {
			s += d
		}
		return s
	}
	slices.SortFunc(ranked, func(a, b *costTestAgg) int {
		return cmp.Or(cmp.Compare(total(b), total(a)), cmp.Compare(a.id.String(), b.id.String()))
	})
	return ranked
}

// costAggregate gathers the runs by lane and by top-level test, and counts
// them into t.
func costAggregate(t *testCostTotals, runs []costRun) (map[string]*costLaneAgg, map[testreport.TestID]*costTestAgg) {
	lanes := map[string]*costLaneAgg{}
	tests := map[testreport.TestID]*costTestAgg{}
	for i := range runs {
		r := &runs[i]
		l := lanes[r.lane]
		if l == nil {
			l = &costLaneAgg{lane: r.lane, hosts: map[string]bool{}, noTests: true}
			lanes[r.lane] = l
		}
		l.runs++
		t.Runs++
		l.noTests = l.noTests && r.noTests
		if r.wallMS > 0 {
			l.walls = append(l.walls, r.wallMS)
			t.WallMS += r.wallMS
		}
		if r.hasCPU {
			l.cpus = append(l.cpus, r.cpuMS)
			l.cpuRuns++
			t.CPURuns++
			t.CPUMS += r.cpuMS
		}
		if r.host != "" {
			l.hosts[r.host] = true
		}
		if r.failed {
			l.failed++
			switch r.runKind() {
			case failureFlake:
				l.flaky++
			case failurePR:
				l.pr++
			default:
				l.real++
				if r.at.After(l.lastReal) {
					l.lastReal = r.at
				}
			}
		}
		get := func(id testreport.TestID) *costTestAgg {
			a := tests[id]
			if a == nil {
				a = &costTestAgg{id: id, lanes: map[string]bool{}}
				tests[id] = a
			}
			return a
		}
		for id, ms := range r.times {
			a := get(id)
			a.lanes[r.lane] = true
			a.durs = append(a.durs, ms)
			t.TestMS += ms
		}
		for id, flake := range r.failures {
			a := get(id)
			a.failures++
			switch r.kind(flake) {
			case failurePR:
				a.pr++
			case failureReal:
				a.real++
				if r.at.After(a.lastReal) {
					a.lastReal = r.at
				}
			}
		}
	}
	return lanes, tests
}

// costLaneRows are the lanes as rows, costliest first, their shares and
// candidates over every one of them.
func costLaneRows(doc *testCostDoc, lanes map[string]*costLaneAgg, q costQuery) []testCostLane {
	days := q.days()
	var laneRows []testCostLane
	for _, l := range lanes {
		row := testCostLane{Project: doc.Project, Lane: l.lane, Event: q.event, Runs: l.runs, RunsPerDay: costRound(float64(l.runs)/days, 2), Wall: costStat(l.walls), CPURuns: l.cpuRuns,
			FailedRuns: l.failed, RealFailedRuns: l.real, PRFailedRuns: l.pr, FlakyRuns: l.flaky, CostBasis: doc.CostBasis, NoTests: l.noTests}
		if len(l.cpus) > 0 {
			st := costStat(l.cpus)
			row.CPU = &st
		}
		if !l.lastReal.IsZero() {
			at := l.lastReal.UTC()
			row.LastRealFailureAt = &at
		}
		for h := range l.hosts {
			row.Hosts = append(row.Hosts, h)
		}
		slices.Sort(row.Hosts)
		laneRows = append(laneRows, row)
	}
	laneCost := func(l testCostLane) int64 {
		if l.CostBasis == costBasisCPU && l.CPU != nil {
			return l.CPU.TotalMS
		}
		return l.Wall.TotalMS
	}
	slices.SortFunc(laneRows, func(a, b testCostLane) int {
		return cmp.Or(cmp.Compare(laneCost(b), laneCost(a)), cmp.Compare(a.Lane, b.Lane))
	})
	costs := make([]int64, len(laneRows))
	for i, l := range laneRows {
		costs[i] = laneCost(l)
	}
	shares, top := costPareto(costs)
	for i := range laneRows {
		l := &laneRows[i]
		l.CostShare = shares[i]
		l.Candidate = top[i] && l.RealFailedRuns == 0 && l.PRFailedRuns == 0
	}
	return laneRows
}

// costTestRows are the ranked tests as rows, their shares and candidates
// over every one of them, their states as read (state "" is unknown).
func costTestRows(doc *testCostDoc, ranked []*costTestAgg, q costQuery) []testCostTest {
	days := q.days()
	rows := make([]testCostTest, len(ranked))
	costs := make([]int64, len(ranked))
	for i, a := range ranked {
		lanes := make([]string, 0, len(a.lanes))
		for l := range a.lanes {
			lanes = append(lanes, l)
		}
		slices.Sort(lanes)
		state := a.state
		if state == "" {
			state = "unknown"
		}
		rows[i] = testCostTest{Test: costKey(a.id), Project: doc.Project, Lanes: lanes, Runs: int64(len(a.durs)), RunsPerDay: costRound(float64(len(a.durs))/days, 2),
			Duration: costStat(a.durs), Failures: a.failures, RealFailures: a.real, PRFailures: a.pr, FlakeState: state}
		if !a.lastReal.IsZero() {
			at := a.lastReal.UTC()
			rows[i].LastRealFailureAt = &at
		}
		costs[i] = rows[i].Duration.TotalMS
	}
	shares, top := costPareto(costs)
	for i := range rows {
		rows[i].CostShare = shares[i]
		rows[i].Candidate = top[i] && rows[i].RealFailures == 0 && rows[i].PRFailures == 0
	}
	return rows
}

// costPareto is each cost's share of their sum, and whether it is among
// the most costly that together make costParetoShare of it: costs sorted
// costliest first, a row is in while the rows before it make less.
func costPareto(costs []int64) (shares []float64, top []bool) {
	var sum int64
	for _, c := range costs {
		sum += c
	}
	shares, top = make([]float64, len(costs)), make([]bool, len(costs))
	if sum == 0 {
		return shares, top
	}
	var before int64
	for i, c := range costs {
		shares[i] = costRound(float64(c)/float64(sum), 4)
		top[i] = c > 0 && float64(before) < costParetoShare*float64(sum)
		before += c
	}
	return shares, top
}

// costStat is the total, median and p90 of durs.
func costStat(durs []int64) testCostStat {
	var s testCostStat
	for _, d := range durs {
		s.TotalMS += d
	}
	s.MedianMS, s.P90MS, _ = slowStats(durs)
	return s
}

// costHints writes each candidate's hint.
func costHints(doc *testCostDoc) {
	for i := range doc.Lanes {
		if doc.Lanes[i].Candidate {
			doc.Lanes[i].Hint = "review it or move it to a nightly lane"
		}
	}
	for i := range doc.Tests {
		c := &doc.Tests[i]
		if !c.Candidate {
			continue
		}
		switch {
		case c.FlakeState == string(testreport.StateQuarantined):
			c.Hint = "it is quarantined already: delete it"
		case c.Test.Lang == string(testreport.LangGo):
			c.Hint = fmt.Sprintf("delete it, or quarantine it: reliant forge test quarantine add %s --reason %q", c.Test.ID, "costly in CI, caught nothing in "+doc.Window)
		default:
			c.Hint = "delete it, or move it to a nightly lane (forge test quarantine takes Go tests only)"
		}
	}
}

// costTop cuts the lists to --top.
func costTop(doc *testCostDoc, top int) {
	doc.Lanes = doc.Lanes[:min(top, len(doc.Lanes))]
	doc.Tests = doc.Tests[:min(top, len(doc.Tests))]
}

// costFlakeStates are the local states a failure counts as a flake in.
var costFlakeStates = map[string]bool{
	string(testreport.StateSuspected):   true,
	string(testreport.StateFlaky):       true,
	string(testreport.StateQuarantined): true,
}

// costFromLocal ranks the local record's lane runs in the window.
func costFromLocal(ctx context.Context, doc *testCostDoc, q costQuery) error {
	root, err := testRecordRoot(ctx, "forge test report --cost")
	if err != nil {
		return err
	}
	doc.Source, doc.Composed, doc.Bounds, doc.MinTestMS = slowSourceLocal, false, nil, 0
	all, problems, err := testlocal.List(root)
	if err != nil {
		return err
	}
	doc.Notes = append(doc.Notes, problems...)
	records, warnings := testflakes.LoadRecord(root)
	doc.Notes = append(doc.Notes, warnings...)
	results := map[string]*testreport.Results{}
	for _, r := range records {
		results[r.ID+"\x00"+r.Lane] = r.Results
	}
	states := map[testreport.TestID]string{}
	flakes, fw := testflakes.ComputeFlakes(testflakes.FlakesOptions{Root: root, Now: q.now, States: allFlakeStates})
	doc.Notes = append(doc.Notes, fw...)
	for _, f := range flakes.Tests {
		states[f.ID] = string(f.State)
	}

	var runs []costRun
	for _, run := range all {
		for i := range run.Lanes {
			l := &run.Lanes[i]
			at := l.FinishedAt
			if at.IsZero() {
				at = run.CreatedAt
			}
			// A confirm lane reruns failures; a lane killed by a signal was
			// cancelled. Neither is the suite's cost.
			if l.Lane == testflakes.LaneConfirm || l.ExitCode > 128 || at.Before(q.since) || (q.lane != "" && l.Lane != q.lane) {
				continue
			}
			r := costRun{lane: l.Lane, host: run.Host, at: at, failed: l.ExitCode != 0, noTests: l.NoTests(), times: map[testreport.TestID]int64{}, failures: map[testreport.TestID]bool{}}
			if !l.StartedAt.IsZero() && l.FinishedAt.After(l.StartedAt) {
				r.wallMS = l.FinishedAt.Sub(l.StartedAt).Milliseconds()
			}
			if l.Resources != nil {
				r.cpuMS, r.hasCPU = l.Resources.CPUMS(), true
			}
			if res := results[run.ID+"\x00"+l.Lane]; res != nil {
				for _, c := range res.Cases {
					if c.ID.Name == "" || c.Status == testreport.StatusSkip {
						continue
					}
					top := c.ID.TopLevel()
					if c.Status == testreport.StatusFail {
						r.failures[top] = costFlakeStates[states[top]]
					}
					if top == c.ID {
						r.times[top] += c.DurationMS
					}
				}
			}
			runs = append(runs, r)
		}
	}
	ranked := costRows(doc, runs, q)
	for _, a := range ranked {
		a.state = cmp.Or(states[a.id], string(testreport.StateHealthy))
	}
	doc.Tests = costTestRows(doc, ranked, q)
	doc.Notes = append(doc.Notes, costBasisNote(doc), costOverlapNote(doc),
		"the local record keeps no run mark: no failure counts as a pull request's, and a failure is a flake when the test's local flake state is suspected, flaky or quarantined")
	doc.Notes = slices.DeleteFunc(doc.Notes, func(s string) bool { return s == "" })
	costHints(doc)
	costTop(doc, q.top)
	return nil
}

// costOverlapNote says why the tests' time can exceed the lanes': ""
// when it does not.
func costOverlapNote(doc *testCostDoc) string {
	if doc.Totals.TestMS <= doc.Totals.WallMS {
		return ""
	}
	return "the tests' time exceeds the lanes' wall time: packages and parallel tests run at once, so a test's share is of the tests' time, never of the lanes'"
}

// costBasisNote says why the lanes are ranked by wall time when some runs
// recorded CPU; "" otherwise.
func costBasisNote(doc *testCostDoc) string {
	t := doc.Totals
	if doc.CostBasis != costBasisWall || t.CPURuns == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d lane run(s) recorded CPU time: the lanes are ranked by wall time so the two are never mixed (a lane's cpu figures stand beside it)", t.CPURuns, t.Runs)
}

// --- The control plane ---

// hostedTestFeatureCost is GetCapabilities.test_features' "test-cost": the
// control plane serves GetTestCost.
const hostedTestFeatureCost = "test-cost"

// costFlakeVerdicts are the TestFlakeVerdicts a failure is a flake by: it
// passed on a rerun, it matched a host signature, or it was one of an infra
// event's failures.
var costFlakeVerdicts = map[string]bool{
	"TEST_FLAKE_VERDICT_CONFIRMED":  true,
	"TEST_FLAKE_VERDICT_HOST":       true,
	"TEST_FLAKE_VERDICT_CORRELATED": true,
}

// costFromControlPlane answers from the project's control plane: one
// GetTestCost call where it serves one, else composed from its run reads.
// It answers false (with a note) when the control plane cannot answer and
// the local record should; required makes that an error instead.
func costFromControlPlane(ctx context.Context, doc *testCostDoc, q costQuery, required bool) (bool, error) {
	pass := func(why string) (bool, error) {
		if required {
			return false, undeterminedf("--source control-plane: %s", why)
		}
		doc.Notes = append(doc.Notes, "the control plane was not read: "+why)
		return false, nil
	}
	remote, err := testSlowControlPlane(ctx)
	if err != nil {
		if required && exitcode.Of(err) == exitRefused {
			return false, err
		}
		return pass(firstLine(err.Error()))
	}
	features, err := hostedTestFeatures(ctx, remote.client)
	if err != nil {
		return pass(fmt.Sprintf("could not ask %s whether it records test runs: %v", remote.url, firstLine(err.Error())))
	}
	if !containsString(features, hostedTestFeatureResults) {
		return pass(hostedTestsNotStoredMsg + " (" + remote.url + ")")
	}
	if containsString(features, hostedTestFeatureCost) {
		err := costFromServer(ctx, doc, remote, q)
		switch {
		case err == nil:
			return true, nil
		case !hostedUnimplemented(err):
			return pass(fmt.Sprintf("GetTestCost on %s: %v", remote.url, firstLine(err.Error())))
		}
		doc.Notes = append(doc.Notes, fmt.Sprintf("%s advertises test-cost but does not serve GetTestCost", remote.url))
	}
	return costComposed(ctx, doc, remote, q, pass)
}

// wireTestCostStat is TestCostStat.
type wireTestCostStat struct {
	TotalMS  wireInt64 `json:"totalMs"`
	MedianMS wireInt64 `json:"medianMs"`
	P90MS    wireInt64 `json:"p90Ms"`
}

func (s *wireTestCostStat) stat() testCostStat {
	if s == nil {
		return testCostStat{}
	}
	return testCostStat{TotalMS: s.TotalMS.Int64(), MedianMS: s.MedianMS.Int64(), P90MS: s.P90MS.Int64()}
}

// wireGetTestCostResponse is GetTestCostResponse.
type wireGetTestCostResponse struct {
	Since time.Time `json:"since"`
	Lanes []struct {
		Project           string            `json:"project"`
		Lane              string            `json:"lane"`
		Event             string            `json:"event"`
		Runs              wireInt64         `json:"runs"`
		RunsPerDay        float64           `json:"runsPerDay"`
		Wall              *wireTestCostStat `json:"wall"`
		CPU               *wireTestCostStat `json:"cpu"`
		CPURuns           wireInt64         `json:"cpuRuns"`
		FailedRuns        wireInt64         `json:"failedRuns"`
		RealFailedRuns    wireInt64         `json:"realFailedRuns"`
		FlakyRuns         wireInt64         `json:"flakyRuns"`
		LastRealFailureAt *time.Time        `json:"lastRealFailureAt"`
		Hosts             []string          `json:"hosts"`
		CostShare         float64           `json:"costShare"`
		CostBasis         string            `json:"costBasis"`
		Candidate         bool              `json:"candidate"`
		NoTests           bool              `json:"noTests"`
		PRFailedRuns      wireInt64         `json:"prFailedRuns"`
	} `json:"lanes"`
	Tests []struct {
		Test              wireTestKey       `json:"test"`
		Project           string            `json:"project"`
		Lanes             []string          `json:"lanes"`
		Runs              wireInt64         `json:"runs"`
		RunsPerDay        float64           `json:"runsPerDay"`
		Duration          *wireTestCostStat `json:"duration"`
		Failures          wireInt64         `json:"failures"`
		RealFailures      wireInt64         `json:"realFailures"`
		FlakeState        string            `json:"flakeState"`
		LastRealFailureAt *time.Time        `json:"lastRealFailureAt"`
		CostShare         float64           `json:"costShare"`
		Candidate         bool              `json:"candidate"`
		PRFailures        wireInt64         `json:"prFailures"`
	} `json:"tests"`
	Totals struct {
		Runs    wireInt64 `json:"runs"`
		WallMS  wireInt64 `json:"wallMs"`
		CPUMS   wireInt64 `json:"cpuMs"`
		CPURuns wireInt64 `json:"cpuRuns"`
		TestMS  wireInt64 `json:"testMs"`
	} `json:"totals"`
	MinTestMS wireInt64 `json:"minTestMs"`
	Notes     []string  `json:"notes"`
}

// costFromServer is one GetTestCost call, its rows as the server ranked
// and judged them.
func costFromServer(ctx context.Context, doc *testCostDoc, remote *slowRemote, q costQuery) error {
	req := map[string]any{"project": remote.project, "window": fmt.Sprintf("%ds", int64(q.window/time.Second)), "top": min(q.top, costMaxTop)}
	if q.lane != "" {
		req["lane"] = q.lane
	}
	if q.event != "" {
		req["event"] = q.event
	}
	var resp wireGetTestCostResponse
	if err := remote.client.Call(ctx, procGetTestCost, req, &resp); err != nil {
		return err
	}
	if resp.Totals.Runs.Int64() == 0 {
		return undeterminedf("%s holds no ingested clean run of %s in the window", remote.url, remote.project)
	}
	doc.Source, doc.ControlPlane, doc.Project = slowSourceControlPlane, remote.url, remote.project
	if !resp.Since.IsZero() {
		doc.Since = resp.Since.UTC()
	}
	doc.Lanes, doc.Tests = []testCostLane{}, []testCostTest{}
	doc.CostBasis = costBasisWall
	for _, l := range resp.Lanes {
		row := testCostLane{Project: l.Project, Lane: l.Lane, Event: l.Event, Runs: l.Runs.Int64(), RunsPerDay: l.RunsPerDay, Wall: l.Wall.stat(), CPURuns: l.CPURuns.Int64(),
			FailedRuns: l.FailedRuns.Int64(), RealFailedRuns: l.RealFailedRuns.Int64(), PRFailedRuns: l.PRFailedRuns.Int64(), FlakyRuns: l.FlakyRuns.Int64(),
			LastRealFailureAt: l.LastRealFailureAt, Hosts: l.Hosts, CostShare: l.CostShare, CostBasis: cmp.Or(l.CostBasis, costBasisWall), Candidate: l.Candidate, NoTests: l.NoTests}
		if l.CPU != nil {
			st := l.CPU.stat()
			row.CPU = &st
		}
		if row.CostBasis == costBasisCPU {
			doc.CostBasis = costBasisCPU
		}
		doc.Lanes = append(doc.Lanes, row)
	}
	for _, c := range resp.Tests {
		id, ok := c.Test.testID()
		if !ok {
			continue
		}
		doc.Tests = append(doc.Tests, testCostTest{Test: costKey(id), Project: c.Project, Lanes: c.Lanes, Runs: c.Runs.Int64(), RunsPerDay: c.RunsPerDay, Duration: c.Duration.stat(),
			Failures: c.Failures.Int64(), RealFailures: c.RealFailures.Int64(), PRFailures: c.PRFailures.Int64(), FlakeState: slowFlakeState(c.FlakeState),
			LastRealFailureAt: c.LastRealFailureAt, CostShare: c.CostShare, Candidate: c.Candidate})
	}
	t := resp.Totals
	doc.Totals = testCostTotals{Runs: t.Runs.Int64(), WallMS: t.WallMS.Int64(), CPUMS: t.CPUMS.Int64(), CPURuns: t.CPURuns.Int64(), TestMS: t.TestMS.Int64()}
	doc.MinTestMS = resp.MinTestMS.Int64()
	doc.Notes = append(doc.Notes, resp.Notes...)
	costHints(doc)
	costTop(doc, q.top)
	return nil
}

// costComposed composes the answer from ListTestRuns and GetTestRun, as
// --slow does, for a control plane that serves no GetTestCost.
func costComposed(ctx context.Context, doc *testCostDoc, remote *slowRemote, q costQuery, pass func(string) (bool, error)) (bool, error) {
	runs, truncated, unmarked, err := slowListRuns(ctx, remote, slowQuery{since: q.since, lane: q.lane, event: q.event, top: q.top, now: q.now})
	if unmarked > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d run(s) in the window carry no %s mark and are not counted: %s may predate the run mark (TestRunSummary.event) and ignore --event", unmarked, q.event, remote.url))
	}
	switch {
	case hostedUnimplemented(err):
		return pass(hostedTestsNotStoredMsg + " (" + remote.url + ")")
	case err != nil:
		return pass(fmt.Sprintf("ListTestRuns on %s: %v", remote.url, firstLine(err.Error())))
	case len(runs) == 0:
		return pass(fmt.Sprintf("%s holds no ingested clean run of %s in the window", remote.url, remote.project))
	}
	doc.Source, doc.ControlPlane, doc.Project, doc.Composed, doc.MinTestMS = slowSourceControlPlane, remote.url, remote.project, true, 0
	doc.Bounds = &testCostBounds{MaxRuns: slowMaxRuns, RunsTruncated: truncated, SlowestPerRun: slowSlowestPerRun, MaxFlakeReads: slowMaxCandidates}

	cruns := make([]costRun, len(runs))
	var mu sync.Mutex
	var unread, untimed, prRuns int
	for i, r := range runs {
		c := costRun{lane: r.Lane, event: r.Event, host: r.Host, at: r.CreatedAt, noTests: r.NoTests,
			failed: r.ExitCode != 0 || r.Outcome == "TEST_RUN_OUTCOME_FAILED"}
		if !r.StartedAt.IsZero() && r.FinishedAt.After(r.StartedAt) {
			c.wallMS = r.FinishedAt.Sub(r.StartedAt).Milliseconds()
		} else {
			untimed++
		}
		if r.Resources != nil {
			c.cpuMS, c.hasCPU = r.Resources.CPUUserMS.Int64()+r.Resources.CPUSystemMS.Int64(), true
		}
		if r.Event == testEventPR {
			prRuns++
		}
		cruns[i] = c
	}
	slowEach(len(runs), func(i int) {
		var resp wireGetTestRunResponse
		err := remote.client.Call(ctx, procGetTestRun, map[string]any{"project": remote.project, "runId": runs[i].RunID}, &resp)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			unread++
			return
		}
		c := &cruns[i]
		c.failures, c.times = map[testreport.TestID]bool{}, map[testreport.TestID]int64{}
		for _, f := range resp.Failures {
			id, ok := f.Test.testID()
			if !ok || id.Name == "" {
				continue
			}
			top := id.TopLevel()
			flake, seen := c.failures[top]
			// A test is a flake in this run only when every one of its
			// failures (a subtest's included) was classified one.
			c.failures[top] = costFlakeVerdicts[f.Verdict] && (!seen || flake)
		}
		for _, s := range resp.Slowest {
			id, ok := s.Test.testID()
			if !ok || id.Name == "" || id.TopLevel() != id {
				continue
			}
			c.times[id] += int64(s.DurationMS)
		}
	})
	if unread > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d of %d run(s) could not be read (GetTestRun): their lane cost is counted, their tests are not, and a red one counts as a real failure", unread, len(runs)))
	}
	if untimed > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d of %d run(s) carry no start or finish time and add no wall time", untimed, len(runs)))
	}

	ranked := costRows(doc, cruns, q)
	// The listed tests' flake states, at most slowMaxCandidates reads.
	read := ranked[:min(q.top, slowMaxCandidates, len(ranked))]
	var unstated int
	slowEach(len(read), func(i int) {
		var resp wireGetTestResponse
		err := remote.client.Call(ctx, procGetTest, map[string]any{"project": remote.project, "testId": read[i].id.String()}, &resp)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			unstated++
			return
		}
		read[i].state = slowFlakeState(resp.Flake.State)
	})
	if unstated > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d test(s) could not be read (GetTest): their flake state is unknown", unstated))
	}
	doc.Tests = costTestRows(doc, ranked, q)

	doc.Notes = append(doc.Notes,
		fmt.Sprintf("composed from ListTestRuns and GetTestRun: %s serves no GetTestCost, so a test's time counts only the runs it was among the %d slowest of", remote.url, slowSlowestPerRun),
		"real or flaky is known only from ingest's classification: a failure is a flake when its verdict is confirmed, host or correlated, and an unclassified one counts as a catch; flake_state is the test's state now")
	if prRuns > 0 {
		doc.Notes = append(doc.Notes, "a pull request check's run names no pull request: a failure a pull request then fixed is not told apart from one where it changed behaviour and updated the test")
	}
	for _, n := range []string{costBasisNote(doc), costOverlapNote(doc)} {
		if n != "" {
			doc.Notes = append(doc.Notes, n)
		}
	}
	costHints(doc)
	costTop(doc, q.top)
	return true, nil
}
