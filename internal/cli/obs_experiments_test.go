package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/experimentstats"
)

// The control plane's ChangesService replies, protojson as it writes them
// (camelCase, int64 as strings, enums by name). obsNow is 2026-10-22 12:00Z.
const (
	expListChangesReply = `{"changes":[
{"id":"ch-dark","key":"dark-mode","mode":"CHANGE_MODE_EVERYONE"},
{"id":"ch-copy","key":"pricing-copy","mode":"CHANGE_MODE_OFF"},
{"id":"ch-onb","key":"onboarding","mode":"CHANGE_MODE_EXPERIMENT","currentRun":{"id":"r_onb1","kind":"experiment","unit":"CHANGE_UNIT_USER","startedAt":"2026-10-20T00:00:00Z"}},
{"id":"ch-checkout","key":"new-checkout","mode":"CHANGE_MODE_EXPERIMENT","currentRun":{"id":"r_abc123","kind":"experiment","unit":"CHANGE_UNIT_USER","startedAt":"2026-10-01T00:00:00Z"}}]}`

	expCheckoutReadout = `{"changeId":"ch-checkout","key":"new-checkout",
"run":{"id":"r_abc123","kind":"experiment","unit":"CHANGE_UNIT_USER","startedAt":"2026-10-01T00:00:00Z"},
"verdict":"CHANGE_READOUT_VERDICT_TREATMENT_BETTER","bestVariant":"treatment",
"arms":[{"variant":"control","weightBp":5000,"assigned":"1204","windowComplete":"1100","conversions":"110","rate":0.1,"ciLow":0.0836,"ciHigh":0.1192,"pending":"104","expectedAssigned":1197},
{"variant":"treatment","weightBp":5000,"assigned":"1190","windowComplete":"1090","conversions":"150","rate":0.1376,"ciLow":0.1183,"ciHigh":0.1595,"pending":"100","expectedAssigned":1197}],
"comparisons":[{"treatment":"treatment","control":"control","absLift":0.0376,"relLift":0.376,"diffCiLow":0.0101,"diffCiHigh":0.0654,"pValue":0.0059,"alpha":0.05,"significant":true,"verdict":"CHANGE_READOUT_VERDICT_TREATMENT_BETTER"}],
"srm":{"pValue":0.81,"chiSquare":0.057},
"assigned":"2394","pending":"204",
"readoutStart":"2026-10-01T00:00:00Z","readoutEnd":"2026-10-22T12:00:00Z","readoutEndReason":"now",
"metric":{"event":"checkout_completed","windowHours":168,"minSamplePerArm":"100","controlVariant":"control"},
"alpha":0.05,"horizonNote":"Decide once, at the planned sample size."}`

	expCopyReadout = `{"changeId":"ch-copy","key":"pricing-copy",
"run":{"id":"r_old1","kind":"experiment","unit":"CHANGE_UNIT_VISITOR","startedAt":"2026-07-01T00:00:00Z","endedAt":"2026-08-01T00:00:00Z","endedReason":"stopped"},
"verdict":"CHANGE_READOUT_VERDICT_INCONCLUSIVE","reason":"interval_spans_zero",
"arms":[],"comparisons":[],"srm":{"skipped":true},"readoutEndReason":"run_ended","final":true,
"metric":{"event":"signup","windowHours":24,"minSamplePerArm":"100","controlVariant":"control"},"alpha":0.05}`
)

// experimentsCaller answers ChangesService by procedure: ListChanges with list,
// GetChangeReadout with readouts or refusals by change id.
type experimentsCaller struct {
	list     string
	readouts map[string]string
	refusals map[string]error
	calls    []string
	runIDs   []string
}

func newExperimentsCaller() *experimentsCaller {
	return &experimentsCaller{
		list:     expListChangesReply,
		readouts: map[string]string{"ch-checkout": expCheckoutReadout, "ch-copy": expCopyReadout},
		refusals: map[string]error{
			"ch-dark": &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: obsbackend.ReasonNoExperimentRun, Message: "change dark-mode has never run an experiment"},
			"ch-onb":  &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: obsbackend.ReasonMetricMissing, Message: "the run has no success metric"},
		},
	}
}

func (f *experimentsCaller) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	switch procedure {
	case "controlplane.v1.ChangesService/ListChanges":
		var m struct {
			OrgID         string `json:"orgId"`
			EnvironmentID string `json:"environmentId"`
		}
		_ = json.Unmarshal(b, &m)
		f.calls = append(f.calls, "list:"+m.OrgID+"/"+m.EnvironmentID)
		return json.Unmarshal([]byte(f.list), out)
	case "controlplane.v1.ChangesService/GetChangeReadout":
		var m struct {
			ChangeID string  `json:"changeId"`
			RunID    *string `json:"runId"`
		}
		_ = json.Unmarshal(b, &m)
		f.calls = append(f.calls, "readout:"+m.ChangeID)
		if m.RunID != nil {
			f.runIDs = append(f.runIDs, *m.RunID)
		}
		if err := f.refusals[m.ChangeID]; err != nil {
			return err
		}
		if r, ok := f.readouts[m.ChangeID]; ok {
			return json.Unmarshal([]byte(r), out)
		}
		return &cloud.Error{Code: cloud.CodeNotFound, Message: "change"}
	}
	return &cloud.Error{Code: cloud.CodeUnimplemented, Message: procedure}
}

func runExperimentsCloud(t *testing.T, cc *experimentsCaller, args ...string) (string, error) {
	t.Helper()
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return issuesCloudFacts(), nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: cc}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "experiments"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestObsExperimentsTextListsRunningFirstWithAHint(t *testing.T) {
	cc := newExperimentsCaller()
	out, err := runExperimentsCloud(t, cc, "prod")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"new-checkout  running  run r_abc123  unit user  started 2026-10-01 00:00Z",
		"goal: checkout_completed within 168h · min 100 per variant · control control · alpha 0.05",
		"verdict: the new version is better (treatment)",
		"hint: roll_out treatment — treatment converts better than control at the planned sample",
		"VARIANT", "EXPOSED", "WINDOW DONE", "CONVERTED", "1,204", "10.0%", "[8.4%, 11.9%]", "13.8%",
		"treatment vs control", "+3.8", "[+1.0, +6.5]", "+37.6%", "0.0059", "yes",
		"sample ratio: ok (p=0.81)", "to now (still collecting)",
		"onboarding  running  run r_onb1", "no readout (metric_missing)", "hint: relaunch",
		"1 change(s) never ran an experiment", "1 experiment(s) ended before the range",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// Running experiments first, the most recently started first.
	if i, j := strings.Index(out, "onboarding  running"), strings.Index(out, "new-checkout  running"); i < 0 || j < 0 || i > j {
		t.Errorf("onboarding (started 10-20) should precede new-checkout (started 10-01):\n%s", out)
	}
	if strings.Contains(out, "pricing-copy") {
		t.Errorf("a run that ended before --since is listed:\n%s", out)
	}
	if cc.calls[0] != "list:org-1/env-prod" {
		t.Errorf("calls = %v, want the env's ListChanges first", cc.calls)
	}
	// The changes running an experiment are read first.
	if got := strings.Join(cc.calls[1:3], ","); got != "readout:ch-checkout,readout:ch-onb" {
		t.Errorf("readout order = %v", cc.calls)
	}
}

func TestObsExperimentsJSONDocument(t *testing.T) {
	out, err := runExperimentsCloud(t, newExperimentsCaller(), "prod", "--json", "--since", "180d")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	for k, want := range map[string]any{"schema": "forge.obs.experiments/v1", "ok": true, "query_mode": "structured",
		"changes": float64(4), "never_experimented": float64(1), "older": float64(0), "truncated": false} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	exps := doc["experiments"].([]any)
	if len(exps) != 3 {
		t.Fatalf("experiments = %d, want 3 (the ended run is within 180d):\n%s", len(exps), out)
	}
	e := exps[1].(map[string]any)
	for k, want := range map[string]any{"key": "new-checkout", "mode": "experiment", "running": true, "verdict": "treatment_better",
		"best_variant": "treatment", "assigned": float64(2394), "pending": float64(204), "alpha": 0.05, "final": false} {
		if e[k] != want {
			t.Errorf("experiment %s = %v, want %v", k, e[k], want)
		}
	}
	if h := e["hint"].(map[string]any); h["action"] != "roll_out" || h["variant"] != "treatment" {
		t.Errorf("hint = %v", h)
	}
	arm := e["arms"].([]any)[1].(map[string]any)
	if arm["variant"] != "treatment" || arm["assigned"] != float64(1190) || arm["conversions"] != float64(150) || arm["rate"] != 0.1376 || arm["weight_bp"] != float64(5000) {
		t.Errorf("arm = %v", arm)
	}
	cmp := e["comparisons"].([]any)[0].(map[string]any)
	if cmp["rel_lift"] != 0.376 || cmp["significant"] != true || cmp["verdict"] != "treatment_better" || cmp["p_value"] != 0.0059 {
		t.Errorf("comparison = %v", cmp)
	}
	if m := e["metric"].(map[string]any); m["event"] != "checkout_completed" || m["min_sample_per_arm"] != float64(100) {
		t.Errorf("metric = %v", m)
	}
	if run := e["run"].(map[string]any); run["unit"] != "user" || run["id"] != "r_abc123" {
		t.Errorf("run = %v", run)
	}
	ended := exps[2].(map[string]any)
	if ended["key"] != "pricing-copy" || ended["running"] != false || ended["final"] != true || ended["hint"].(map[string]any)["action"] != "no_difference" {
		t.Errorf("ended = %v", ended)
	}
	unread := exps[0].(map[string]any)
	if u := unread["unreadable"].(map[string]any); u["reason"] != "metric_missing" || unread["hint"].(map[string]any)["action"] != "relaunch" {
		t.Errorf("unreadable = %v", unread)
	}
	if s := doc["suggested"].([]any); len(s) == 0 || !strings.Contains(s[0].(string), "obs experiments prod --experiment onboarding --json") {
		t.Errorf("suggested = %v", s)
	}
}

// Every key the document can carry is a --fields path, so a consumer can
// select anything it reads.
func TestObsExperimentsSchemaDeclaresEveryField(t *testing.T) {
	cc := newExperimentsCaller()
	// Exercise the optional fields too.
	cc.readouts["ch-copy"] = strings.Replace(expCopyReadout, `"final":true,`,
		`"final":false,"truncatedByRetention":true,"retentionChangedDuringRun":true,"earlierRetentionDays":[30],"undeclaredVariants":["x"],"srm":{"failed":true,"unplannedVariants":["x"]},"bestVariant":"b","conflicted":"2","horizonNote":"n",`, 1)
	out, err := runExperimentsCloud(t, cc, "prod", "--json", "--since", "180d")
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, out)
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true, "truncated": true, "omitted": true}
	seen := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if prefix == "" && head[k] {
					continue
				}
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				seen[p] = true
				if _, err := obsExperimentsSchema.ParseFields(p); err != nil {
					t.Errorf("%s: %v", p, err)
				}
				walk(p, c)
			}
		case []any:
			for _, c := range x {
				walk(prefix, c)
			}
		}
	}
	walk("", m)
	for _, want := range []string{"experiments.arms.ci_low", "experiments.comparisons.rel_lift", "experiments.srm.unplanned_variants",
		"experiments.unreadable.reason", "experiments.hint.why", "experiments.earlier_retention_days", "experiments.run.ended_at"} {
		if !seen[want] {
			t.Errorf("the document under test lacks %s, so the walk proves nothing about it:\n%s", want, out)
		}
	}
}

func TestObsExperimentsOneExperimentAndRun(t *testing.T) {
	cc := newExperimentsCaller()
	out, err := runExperimentsCloud(t, cc, "prod", "--experiment", "new-checkout", "--run", "r_abc123", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cc.calls, ","); got != "list:org-1/env-prod,readout:ch-checkout" {
		t.Errorf("calls = %s, want one readout", got)
	}
	if len(cc.runIDs) != 1 || cc.runIDs[0] != "r_abc123" {
		t.Errorf("run ids = %v", cc.runIDs)
	}
	if exps := decode(t, out)["experiments"].([]any); len(exps) != 1 {
		t.Errorf("experiments = %v", exps)
	}
	// By id too, and an ended run named is listed whatever --since says.
	cc = newExperimentsCaller()
	out, err = runExperimentsCloud(t, cc, "prod", "--experiment", "ch-copy")
	if err != nil || !strings.Contains(out, "pricing-copy  ended") || !strings.Contains(out, "(final)") {
		t.Errorf("err = %v, out:\n%s", err, out)
	}
}

func TestObsExperimentsRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		exit int
	}{
		"unknown change":         {[]string{"prod", "--experiment", "nope"}, 1},
		"never experimented":     {[]string{"prod", "--experiment", "dark-mode"}, 1},
		"run without experiment": {[]string{"prod", "--run", "r_abc123"}, 1},
		"limit 0":                {[]string{"prod", "--limit", "0"}, 1},
		"limit 101":              {[]string{"prod", "--limit", "101"}, 1},
		"filter":                 {[]string{"prod", "--filter", "a=b"}, 1},
		"service":                {[]string{"prod", "--service", "api"}, 1},
		"explain":                {[]string{"prod", "--explain"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runExperimentsCloud(t, newExperimentsCaller(), tc.args...)
			if got := exitCodeForError(err); got != tc.exit {
				t.Errorf("exit %d (%v), want %d", got, err, tc.exit)
			}
		})
	}
}

// A refused readout is "could not look", never an empty list.
func TestObsExperimentsPermissionDeniedIsUndetermined(t *testing.T) {
	cc := newExperimentsCaller()
	cc.refusals["ch-checkout"] = &cloud.Error{Code: cloud.CodePermissionDenied, Reason: "scope_missing", Message: "this credential does not carry the obs:read scope"}
	out, err := runExperimentsCloud(t, cc, "prod", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("exit %d (%v), want 2", exitCodeForError(err), err)
	}
	if doc := decode(t, out); doc["ok"] != false || doc["exit_code"] != float64(2) {
		t.Errorf("doc = %v", doc)
	}
}

func TestObsExperimentsLimitTruncates(t *testing.T) {
	cc := newExperimentsCaller()
	out, err := runExperimentsCloud(t, cc, "prod", "--limit", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["truncated"] != true || len(doc["experiments"].([]any)) != 1 {
		t.Errorf("doc = %v", doc)
	}
	if got := doc["experiments"].([]any)[0].(map[string]any)["key"]; got != "onboarding" {
		t.Errorf("selected %v, want newest running experiment onboarding", got)
	}
	if len(cc.calls) != 5 {
		t.Errorf("calls = %v, want the list and all four candidates read before limiting", cc.calls)
	}
}

func TestObsExperimentsLimitOrdersReadoutsBeforeSelecting(t *testing.T) {
	for _, running := range []bool{true, false} {
		t.Run(strconv.FormatBool(running), func(t *testing.T) {
			cc := newExperimentsCaller()
			cc.list = `{"changes":[{"id":"a","key":"a"},{"id":"z","key":"z"}]}`
			cc.readouts = map[string]string{}
			for _, run := range []struct{ key, start string }{{"a", "2026-10-01"}, {"z", "2026-10-20"}} {
				reason := "run_ended"
				if running {
					reason = "now"
				}
				cc.readouts[run.key] = fmt.Sprintf(`{"key":%q,"run":{"startedAt":%q},"readoutEndReason":%q}`,
					run.key, run.start+"T00:00:00Z", reason)
			}
			out, err := runExperimentsCloud(t, cc, "prod", "--limit", "1", "--json")
			if err != nil {
				t.Fatal(err)
			}
			doc := decode(t, out)
			exps := doc["experiments"].([]any)
			if len(exps) != 1 || exps[0].(map[string]any)["key"] != "z" || doc["truncated"] != true {
				t.Errorf("want newest run z, truncated: %s", out)
			}
		})
	}
}

func TestObsExperimentsHostedDevIsEnvironmentWide(t *testing.T) {
	out, err := obsRunHostedDev(t, newExperimentsCaller(), "experiments", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	scope := decode(t, out)["scope"].(map[string]any)
	if scope["instance"] != nil || scope["env"] != "dev" || scope["env_id"] != "env-dev" {
		t.Errorf("want environment-wide hosted-dev scope, got %v", scope)
	}
	if strings.Contains(out, "--instance") || strings.Contains(out, "--user") {
		t.Errorf("suggestions must not carry narrowing: %s", out)
	}
}

func TestObsExperimentsRejectsUnsupportedScopeFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--to", "2026-10-10T00:00:00Z"},
		{"--instance", aliceInstance},
		{"--user", "alice@x"},
	} {
		t.Run(args[0], func(t *testing.T) {
			cc := newExperimentsCaller()
			out, err := runExperimentsCloud(t, cc, append([]string{"prod", "--json"}, args...)...)
			if exitCodeForError(err) != 1 || !strings.Contains(err.Error(), args[0]) {
				t.Fatalf("want refusal of %s, got %v", args[0], err)
			}
			if doc := decode(t, out); doc["ok"] != false || doc["scope"] != nil {
				t.Errorf("refusal must not claim a scope: %s", out)
			}
			if len(cc.calls) != 0 {
				t.Errorf("unsupported scope reached backend: %v", cc.calls)
			}
		})
	}
}

func TestObsExperimentsEmptyEnv(t *testing.T) {
	cc := newExperimentsCaller()
	cc.list = `{}`
	out, err := runExperimentsCloud(t, cc, "prod")
	if err != nil || !strings.Contains(out, "has no changes") {
		t.Errorf("err = %v, out = %q", err, out)
	}
}

func TestObsExperimentsLocalHasNone(t *testing.T) {
	_, _, err := obsRun(t, devFacts(), &scriptedRunner{}, "experiments", "dev")
	if exitCodeForError(err) != 2 || !strings.Contains(err.Error(), "control plane") {
		t.Errorf("exit %d (%v), want 2 naming the control plane", exitCodeForError(err), err)
	}
}

func TestExperimentHintReadsTheVerdict(t *testing.T) {
	base := obsbackend.Experiment{Running: true, Metric: obsbackend.ExperimentMetric{ControlVariant: "control"}}
	for name, tc := range map[string]struct {
		verdict experimentstats.Verdict
		reason  experimentstats.Reason
		best    string
		action  string
		variant string
	}{
		"better":           {experimentstats.VerdictTreatmentBetter, "", "b", hintRollOut, "b"},
		"worse":            {experimentstats.VerdictTreatmentWorse, "", "", hintStop, "control"},
		"srm":              {experimentstats.VerdictSRMFailed, "", "", hintInvestigate, ""},
		"no data":          {experimentstats.VerdictNoData, "", "", hintWait, ""},
		"below min sample": {experimentstats.VerdictInconclusive, experimentstats.ReasonBelowMinSample, "", hintKeepRunning, ""},
		"window":           {experimentstats.VerdictInconclusive, experimentstats.ReasonWindowNotComplete, "", hintKeepRunning, ""},
		"spans zero":       {experimentstats.VerdictInconclusive, experimentstats.ReasonIntervalSpansZero, "", hintNoDifference, "control"},
	} {
		e := base
		e.Verdict, e.Reason, e.BestVariant = tc.verdict, tc.reason, tc.best
		h := hintFor(e)
		if h.Action != tc.action || h.Variant != tc.variant || h.Why == "" {
			t.Errorf("%s: hint = %+v, want %s %q", name, h, tc.action, tc.variant)
		}
	}
	// A run that ended short of its sample cannot keep running.
	e := base
	e.Running = false
	e.Verdict, e.Reason = experimentstats.VerdictInconclusive, experimentstats.ReasonBelowMinSample
	if h := hintFor(e); h.Action != hintRelaunch {
		t.Errorf("ended below the minimum sample: %+v, want relaunch", h)
	}
	e.Running = true
	if h := hintFor(e); h.Action != hintKeepRunning {
		t.Errorf("running below the minimum sample: %+v, want keep_running", h)
	}
	e = base
	e.Unreadable = &obsbackend.ExperimentUnreadable{Reason: obsbackend.ReasonReadoutPlanInvalid}
	if h := hintFor(e); h.Action != hintRelaunch || !strings.Contains(h.Why, "split") {
		t.Errorf("plan invalid: %+v", h)
	}
}

// An account test whose goal events carry no account id: the readout says it
// cannot be measured and why, shows no rate and suggests no decision.
const expUnmeasurableReadout = `{"changeId":"ch-checkout","key":"new-checkout",
"run":{"id":"r_abc123","kind":"experiment","unit":"CHANGE_UNIT_ACCOUNT","startedAt":"2026-10-01T00:00:00Z"},
"verdict":"CHANGE_READOUT_VERDICT_INCONCLUSIVE","reason":"outcome_missing_unit",
"arms":[{"variant":"control","weightBp":5000,"assigned":"500","windowComplete":"480","ciHigh":1,"pending":"20"},
{"variant":"treatment","weightBp":5000,"assigned":"498","windowComplete":"470","ciHigh":1,"pending":"28"}],
"srm":{"pValue":0.95},"assigned":"998","pending":"48","outcomeEvents":"1240","outcomeEventsWithoutUnit":"1240",
"readoutStart":"2026-10-01T00:00:00Z","readoutEnd":"2026-10-22T12:00:00Z","readoutEndReason":"now",
"metric":{"event":"checkout_completed","windowHours":168,"minSamplePerArm":"100","controlVariant":"control"},"alpha":0.05}`

func unmeasurableCaller(readout string) *experimentsCaller {
	cc := newExperimentsCaller()
	cc.readouts["ch-checkout"] = readout
	return cc
}

func TestObsExperimentsUnmeasurableRun(t *testing.T) {
	out, err := runExperimentsCloud(t, unmeasurableCaller(expUnmeasurableReadout), "prod", "--experiment", "new-checkout")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"verdict: this test can't be measured: none of the 1,240 goal events carries an account id, so no conversion can be tied to who was assigned",
		"hint: relaunch — none of the 1,240 goal events carries an account id",
		"498",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"no clear difference", "not enough evidence", "0.0%", "100.0%", "COMPARISON"} {
		if strings.Contains(out, not) {
			t.Errorf("output claims %q of a run that cannot be measured:\n%s", not, out)
		}
	}
}

func TestObsExperimentsOutcomeEventCounts(t *testing.T) {
	counts := func(t *testing.T, events, without string) (string, map[string]any) {
		t.Helper()
		reply := strings.Replace(expCheckoutReadout, `"assigned":"2394",`,
			`"assigned":"2394","outcomeEvents":"`+events+`","outcomeEventsWithoutUnit":"`+without+`",`, 1)
		text, err := runExperimentsCloud(t, unmeasurableCaller(reply), "prod", "--experiment", "new-checkout")
		if err != nil {
			t.Fatal(err)
		}
		doc, err := runExperimentsCloud(t, unmeasurableCaller(reply), "prod", "--experiment", "new-checkout", "--json")
		if err != nil {
			t.Fatal(err)
		}
		return text, decode(t, doc)["experiments"].([]any)[0].(map[string]any)
	}
	text, e := counts(t, "400", "130")
	if !strings.Contains(text, "goal events with no user id: 130 of 400, not counted") || !strings.Contains(text, "the new version is better") {
		t.Errorf("some events without an id:\n%s", text)
	}
	if e["outcome_events"] != float64(400) || e["outcome_events_without_unit"] != float64(130) {
		t.Errorf("counts = %v, %v", e["outcome_events"], e["outcome_events_without_unit"])
	}
	// A count of zero is reported, not omitted.
	text, e = counts(t, "0", "0")
	if !strings.Contains(text, "no checkout_completed event was recorded during the test") {
		t.Errorf("no matching event:\n%s", text)
	}
	if e["outcome_events"] != float64(0) || e["outcome_events_without_unit"] != float64(0) {
		t.Errorf("counts = %v, %v, want 0, 0", e["outcome_events"], e["outcome_events_without_unit"])
	}

	// "No difference" over an event nobody recorded says to check the event.
	cc := unmeasurableCaller(expCheckoutReadout)
	cc.readouts["ch-copy"] = strings.Replace(expCopyReadout, `"arms":[]`, `"outcomeEvents":"0","outcomeEventsWithoutUnit":"0","arms":[]`, 1)
	noEvent, err := runExperimentsCloud(t, cc, "prod", "--experiment", "pricing-copy")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(noEvent, "hint: no_difference control — no goal event was recorded during the test") {
		t.Errorf("no matching event, no difference:\n%s", noEvent)
	}

	// A control plane that does not count them: nothing is said, and the
	// document omits them rather than claiming zero.
	old, err := runExperimentsCloud(t, newExperimentsCaller(), "prod", "--experiment", "new-checkout", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(old, "outcome_events") {
		t.Errorf("counts invented for a control plane that sent none:\n%s", old)
	}
}
