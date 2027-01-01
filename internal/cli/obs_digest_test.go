package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

func errUnavailable() error { return &cloud.Error{HTTPStatus: 503, Code: cloud.CodeUnavailable} }

// digestIssuesJSON are three issues of the last 24h before obsNow: one
// regressed in the range (cloudIssueJSON), one first seen in it, and one
// still new that opened weeks before it.
const digestIssuesJSON = `{"issues":[` + cloudIssueJSON + `,
	{"id":"ISS-new1","platform":"ISSUE_PLATFORM_SERVER","envId":"env-prod","service":"worker","title":"nil map | write","status":"ISSUE_STATUS_NEW",
	 "firstSeenAt":"2026-10-22T11:41:00Z","firstVersion":"v2","lastSeenAt":"2026-10-22T11:58:00Z","lastVersion":"v2","events":"12","affected":"3"},
	{"id":"ISS-old1","platform":"ISSUE_PLATFORM_SERVER","envId":"env-prod","service":"api","title":"slow ping","status":"ISSUE_STATUS_NEW",
	 "firstSeenAt":"2026-10-01T08:00:00Z","firstVersion":"v0.9","lastSeenAt":"2026-10-22T10:00:00Z","lastVersion":"v2","events":"3","affected":"1"}]}`

// digestCaller answers every read of `forge obs digest prod`: status's, and
// the release check's (verdict, with findings).
func digestCaller(issues, verdict, findings string) *seqCaller {
	c := statusCaller()
	c.replies[cloudList] = []string{issues}
	c.replies[procHealth] = []string{healthReply(verdict, true, findings, "")}
	return c
}

func TestObsDigestCloudRegressed(t *testing.T) {
	caller := digestCaller(digestIssuesJSON, "RELEASE_VERDICT_FAIL", errorRateFinding)
	out, errOut, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
	if got := exitCodeForError(err); got != 1 {
		t.Fatalf("exit = %d, want 1 (%v)\n%s", got, err, errOut)
	}
	doc := decode(t, out)
	if doc["schema"] != "forge.obs.digest/v1" || doc["exit_code"] != float64(1) || doc["ok"] != false || doc["health"] != "regressed" {
		t.Fatalf("head: %v", doc)
	}
	ids := func(key string) string {
		var s []string
		for _, is := range doc[key].([]any) {
			s = append(s, is.(map[string]any)["id"].(string))
		}
		return strings.Join(s, ",")
	}
	if ids("new_issues") != "ISS-new1" || ids("regressed_issues") != "ISS-7f3a" || ids("open_issues") != "ISS-old1" {
		t.Errorf("issues sorted by when they opened: new=%s regressed=%s open=%s", ids("new_issues"), ids("regressed_issues"), ids("open_issues"))
	}
	// Only the firing alert: a pending one is not news.
	if fa := doc["firing_alerts"].([]any); len(fa) != 1 || fa[0].(map[string]any)["rule"] != "HighErrorRate" {
		t.Errorf("firing_alerts = %v", fa)
	}
	chk := doc["check"].(map[string]any)
	if chk["verdict"] != "FAIL" || chk["release"] != "v2" || fmt.Sprint(chk["failing"]) != "[api: error rate 0.1% -> 5.0%]" {
		t.Errorf("check = %v", chk)
	}
	reasons := fmt.Sprint(doc["reasons"])
	for _, want := range []string{"1 new issue", "1 regressed issue", "1 firing alert", "release v2 failed its check"} {
		if !strings.Contains(reasons, want) {
			t.Errorf("reasons lack %q: %s", want, reasons)
		}
	}
	sug := fmt.Sprint(doc["suggested"])
	for _, want := range []string{"forge obs issue ISS-new1 prod", "forge obs issue ISS-7f3a prod", "forge obs check prod --promotion promo-7"} {
		if !strings.Contains(sug, want) {
			t.Errorf("suggested lacks %q: %s", want, sug)
		}
	}
	if strings.Contains(sug, "ISS-old1") {
		t.Errorf("an old open issue is not a next step: %s", sug)
	}
	// The check judges the promotion status found in force.
	if c := callTo(caller.calls, procHealth); c == nil || !strings.Contains(c.body, `"promotionId":"p2"`) {
		t.Errorf("check request: %+v", c)
	}
	if c := callTo(caller.calls, procOverview); c == nil || !strings.Contains(c.body, `"start":"2026-10-21T12:00:00Z"`) {
		t.Errorf("the digest reads the last 24h by default: %+v", c)
	}
}

func TestObsDigestCloudHealthy(t *testing.T) {
	caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
	caller.replies[procAlerts] = []string{`{"alerts":[]}`}
	out, errOut, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decode(t, out)
	if doc["health"] != "healthy" || doc["ok"] != true || doc["reasons"] != nil {
		t.Errorf("head: health=%v ok=%v reasons=%v", doc["health"], doc["ok"], doc["reasons"])
	}
	// Read sections are present even when empty, so "none" is not "unread".
	for _, key := range []string{"new_issues", "regressed_issues", "open_issues", "firing_alerts"} {
		if v, ok := doc[key].([]any); !ok || len(v) != 0 {
			t.Errorf("%s = %v, want []", key, doc[key])
		}
	}
	if doc["check"].(map[string]any)["verdict"] != "PASS" {
		t.Errorf("check = %v", doc["check"])
	}
}

func TestObsDigestNotEnoughSignal(t *testing.T) {
	t.Run("no telemetry arrived", func(t *testing.T) {
		caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
		caller.replies[procAlerts] = []string{`{"alerts":[]}`}
		caller.replies[procSearchLogs] = []string{`{"logs":[]}`}
		caller.replies[procTraces] = []string{`{"traces":[]}`}
		out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
		if got := exitCodeForError(err); got != 2 {
			t.Fatalf("exit = %d, want 2 (%v)", got, err)
		}
		doc := decode(t, out)
		if doc["health"] != "not_enough_signal" || !strings.Contains(fmt.Sprint(doc["reasons"]), "no telemetry arrived in the last 24h") {
			t.Errorf("health=%v reasons=%v", doc["health"], doc["reasons"])
		}
	})
	t.Run("a section could not be read", func(t *testing.T) {
		caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
		caller.replies[procAlerts] = []string{`{"alerts":[]}`}
		caller.errs = map[string]error{cloudList: errUnavailable()}
		out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
		if got := exitCodeForError(err); got != 2 {
			t.Fatalf("exit = %d, want 2 (%v)", got, err)
		}
		doc := decode(t, out)
		if doc["health"] != "not_enough_signal" || fmt.Sprint(doc["unread"]) != "[issues]" {
			t.Errorf("health=%v unread=%v", doc["health"], doc["unread"])
		}
		if _, has := doc["new_issues"]; has {
			t.Errorf("an unread section is absent, not empty: %v", doc["new_issues"])
		}
		if !strings.Contains(fmt.Sprint(doc["suggested"]), "forge obs status prod") {
			t.Errorf("suggested = %v", doc["suggested"])
		}
	})
	t.Run("a regression wins over what could not be read", func(t *testing.T) {
		caller := digestCaller(digestIssuesJSON, "RELEASE_VERDICT_PASS", "")
		caller.errs = map[string]error{procOverview: errUnavailable()}
		out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
		if got := exitCodeForError(err); got != 1 {
			t.Fatalf("exit = %d, want 1 (%v)", got, err)
		}
		doc := decode(t, out)
		if doc["health"] != "regressed" || !strings.Contains(fmt.Sprint(doc["reasons"]), "services could not be read") {
			t.Errorf("health=%v reasons=%v", doc["health"], doc["reasons"])
		}
	})
}

// An unjudged release (the check cannot read) is not a hole in the digest:
// not_evaluated, with the reason in warnings, and the answer stands.
func TestObsDigestCheckUnreadIsNotEvaluated(t *testing.T) {
	caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
	caller.replies[procAlerts] = []string{`{"alerts":[]}`}
	caller.errs = map[string]error{procHealth: errUnavailable()}
	out, errOut, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decode(t, out)
	if doc["health"] != "healthy" || !strings.Contains(fmt.Sprint(doc["not_evaluated"]), "check") || !strings.Contains(fmt.Sprint(doc["warnings"]), "check:") {
		t.Errorf("health=%v not_evaluated=%v warnings=%v", doc["health"], doc["not_evaluated"], doc["warnings"])
	}
	if _, has := doc["check"]; has {
		t.Errorf("no verdict, no check: %v", doc["check"])
	}
}

func TestObsDigestMarkdown(t *testing.T) {
	caller := digestCaller(digestIssuesJSON, "RELEASE_VERDICT_FAIL", errorRateFinding)
	out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod")
	if got := exitCodeForError(err); got != 1 {
		t.Fatalf("exit = %d, want 1 (%v)", got, err)
	}
	for _, want := range []string{
		"# Health: prod\n",
		"_2026-10-21 12:00 to 2026-10-22 12:00 UTC, cloud backend. Generated 2026-10-22 12:00 UTC by `forge obs digest prod`._",
		"**Regressed**: 1 new issue; 1 regressed issue; 1 firing alert; release v2 failed its check.",
		"In force: `v2`, promoted 2026-10-22 11:30 UTC by ci (rollout not reported finished).",
		"Release check: **FAIL**: api: error rate 0.1% -> 5.0%.",
		"## New issues",
		// A title is data: its pipe cannot open a table column.
		"| `ISS-new1` | worker | 12 | 2026-10-22 11:41 | v2 | nil map \\| write |",
		"## Regressed issues",
		"## Still open",
		"| `ISS-old1` | api | 3 | 2026-10-01 08:00 | v0.9 | slow ping |",
		"- **HighErrorRate**: api error rate above 1% (since 2026-10-22 11:45 UTC)",
		"| api | 3600 | 1.00% | 80 ms | 40 |",
		"- `forge obs issue ISS-new1 prod`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "{") || strings.Contains(out, "ago") {
		t.Errorf("markdown is not JSON and says no relative time:\n%s", out)
	}
	// --format json is --json.
	jout, _, _ := newObsCheckHarness().run(t, cloudFacts(), digestCaller(digestIssuesJSON, "RELEASE_VERDICT_FAIL", errorRateFinding), nil, "digest", "prod", "--format", "json")
	if decode(t, jout)["schema"] != "forge.obs.digest/v1" {
		t.Errorf("--format json printed %s", jout)
	}
}

func TestObsDigestBadFormatIsWrong(t *testing.T) {
	caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
	_, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--format", "html")
	if got := exitCodeForError(err); got != 1 || !strings.Contains(fmt.Sprint(err), `--format "html"`) {
		t.Fatalf("exit = %d (%v)", got, err)
	}
	if len(caller.calls) != 0 {
		t.Errorf("a bad flag reached the control plane: %+v", caller.calls)
	}
}

func TestDigestFromStatusSortsIssuesByWhenTheyOpened(t *testing.T) {
	from := obsNow.Add(-24 * time.Hour)
	st := obsStatusDoc{Scope: obsScopeExample, Issues: []obsIssueRowDoc{
		{ID: "a", Status: obsbackend.IssueNew, FirstSeen: from.Add(time.Minute)},
		{ID: "b", Status: obsbackend.IssueNew, FirstSeen: from.Add(-time.Minute)},
		{ID: "c", Status: obsbackend.IssueRegressed, RegressedAt: from.Add(time.Hour)},
		{ID: "d", Status: obsbackend.IssueRegressed, RegressedAt: from.Add(-time.Hour)},
		// A local env keeps no state: every group is unresolved, and its
		// first sighting is the range's.
		{ID: "e", Status: obsbackend.IssueUnresolved, FirstSeen: from.Add(2 * time.Hour)},
		{ID: "f", Status: obsbackend.IssueRegressed},
	}}
	st.Scope.From = from
	doc := digestFromStatus(st)
	got := func(rows []obsIssueRowDoc) string {
		var s []string
		for _, r := range rows {
			s = append(s, r.ID)
		}
		return strings.Join(s, "")
	}
	if got(doc.NewIssues) != "ae" || got(doc.RegressedIssues) != "cf" || got(doc.OpenIssues) != "bd" {
		t.Errorf("new=%s regressed=%s open=%s", got(doc.NewIssues), got(doc.RegressedIssues), got(doc.OpenIssues))
	}
}

// Every key the document can carry is a --fields path, so a consumer can
// select anything it reads.
func TestObsDigestSchemaDeclaresEveryField(t *testing.T) {
	caller := digestCaller(digestIssuesJSON, "RELEASE_VERDICT_INCONCLUSIVE", "")
	caller.replies[procWorkloads] = []string{`{"workloads":[{"workload":"api","namespace":"shop","health":"WORKLOAD_HEALTH_CRASH_LOOPING","reason":"CrashLoopBackOff","restartsInWindow":"4"}]}`}
	caller.replies[procAlerts] = []string{`{"alerts":[{"envId":"env-prod","rule":"HighErrorRate","fingerprint":"f1","labels":{"service":"api"},
		"annotations":{"summary":"s","why":"{\"rule\":\"r\",\"values\":{\"a\":1}}"},"state":"firing","activeAt":"2026-10-22T11:40:00Z","firingAt":"2026-10-22T11:45:00Z","lastValue":0.02}]}`}
	caller.errs = map[string]error{procOverview: errUnavailable()}
	out, _, _ := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "prod", "--json")
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true}
	var walk func(prefix string, v any)
	seen := 0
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
				if strings.HasPrefix(p, "firing_alerts.labels.") {
					p = "firing_alerts.labels.k"
				}
				seen++
				if _, err := obsDigestSchema.ParseFields(p); err != nil {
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
	for _, want := range []string{"check", "workloads", "firing_alerts", "new_issues", "unread", "current_release"} {
		if _, ok := m[want]; !ok {
			t.Errorf("the document under test lacks %s, so the walk proves nothing about it:\n%s", want, out)
		}
	}
	if seen < 40 {
		t.Errorf("walked only %d paths", seen)
	}
}

// --workflow prints the Reliant workflow and reads nothing.
func TestObsDigestWorkflowPrintsTheTemplate(t *testing.T) {
	caller := digestCaller(`{"issues":[]}`, "RELEASE_VERDICT_PASS", "")
	out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "digest", "--workflow")
	if err != nil {
		t.Fatal(err)
	}
	if len(caller.calls) != 0 {
		t.Errorf("--workflow read the control plane: %+v", caller.calls)
	}
	if out != obsDigestWorkflow {
		t.Errorf("printed something other than the template")
	}
	var wf struct {
		Name     string           `yaml:"name"`
		Triggers []map[string]any `yaml:"triggers"`
		Nodes    []map[string]any `yaml:"nodes"`
	}
	if err := yaml.Unmarshal([]byte(out), &wf); err != nil {
		t.Fatalf("the workflow is not YAML: %v", err)
	}
	if wf.Name != "obs-digest" || len(wf.Triggers) == 0 || len(wf.Nodes) == 0 {
		t.Errorf("workflow = %+v", wf)
	}
	if !strings.Contains(out, "obs digest") {
		t.Errorf("the workflow does not run the digest")
	}
}

// publish: pr keeps the report as a file on a forge-obs/ branch through
// git_publish, never the default branch, and checks health_path before it
// reaches a shell. The engine and the scenarios (pr_mode_*) prove the paths;
// this pins the guards in the template itself, in the -short tier.
func TestObsDigestWorkflowPublishesHealthFileByPullRequest(t *testing.T) {
	var wf struct {
		Inputs map[string]struct {
			Default any `yaml:"default"`
		} `yaml:"inputs"`
		Nodes []struct {
			ID   string         `yaml:"id"`
			Type string         `yaml:"type"`
			Uses string         `yaml:"uses"`
			Args map[string]any `yaml:"args"`
		} `yaml:"nodes"`
		Edges []struct {
			From  string `yaml:"from"`
			Cases []struct {
				Condition string   `yaml:"condition"`
				To        []string `yaml:"to"`
			} `yaml:"cases"`
			Default string `yaml:"default"`
		} `yaml:"edges"`
	}
	if err := yaml.Unmarshal([]byte(obsDigestWorkflow), &wf); err != nil {
		t.Fatal(err)
	}
	// Review of #3616 [B2]: no commit message proves a commit is the
	// workflow's to replace (a person can amend one and keep its subject), so
	// the health branch is never replaced: an existing branch is fetched at
	// the head GitHub reported and the report is committed on top of it,
	// and the push is never forced. Every commit already there stays.
	var toWrite, toPublish []string
	existingBuiltOn := false
	for _, e := range wf.Edges {
		for _, c := range e.Cases {
			if slices.Contains(c.To, "write_health") {
				toWrite = append(toWrite, e.From+" if "+c.Condition)
			}
			if slices.Contains(c.To, "publish_health") {
				toPublish = append(toPublish, e.From+" if "+c.Condition)
			}
			if e.From == "health_branch" && strings.Contains(c.Condition, "exists") && slices.Equal(c.To, []string{"health_head"}) {
				existingBuiltOn = true
			}
		}
		if e.Default == "write_health" {
			toWrite = append(toWrite, e.From+" by default")
		}
		if e.Default == "publish_health" {
			toPublish = append(toPublish, e.From+" by default")
		}
	}
	if !existingBuiltOn {
		t.Errorf("health_branch does not send an existing branch to health_head")
	}
	if want := []string{"health_branch by default", "health_base if nodes.health_base.exit_code == 0"}; !slices.Equal(toWrite, want) {
		t.Errorf("edges into write_health = %q, want only a new branch or one checked out at its head", toWrite)
	}
	if want := []string{"write_health if nodes.write_health.exit_code == 0"}; !slices.Equal(toPublish, want) {
		t.Errorf("edges into publish_health = %q, want %q", toPublish, want)
	}
	for _, n := range wf.Nodes {
		if n.ID == "health_base" {
			cmd := fmt.Sprint(n.Args["command"])
			for _, want := range []string{"head='{{ nodes.health_head.sha }}'", "git fetch -q --no-tags --refmap= origin 'refs/heads/{{ nodes.facts.health_branch }}'", `= "$head" ] || exit 6`, `git reset -q --keep "$head"`} {
				if !strings.Contains(cmd, want) {
					t.Errorf("health_base does not build on the branch's head: no %q in\n%s", want, cmd)
				}
			}
		}
		if _, forced := n.Args["force_with_lease"]; forced {
			t.Errorf("node %s may force-push the health branch: force_with_lease replaces commits a person made", n.ID)
		}
	}
	if wf.Inputs["publish"].Default != "issue" || wf.Inputs["health_path"].Default != "ops/HEALTH.md" {
		t.Errorf("inputs publish / health_path = %+v / %+v, want defaults issue and ops/HEALTH.md", wf.Inputs["publish"], wf.Inputs["health_path"])
	}
	// A digest names production errors: a public repository gets it only when
	// the user says so. The scenarios (*_files_nothing) prove the paths.
	if wf.Inputs["allow_public"].Default != false {
		t.Errorf("input allow_public = %+v, want default false", wf.Inputs["allow_public"])
	}
	for _, e := range wf.Edges {
		for _, c := range e.Cases {
			if slices.Contains(c.To, "find") && (e.From != "audience" || c.Condition != "nodes.audience.may_file == true") {
				t.Errorf("find is reached from %s if %s, not only when the repository may be written to", e.From, c.Condition)
			}
		}
		if e.Default == "find" {
			t.Errorf("find is reached from %s by default", e.From)
		}
	}
	var publish, prCreate int
	for _, n := range wf.Nodes {
		if n.Type == "git_publish" {
			publish++
			if fmt.Sprint(n.Args["allow"]) != "[forge-obs/*]" || n.Args["branch"] != "{{ nodes.facts.health_branch }}" {
				t.Errorf("git_publish %s: allow %v branch %v, want only forge-obs/* and the health branch", n.ID, n.Args["allow"], n.Args["branch"])
			}
		}
		if n.Uses == "github/pr.create@1" {
			prCreate++
		}
		if n.Type == "run" && strings.Contains(fmt.Sprint(n.Args["command"]), "git push") {
			t.Errorf("node %s pushes from a shell: a credential would reach it", n.ID)
		}
	}
	if publish != 1 || prCreate != 1 {
		t.Errorf("git_publish nodes = %d, pr.create nodes = %d; want one each", publish, prCreate)
	}
	for _, guard := range []string{"inputs.publish in ['issue', 'pr']", "inputs.health_path.matches(", "!inputs.health_path.startsWith('.git/')"} {
		if !strings.Contains(obsDigestWorkflow, guard) {
			t.Errorf("facts does not check %s before a shell sees it", guard)
		}
	}
}

// The workflow validates against the Reliant engine and its scenarios
// (testdata/obs-digest/scenarios) pass on it, when the reliant CLI is here.
func TestObsDigestWorkflowValidatesAndItsScenariosPass(t *testing.T) {
	if testing.Short() {
		t.Skip("execs the reliant CLI; runs in task test")
	}
	bin, err := exec.LookPath("reliant")
	if err != nil {
		t.Skip("no reliant CLI on PATH")
	}
	root := t.TempDir()
	dir := filepath.Join(root, ".reliant", "workflows")
	writeFileForTest(t, filepath.Join(dir, "obs-digest.yaml"), obsDigestWorkflow)
	scenarios, err := filepath.Glob(filepath.Join("testdata", "obs-digest", "scenarios", "*.yaml"))
	if err != nil || len(scenarios) == 0 {
		t.Fatalf("no scenarios: %v", err)
	}
	for _, sc := range scenarios {
		body, err := os.ReadFile(sc)
		if err != nil {
			t.Fatal(err)
		}
		writeFileForTest(t, filepath.Join(dir, "obs-digest", "scenarios", filepath.Base(sc)), string(body))
	}
	for _, args := range [][]string{
		{"workflow", "validate", filepath.Join(dir, "obs-digest.yaml")},
		{"workflow", "scenario", "run", filepath.Join(".reliant", "workflows", "obs-digest.yaml")},
	} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("reliant %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}
