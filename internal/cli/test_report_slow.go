package cli

// `forge test report --slow`: the slowest top-level tests over a window, with
// how many runs they were seen in, their median and p90 time, their failures
// in the window and their flake state. It reads the project's control plane
// when this machine is signed in to it and it records test runs (every gate
// and CI lane uploads there), else the local record (.forge/tests/runs/).
//
// The control plane has no "slow tests" rpc; this composes the reads it has,
// each bounded:
//
//   - ListTestRuns, newest first, paged until a run older than the window
//     (it takes no time filter), at most slowMaxRuns runs;
//   - GetTestRun of each, whose `slowest` (its 20 slowest cases) names the
//     candidates and whose `failures` count each test's failures exactly;
//   - GetTest of the slowMaxCandidates slowest candidates, whose outcomes
//     (the test's newest 50 runs, each with its duration) give the runs seen,
//     the median and the p90, and whose flake record the state.
//
// A test that is never among a run's 20 slowest is not ranked, which a
// ranking of the slowest does not need. A test with more than 50 runs in the
// window is measured over its newest 50 (`sampled` in --json).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/testflakes"
	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/testreport"
)

// schemaTestSlow is `forge test report --slow --json`'s document.
const schemaTestSlow = "forge.test.slow/v1"

// The --source values.
const (
	slowSourceAuto         = "auto"
	slowSourceLocal        = "local"
	slowSourceControlPlane = "control-plane"
)

// The control plane reads' bounds.
const (
	// slowMaxRuns bounds the lane runs read (one GetTestRun each).
	slowMaxRuns = 200
	// slowRunPage is ListTestRuns' page size; slowMaxPages bounds the pages,
	// which matters when most runs in the window are skipped (dirty, a
	// confirm rerun, not ingested).
	slowRunPage  = 200
	slowMaxPages = 10
	// slowSlowestPerRun is how many cases GetTestRun's `slowest` holds.
	slowSlowestPerRun = 20
	// slowMaxCandidates bounds the GetTest calls.
	slowMaxCandidates = 50
	// slowOutcomesPerTest is how many runs GetTest's `outcomes` holds.
	slowOutcomesPerTest = 50
	// slowParallel is how many reads are in flight at once.
	slowParallel = 8
)

// slowHelp is --slow's part of `forge test report --help`.
const slowHelp = `the runs seen, median, p90 and
longest time of each, its failures in the window and its flake state
(healthy, suspected, flaky, quarantined, fixed, removed). --since (default
30d) is the window, --lane keeps one lane's runs, --event main|release|pr|local
keeps the runs uploaded with that mark, --top (default 20) is the list's
length, --json prints a ` + schemaTestSlow + ` document.

The runs come from the project's control plane when this machine is signed
in to it and it records test runs, else from the local record
(.forge/tests/runs/, every run in the window); --source local|control-plane
picks one, and the document's "source" says which answered. The control plane
is read in bounded steps: at most 200 lane runs (ListTestRuns, newest first),
each run's 20 slowest tests as candidates (GetTestRun), and the 50 slowest
candidates measured over their newest 50 runs (GetTest). The bounds are in
--json's "bounds"; a test measured over fewer runs than it had is "sampled".
--event reads the control plane only (the local record keeps no mark), and
needs one that records the mark (TestRunSummary.event): an older one ignores
the filter, so its runs, which carry no mark, are not counted, and a note says
so. A test's times are of its runs of every mark: GetTest takes no filter.
--slow reads; it names no runs and takes none of the report's other flags.`

// testSlowDoc is forge.test.slow/v1.
type testSlowDoc struct {
	testreport.Head
	// Source is where the runs were read: control-plane or local.
	Source string `json:"source"`
	// ControlPlane is the control plane read, when it answered.
	ControlPlane string `json:"control_plane,omitempty"`
	Project      string `json:"project,omitempty"`
	// Since is the window's start; Window is --since as given.
	Since  time.Time `json:"since"`
	Window string    `json:"window"`
	Lane   string    `json:"lane,omitempty"`
	// Event is --event: only the runs uploaded with this mark.
	Event string `json:"event,omitempty"`
	Top   int    `json:"top"`
	// Runs is how many lane runs in the window were read.
	Runs   int            `json:"runs"`
	Bounds testSlowBounds `json:"bounds"`
	// Tests are the slowest top-level tests, slowest median first.
	Tests []testSlowTest `json:"tests"`
	// Notes say what was not read, or why the other source did not answer.
	Notes []string `json:"notes,omitempty"`
}

// testSlowBounds are the limits the reads kept to. Zero is no limit (the
// local record reads every run in the window).
type testSlowBounds struct {
	MaxRuns int `json:"max_runs"`
	// RunsTruncated says the window held more runs than MaxRuns: the
	// oldest were not read.
	RunsTruncated   bool `json:"runs_truncated"`
	SlowestPerRun   int  `json:"slowest_per_run"`
	MaxCandidates   int  `json:"max_candidates"`
	OutcomesPerTest int  `json:"outcomes_per_test"`
}

// testSlowTest is one test's row.
type testSlowTest struct {
	ID testreport.TestID `json:"id"`
	// Lanes are the lanes it was seen in, sorted.
	Lanes []string `json:"lanes"`
	// Runs is how many runs it was timed in (skips are not counted).
	Runs     int   `json:"runs"`
	MedianMS int64 `json:"median_ms"`
	P90MS    int64 `json:"p90_ms"`
	MaxMS    int64 `json:"max_ms"`
	// Failures counts runs in the window it failed in.
	Failures int `json:"failures"`
	// FlakeState is its flake state; "unknown" when it could not be read.
	FlakeState string `json:"flake_state"`
	// Sampled says the times are of fewer runs than it had in the window.
	Sampled bool `json:"sampled,omitempty"`
}

// runTestSlow is `forge test report --slow`.
func runTestSlow(cmd *cobra.Command, o testReportOptions) error {
	if len(o.sel.refs) > 0 || o.sel.commit != "" {
		return errors.New("--slow ranks every run in the window: name no runs and no --commit")
	}
	for _, f := range []string{"base", "gate-json", "upload"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("--%s does not apply to --slow, which reads the runs and reports nothing about one commit", f)
		}
	}
	format := o.format
	if o.asJSON {
		format = "json"
	}
	if format != "text" && format != "json" {
		return fmt.Errorf("--slow prints text or --json, not --format %s", format)
	}
	window, err := testflakes.ParseStaleAfter(o.since)
	if err != nil {
		return fmt.Errorf("--since: %w", err)
	}
	if o.top < 1 {
		return fmt.Errorf("--top %d: list at least one test", o.top)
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
		// The local record keeps no mark: an answer from it would be
		// every run's, not the mark's.
		if source == slowSourceLocal {
			return errors.New("--event reads the control plane: the local record keeps no mark; drop --source local")
		}
		source = slowSourceControlPlane
	}

	ctx := cmd.Context()
	now := testSlowNow()
	doc := &testSlowDoc{Head: testreport.Head{Schema: schemaTestSlow}, Since: now.Add(-window).UTC(), Window: o.since, Lane: o.lane, Event: event, Top: o.top, Tests: []testSlowTest{}}
	q := slowQuery{since: doc.Since, lane: o.lane, event: event, top: o.top, now: now}

	var answered bool
	if source != slowSourceLocal {
		answered, err = slowFromControlPlane(ctx, doc, q, source == slowSourceControlPlane)
		if err != nil {
			return finishTestSlow(cmd.OutOrStdout(), format, doc, err)
		}
	}
	if !answered {
		if err := slowFromLocal(ctx, doc, q); err != nil {
			return finishTestSlow(cmd.OutOrStdout(), format, doc, err)
		}
	}
	return finishTestSlow(cmd.OutOrStdout(), format, doc, nil)
}

// testSlowNow is the clock --slow measures its window from. A seam.
var testSlowNow = time.Now

// slowQuery is what --slow asks.
type slowQuery struct {
	since time.Time
	lane  string
	// event keeps the runs uploaded with this mark; "" keeps every run.
	event string
	top   int
	now   time.Time
}

// finishTestSlow writes the document (or its text) and exits as err says.
func finishTestSlow(w io.Writer, format string, doc *testSlowDoc, err error) error {
	if err != nil {
		doc.ExitCode, doc.Error = exitcode.Of(err), err.Error()
	}
	doc.OK = doc.ExitCode == exitOK
	if format == "json" {
		if werr := writeJSONDocument(w, doc); werr != nil {
			return werr
		}
	} else if err == nil {
		renderTestSlow(w, doc)
	}
	if err != nil {
		return verdictErr(doc.ExitCode, doc.Error)
	}
	return nil
}

func renderTestSlow(w io.Writer, doc *testSlowDoc) {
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
	head := "Slowest tests"
	if doc.Project != "" {
		head += " of " + doc.Project
	}
	fmt.Fprintf(w, "%s over %s (%s, since %s), from %s: %d lane run(s)\n", head, doc.Window, lane, doc.Since.Format("2006-01-02 15:04Z"), where, doc.Runs)
	if len(doc.Tests) == 0 {
		fmt.Fprintln(w, "No timed test in the window.")
	} else {
		fmt.Fprintf(w, "  %-9s %-9s %-9s %5s %5s  %-11s %s\n", "median", "p90", "max", "runs", "fail", "flake", "test")
		for _, t := range doc.Tests {
			sampled := ""
			if t.Sampled {
				sampled = " (newest runs only)"
			}
			fmt.Fprintf(w, "  %-9s %-9s %-9s %5d %5d  %-11s %s [%s]%s\n", slowDuration(t.MedianMS), slowDuration(t.P90MS), slowDuration(t.MaxMS),
				t.Runs, t.Failures, t.FlakeState, t.ID, strings.Join(t.Lanes, ","), sampled)
		}
	}
	if doc.Bounds.RunsTruncated {
		fmt.Fprintf(w, "Note: the window holds more than %d lane runs; the newest %d were read\n", doc.Bounds.MaxRuns, doc.Bounds.MaxRuns)
	}
	for _, n := range doc.Notes {
		fmt.Fprintf(w, "Note: %s\n", n)
	}
}

func slowDuration(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	if d >= time.Second {
		d = d.Round(100 * time.Millisecond)
	}
	return d.String()
}

// slowAgg gathers one top-level test's times across runs.
type slowAgg struct {
	id       testreport.TestID
	lanes    map[string]bool
	durs     []int64
	failures int
	state    string
	sampled  bool
	// seen is how many runs it was seen in when more than durs times
	// (GetTest's outcomes, some without a duration); 0 is len(durs).
	seen int
}

// slowTable keys the aggregates by test.
type slowTable map[testreport.TestID]*slowAgg

func (t slowTable) get(id testreport.TestID) *slowAgg {
	a := t[id]
	if a == nil {
		a = &slowAgg{id: id, lanes: map[string]bool{}}
		t[id] = a
	}
	return a
}

// ranked are the aggregates with at least one time, slowest median first.
func (t slowTable) ranked() []testSlowTest {
	var out []testSlowTest
	for _, a := range t {
		if len(a.durs) == 0 {
			continue
		}
		med, p90, mx := slowStats(a.durs)
		lanes := make([]string, 0, len(a.lanes))
		for l := range a.lanes {
			lanes = append(lanes, l)
		}
		slices.Sort(lanes)
		state := a.state
		if state == "" {
			state = string(testreport.StateHealthy)
		}
		out = append(out, testSlowTest{ID: a.id, Lanes: lanes, Runs: max(a.seen, len(a.durs)), MedianMS: med, P90MS: p90, MaxMS: mx, Failures: a.failures, FlakeState: state, Sampled: a.sampled})
	}
	slices.SortFunc(out, func(a, b testSlowTest) int {
		return cmp.Or(cmp.Compare(b.MedianMS, a.MedianMS), cmp.Compare(b.P90MS, a.P90MS), cmp.Compare(a.ID.String(), b.ID.String()))
	})
	return out
}

// slowStats is the median (the mean of the middle two of an even count),
// the nearest-rank p90 and the maximum of durs.
func slowStats(durs []int64) (median, p90, maximum int64) {
	s := slices.Clone(durs)
	slices.Sort(s)
	n := len(s)
	if n == 0 {
		return 0, 0, 0
	}
	median = s[n/2]
	if n%2 == 0 {
		median = (s[n/2-1] + s[n/2]) / 2
	}
	rank := (9*n + 9) / 10 // ceil(0.9n)
	return median, s[rank-1], s[n-1]
}

// slowFromLocal ranks the local record's runs in the window.
func slowFromLocal(ctx context.Context, doc *testSlowDoc, q slowQuery) error {
	root, err := testRecordRoot(ctx, "forge test report --slow")
	if err != nil {
		return err
	}
	doc.Source = slowSourceLocal
	doc.Bounds = testSlowBounds{}
	runs, warnings := testflakes.LoadRecord(root)
	doc.Notes = append(doc.Notes, warnings...)
	table := slowTable{}
	for _, r := range runs {
		// A confirm lane reruns failures, and its ":source" records are a
		// red run's failures re-read: neither times the suite.
		if r.Lane == testflakes.LaneConfirm || strings.HasSuffix(r.ID, ":source") || r.At.Before(q.since) {
			continue
		}
		if q.lane != "" && r.Lane != q.lane {
			continue
		}
		doc.Runs++
		for _, c := range r.Results.Cases {
			if c.ID.Name == "" || c.ID.TopLevel() != c.ID || c.Status == testreport.StatusSkip {
				continue
			}
			a := table.get(c.ID)
			a.lanes[r.Lane] = true
			a.durs = append(a.durs, c.DurationMS)
			if c.Status == testreport.StatusFail {
				a.failures++
			}
		}
	}
	flakes, fw := testflakes.ComputeFlakes(testflakes.FlakesOptions{Root: root, Now: q.now, States: allFlakeStates})
	doc.Notes = append(doc.Notes, fw...)
	for _, f := range flakes.Tests {
		if a := table[f.ID]; a != nil {
			a.state = string(f.State)
		}
	}
	tests := table.ranked()
	doc.Tests = tests[:min(q.top, len(tests))]
	return nil
}

// --- The control plane ---

// The TestsService reads --slow composes (and --cost, without GetTestCost).
const (
	procListTestRuns = "controlplane.v1.TestsService/ListTestRuns"
	procGetTestRun   = "controlplane.v1.TestsService/GetTestRun"
	procGetTest      = "controlplane.v1.TestsService/GetTest"
)

// slowRemote is the control plane --slow reads, and the project on it.
type slowRemote struct {
	client  cloudCaller
	project string
	url     string
}

// testSlowControlPlane opens the project's control plane for reading test
// runs. A seam: tests point it at a fake.
var testSlowControlPlane = projectTestReader

// projectTestReader is the client of the control plane this project's test
// runs are recorded on (the upload's), with this machine's credential,
// declared for tests:read so a session is elevated for it before the first
// read (a session's login scopes do not carry it).
func projectTestReader(ctx context.Context) (*slowRemote, error) {
	decl, err := testUploadControlPlane(ctx)
	if err != nil {
		return nil, err
	}
	ep, err := cloud.ResolveEndpoint("", decl)
	if err != nil {
		return nil, err
	}
	project := hostedProjectName()
	if project == "" {
		return nil, errors.New("no project name (forge.yaml `name`) to read the runs of")
	}
	ep.ProjectName = project
	cred, err := cloud.ResolveCredential("", ep)
	if err != nil {
		return nil, &exitCodeError{code: exitRefused, msg: fmt.Sprintf("not signed in to %s (%v)", ep.URL, firstLine(err.Error()))}
	}
	client := cloud.NewClient(ep, cred)
	client.DeclareScope(string(accesstoken.ScopeTestsRead), procListTestRuns, procGetTestRun, procGetTest, procGetTestCost)
	return &slowRemote{client: client, project: project, url: ep.URL}, nil
}

// wireTestKey is TestKey.
type wireTestKey struct {
	ID      string `json:"id"`
	Lang    string `json:"lang"`
	Package string `json:"package"`
	Name    string `json:"name"`
}

// testID is the key as forge's id; ok is false for one forge cannot read.
func (k wireTestKey) testID() (testreport.TestID, bool) {
	if k.ID != "" {
		if id, err := testreport.ParseTestID(k.ID); err == nil {
			return id, true
		}
	}
	if k.Lang == "" || k.Name == "" {
		return testreport.TestID{}, false
	}
	return testreport.TestID{Lang: testreport.Lang(k.Lang), Package: k.Package, Name: k.Name}, true
}

// wireListTestRunsRequest is ListTestRunsRequest.
type wireListTestRunsRequest struct {
	Project string  `json:"project"`
	Lane    *string `json:"lane,omitempty"`
	// Event (field 13) keeps the runs uploaded with this mark. A control
	// plane that predates it ignores it: slowListRuns checks each run's.
	Event     *string `json:"event,omitempty"`
	PageSize  int     `json:"pageSize"`
	PageToken string  `json:"pageToken,omitempty"`
}

// wireTestRunSummary is the slice of TestRunSummary --slow reads.
type wireTestRunSummary struct {
	RunID       string    `json:"runId"`
	Lane        string    `json:"lane"`
	Dirty       bool      `json:"dirty"`
	Source      string    `json:"source"`
	IngestState string    `json:"ingestState"`
	CreatedAt   time.Time `json:"createdAt"`
	// Event is the run's mark (field 28); "" from a control plane that
	// predates it.
	Event string `json:"event"`
	// What --cost reads besides: the lane's times, exit code and outcome,
	// and (fields 29-31, from a control plane with "lane-resources") its
	// CPU time, host and whether it records no tests by design.
	StartedAt  time.Time                `json:"startedAt"`
	FinishedAt time.Time                `json:"finishedAt"`
	ExitCode   int                      `json:"exitCode"`
	Outcome    string                   `json:"outcome"`
	Resources  *wireTestRunResourcesOut `json:"resources"`
	Host       string                   `json:"host"`
	NoTests    bool                     `json:"noTests"`
}

// wireTestRunResourcesOut is TestRunResources as the control plane answers
// it (int64 as strings).
type wireTestRunResourcesOut struct {
	CPUUserMS   wireInt64 `json:"cpuUserMs"`
	CPUSystemMS wireInt64 `json:"cpuSystemMs"`
}

// wireListTestRunsResponse is ListTestRunsResponse.
type wireListTestRunsResponse struct {
	Runs          []wireTestRunSummary `json:"runs"`
	NextPageToken string               `json:"nextPageToken"`
}

// wireGetTestRunResponse is the slice of GetTestRunResponse --slow reads.
type wireGetTestRunResponse struct {
	Failures []struct {
		Test wireTestKey `json:"test"`
		// Verdict is how ingest classified the failure (--cost).
		Verdict string `json:"verdict"`
	} `json:"failures"`
	Slowest []struct {
		Test       wireTestKey `json:"test"`
		DurationMS wireInt64   `json:"durationMs"`
	} `json:"slowest"`
}

// wireGetTestResponse is the slice of GetTestResponse --slow reads.
type wireGetTestResponse struct {
	Flake struct {
		State string `json:"state"`
	} `json:"flake"`
	Outcomes []struct {
		RunID      string    `json:"runId"`
		Lane       string    `json:"lane"`
		Status     string    `json:"status"`
		DurationMS wireInt64 `json:"durationMs"`
		At         time.Time `json:"at"`
	} `json:"outcomes"`
}

// slowFromControlPlane ranks the control plane's runs in the window. It
// answers false (with a note) when the control plane cannot answer and the
// local record should; required makes that an error instead.
func slowFromControlPlane(ctx context.Context, doc *testSlowDoc, q slowQuery, required bool) (bool, error) {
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
			// Not signed in: the reads are there, this caller may not
			// make them (exit 4).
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

	runs, truncated, unmarked, err := slowListRuns(ctx, remote, q)
	if unmarked > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d run(s) in the window carry no %s mark and are not counted: %s may predate the run mark (TestRunSummary.event) and ignore --event", unmarked, q.event, remote.url))
	}
	switch {
	case hostedUnimplemented(err):
		return pass(hostedTestsNotStoredMsg + " (" + remote.url + ")")
	case err != nil:
		return pass(fmt.Sprintf("ListTestRuns on %s: %v", remote.url, firstLine(err.Error())))
	case len(runs) == 0 && !required:
		return pass(fmt.Sprintf("%s holds no ingested clean run of %s in the window", remote.url, remote.project))
	}

	doc.Source, doc.ControlPlane, doc.Project, doc.Runs = slowSourceControlPlane, remote.url, remote.project, len(runs)
	doc.Bounds = testSlowBounds{MaxRuns: slowMaxRuns, RunsTruncated: truncated, SlowestPerRun: slowSlowestPerRun, MaxCandidates: slowMaxCandidates, OutcomesPerTest: slowOutcomesPerTest}

	// Each run's slowest cases are the candidates, its failures counted
	// exactly (once per run and top-level test).
	table := slowTable{}
	var mu sync.Mutex
	var unread int
	slowEach(len(runs), func(i int) {
		r := runs[i]
		var resp wireGetTestRunResponse
		err := remote.client.Call(ctx, procGetTestRun, map[string]any{"project": remote.project, "runId": r.RunID}, &resp)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			unread++
			return
		}
		failed := map[testreport.TestID]bool{}
		for _, f := range resp.Failures {
			if id, ok := f.Test.testID(); ok && id.Name != "" {
				failed[id.TopLevel()] = true
			}
		}
		for id := range failed {
			table.get(id).failures++
		}
		for _, s := range resp.Slowest {
			id, ok := s.Test.testID()
			if !ok || id.Name == "" || id.TopLevel() != id {
				continue
			}
			a := table.get(id)
			a.lanes[r.Lane] = true
			a.durs = append(a.durs, int64(s.DurationMS))
		}
	})
	if unread > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d of %d run(s) could not be read (GetTestRun) and are not counted", unread, len(runs)))
	}

	// The slowest candidates, measured over their own runs.
	candidates := table.ranked()
	candidates = candidates[:min(slowMaxCandidates, len(candidates))]
	var unmeasured int
	slowEach(len(candidates), func(i int) {
		id := candidates[i].ID
		var resp wireGetTestResponse
		err := remote.client.Call(ctx, procGetTest, map[string]any{"project": remote.project, "testId": id.String()}, &resp)
		mu.Lock()
		defer mu.Unlock()
		a := table[id]
		if err != nil {
			unmeasured++
			a.state = "unknown"
			a.sampled = true
			return
		}
		a.state = slowFlakeState(resp.Flake.State)
		var durs []int64
		var seen, failures int
		lanes := map[string]bool{}
		for _, oc := range resp.Outcomes {
			if oc.At.Before(q.since) || (q.lane != "" && oc.Lane != q.lane) || oc.Status == "TEST_CASE_STATUS_SKIP" {
				continue
			}
			seen++
			// An outcome with no duration is not a 0s run: a control plane
			// may record none for a passing case. Only measured times count.
			if oc.DurationMS > 0 {
				durs = append(durs, int64(oc.DurationMS))
			}
			lanes[oc.Lane] = true
			if oc.Status == "TEST_CASE_STATUS_FAIL" {
				failures++
			}
		}
		if seen == 0 {
			// Its outcomes are all older than the runs it was slowest in:
			// keep what the runs said, and say so.
			a.sampled = true
			return
		}
		a.failures = max(a.failures, failures)
		if len(durs) < seen {
			// Some outcomes carry no time: the times are the runs' measured
			// ones (where it was among the slowest), over fewer runs than
			// it was seen in.
			for l := range lanes {
				a.lanes[l] = true
			}
			a.seen, a.sampled = seen, true
			return
		}
		// Its newest outcomes may stop short of the window's start.
		oldestInWindow := len(resp.Outcomes) > 0 && !resp.Outcomes[len(resp.Outcomes)-1].At.Before(q.since)
		a.sampled = len(resp.Outcomes) >= slowOutcomesPerTest && oldestInWindow
		a.durs, a.lanes = durs, lanes
	})
	if unmeasured > 0 {
		doc.Notes = append(doc.Notes, fmt.Sprintf("%d test(s) could not be read (GetTest): their times are from the runs they were slowest in, their flake state unknown", unmeasured))
	}
	// Only measured candidates rank: a test outside them was seen only
	// where it was among a run's slowest, which overstates its median.
	measured := slowTable{}
	for _, c := range candidates {
		measured[c.ID] = table[c.ID]
	}
	tests := measured.ranked()
	doc.Tests = tests[:min(q.top, len(tests))]
	return true, nil
}

// slowListRuns pages ListTestRuns, newest first, to the window's start: the
// ingested clean runs that are not a confirm rerun, of q.event's mark when it
// names one, at most slowMaxRuns. truncated says the window held more;
// unmarked counts the runs left out for another mark, which only a control
// plane that ignored the filter answers.
func slowListRuns(ctx context.Context, remote *slowRemote, q slowQuery) (out []wireTestRunSummary, truncated bool, unmarked int, err error) {
	req := wireListTestRunsRequest{Project: remote.project, PageSize: slowRunPage}
	if q.lane != "" {
		lane := q.lane
		req.Lane = &lane
	}
	if q.event != "" {
		event := q.event
		req.Event = &event
	}
	for page := 0; page < slowMaxPages; page++ {
		var resp wireListTestRunsResponse
		if err := remote.client.Call(ctx, procListTestRuns, req, &resp); err != nil {
			return nil, false, 0, err
		}
		for _, r := range resp.Runs {
			if r.CreatedAt.Before(q.since) {
				return out, false, unmarked, nil
			}
			if r.Dirty || r.IngestState != "TEST_RUN_INGEST_STATE_INGESTED" || r.Source == "TEST_RUN_SOURCE_CONFIRM" {
				continue
			}
			if q.event != "" && r.Event != q.event {
				unmarked++
				continue
			}
			if len(out) == slowMaxRuns {
				return out, true, unmarked, nil
			}
			out = append(out, r)
		}
		if resp.NextPageToken == "" {
			return out, false, unmarked, nil
		}
		req.PageToken = resp.NextPageToken
	}
	// Pages left unread may hold runs in the window.
	return out, true, unmarked, nil
}

// slowEach runs f(0..n-1), slowParallel at a time.
func slowEach(n int, f func(i int)) {
	sem := make(chan struct{}, slowParallel)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			f(i)
		}()
	}
	wg.Wait()
}

// slowFlakeState is a TestFlakeState as forge names it.
func slowFlakeState(s string) string {
	v := strings.ToLower(strings.TrimPrefix(s, "TEST_FLAKE_STATE_"))
	if v == "" || v == "unspecified" {
		return string(testreport.StateHealthy)
	}
	return v
}
