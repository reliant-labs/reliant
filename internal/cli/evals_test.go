package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/mleval"
	"github.com/reliant-labs/forge/pkg/release"
)

// evalExecRender declares suite "support" with an exec harness on a path
// eval set pinned at digest.
func evalExecRender(digest string) string {
	return `{"output": {"evals": [{
  "name": "support", "gate": "eval:support",
  "eval_set": "evals/support.jsonl", "eval_set_digest": "` + digest + `",
  "harness": {"image": "", "exec": ["python", "evals/support.py"], "command": [], "args": [], "env": {"JUDGE": "stub"},
              "cluster": "", "namespace": "default", "service_account": "", "timeout_seconds": 600},
  "metrics": [{"name": "helpfulness", "max_regression": 0, "higher_is_better": true}],
  "segments": [], "confidence": 0.95}]}}`
}

const evalTestDataset = `{"schema":"forge.eval-dataset/v1","name":"support"}
{"item_id":"q1","input":"reset my password","segments":["account"]}
{"item_id":"q2","input":"refund please","segments":["billing"]}
`

// TestEvalsRunExecHarnessRecordsTheSubject: an exec harness runs in the
// project with FORGE_EVAL_* and the subject in its environment, and the
// saved results' header names the release and Change variant it evaluated.
func TestEvalsRunExecHarnessRecordsTheSubject(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "evals"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "evals", "support.jsonl"), []byte(evalTestDataset), 0o644); err != nil {
		t.Fatal(err)
	}
	digest := mleval.DatasetDigest([]byte(evalTestDataset))
	useEvalRender(t, evalExecRender(digest))

	var gotDir string
	var gotArgv, gotEnv []string
	o := mlEvalRunOptions{
		suite: "support", release: "v1.5.0", releaseDigest: "sha256:rel", change: "support-system-prompt=v4",
		projectDir: dir, runID: "r1", jsonOut: true,
		execHarness: func(_ context.Context, d string, argv, env []string, _ io.Writer) (string, error) {
			gotDir, gotArgv, gotEnv = d, argv, env
			return "progress line\n" + mleval.BeginMarker + "\n" +
				`{"schema":"forge.eval-results/v1","suite":"support","eval_set_digest":"` + digest + `"}` + "\n" +
				`{"item_id":"q1","metrics":{"helpfulness":1}}` + "\n" +
				`{"item_id":"q2","metrics":{"helpfulness":0}}` + "\n" +
				mleval.EndMarker + "\n", nil
		},
	}
	var out bytes.Buffer
	o.stdout = &out
	if err := runMLEvalRun(context.Background(), "staging", o); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if gotDir != dir || strings.Join(gotArgv, " ") != "python evals/support.py" {
		t.Fatalf("exec ran %v in %s", gotArgv, gotDir)
	}
	env := strings.Join(gotEnv, "\n")
	for _, want := range []string{
		"JUDGE=stub", "FORGE_EVAL_SUITE=support", "FORGE_EVAL_SET_DIGEST=" + digest,
		"FORGE_EVAL_SET=" + filepath.Join(dir, "evals", "support.jsonl"),
		"FORGE_EVAL_RELEASE=v1.5.0", "FORGE_EVAL_RELEASE_DIGEST=sha256:rel",
		"FORGE_EVAL_CHANGE_KEY=support-system-prompt", "FORGE_EVAL_CHANGE_VARIANT=v4",
	} {
		if !strings.Contains(env, want+"\n") && !strings.HasSuffix(env, want) {
			t.Errorf("harness environment lacks %s", want)
		}
	}
	var doc evalRunDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.OK || doc.Harness != "exec" || doc.Items != 2 || doc.Subject == nil ||
		doc.Subject.Kind != mleval.SubjectChangeVariant || doc.Subject.ID != "support-system-prompt=v4" || doc.Subject.Release != "v1.5.0" {
		t.Fatalf("run document = %+v (subject %+v)", doc, doc.Subject)
	}
	saved, err := readEvalResults(filepath.Join(dir, ".forge", "evals", "staging", "support", "latest.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if h := saved.Header; h.Release != "v1.5.0" || h.ReleaseDigest != "sha256:rel" || h.ChangeKey != "support-system-prompt" || h.ChangeVariant != "v4" {
		t.Fatalf("saved header = %+v", h)
	}
}

func TestEvalsRunRejectsNullHeader(t *testing.T) {
	useEvalRender(t, evalExecRender("sha256:remote"))
	err := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{
		suite: "support", projectDir: t.TempDir(), stdout: io.Discard, release: "v1",
		execHarness: func(context.Context, string, []string, []string, io.Writer) (string, error) {
			return mleval.BeginMarker + "\nnull\n" + mleval.EndMarker, nil
		},
	})
	if exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), "header must be a JSON object") {
		t.Fatalf("err = %v", err)
	}
}

func TestEvalsExecHarnessDoesNotInheritSubject(t *testing.T) {
	for _, key := range []string{"RELEASE", "RELEASE_DIGEST", "CHANGE_KEY", "CHANGE_VARIANT", "PARENT_ONLY"} {
		t.Setenv("FORGE_EVAL_"+key, "stale")
	}
	t.Setenv("EVAL_TEST_UNRELATED", "keep")
	for _, tc := range []struct {
		name string
		in   evalJobInputs
		want map[string]string
	}{
		{name: "omitted", want: map[string]string{}},
		{name: "release only", in: evalJobInputs{Release: "v1"}, want: map[string]string{"FORGE_EVAL_RELEASE": "v1"}},
		{name: "change only", in: evalJobInputs{ChangeKey: "prompt", ChangeVariant: "v2"}, want: map[string]string{
			"FORGE_EVAL_CHANGE_KEY": "prompt", "FORGE_EVAL_CHANGE_VARIANT": "v2",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runEvalExecHarness(context.Background(), mlEvalRunOptions{
				projectDir: t.TempDir(), stderr: io.Discard,
				execHarness: func(_ context.Context, _ string, _ []string, env []string, _ io.Writer) (string, error) {
					got := map[string]string{}
					for _, entry := range env {
						key, value, _ := strings.Cut(entry, "=")
						if strings.HasPrefix(key, "FORGE_EVAL_") && value == "stale" {
							t.Errorf("inherited reserved input %s", entry)
						}
						got[key] = value
					}
					for _, key := range []string{"FORGE_EVAL_RELEASE", "FORGE_EVAL_RELEASE_DIGEST", "FORGE_EVAL_CHANGE_KEY", "FORGE_EVAL_CHANGE_VARIANT"} {
						value, present := got[key]
						want, wanted := tc.want[key]
						if present != wanted || value != want {
							t.Errorf("%s = %q (present %v), want %q (present %v)", key, value, present, want, wanted)
						}
					}
					if got["EVAL_TEST_UNRELATED"] != "keep" {
						t.Error("unrelated parent environment was removed")
					}
					return mleval.BeginMarker + "\n{}\n" + mleval.EndMarker, nil
				},
			}, EvalSuiteEntity{}, tc.in)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestEvalsRunRefusesAnUnpinnedDatasetEdit: a dataset edited after the
// suite pinned it is refused before the harness runs.
func TestEvalsRunRefusesAnUnpinnedDatasetEdit(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "evals"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "evals", "support.jsonl"), []byte(evalTestDataset+`{"item_id":"q3","input":"x"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	useEvalRender(t, evalExecRender(mleval.DatasetDigest([]byte(evalTestDataset))))
	ran := false
	err := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{
		suite: "support", projectDir: dir, stdout: io.Discard,
		execHarness: func(context.Context, string, []string, []string, io.Writer) (string, error) {
			ran = true
			return "", nil
		},
	})
	if ran || exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), "evals dataset digest") {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
}

// TestEvalsRunRefusesAHeaderNamingAnotherSubject: results whose header
// names another release than the run's are refused, never re-filed.
func TestEvalsRunRefusesAHeaderNamingAnotherSubject(t *testing.T) {
	dir := t.TempDir()
	useEvalRender(t, evalExecRender("sha256:remote"))
	err := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{
		suite: "support", projectDir: dir, stdout: io.Discard, release: "v2",
		execHarness: func(context.Context, string, []string, []string, io.Writer) (string, error) {
			return mleval.BeginMarker + "\n" + `{"schema":"forge.eval-results/v1","eval_set_digest":"sha256:remote","release":"v1"}` + "\n" + mleval.EndMarker, nil
		},
	})
	if exitCodeForError(err) != exitWrong {
		t.Fatalf("err = %v", err)
	}
	if bad := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{suite: "support", projectDir: dir, stdout: io.Discard, change: "no-variant"}); exitCodeForError(bad) != exitWrong {
		t.Fatalf("--change without =variant: %v", bad)
	}
}

// TestEvalsCheckCarriesTheSubjects: a release-vs-release comparison names
// both subjects in the verdict and in its gate's details.
func TestEvalsCheckCarriesTheSubjects(t *testing.T) {
	useEvalRender(t, evalTestRender)
	dir := t.TempDir()
	write := func(name, header string) string {
		var b strings.Builder
		b.WriteString(header + "\n")
		for i := 0; i < 50; i++ {
			fmt.Fprintf(&b, `{"item_id":"q%03d","metrics":{"accuracy":1}}`+"\n", i)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cand := write("cand.jsonl", `{"schema":"forge.eval-results/v1","eval_set_digest":"`+evalTestDigest+`","release":"v1.5.0","change_key":"support-system-prompt","change_variant":"v4"}`)
	base := write("base.jsonl", `{"schema":"forge.eval-results/v1","eval_set_digest":"`+evalTestDigest+`","release":"v1.4.0"}`)
	_, _, raw := runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: cand, baseline: base})
	var doc evalVerdictDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// The aggregate passes; segment billing is unproven (no items), which
	// does not matter here: the subjects are what is pinned.
	if c := doc.Candidate.Subject; c == nil || c.Kind != mleval.SubjectChangeVariant || c.Release != "v1.5.0" {
		t.Fatalf("candidate subject = %+v", c)
	}
	if b := doc.Baseline.Subject; b == nil || b.Kind != mleval.SubjectRelease || b.ID != "v1.4.0" {
		t.Fatalf("baseline subject = %+v", b)
	}
	g, err := gateFromDocument(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if g.Details["candidate_subject"] != "change_variant:support-system-prompt=v4" || g.Details["baseline_subject"] != "release:v1.4.0" {
		t.Fatalf("gate details = %v", g.Details)
	}
}

// TestEvalsRecordFilesAgainstARelease: --release files the verdict's
// candidate against the release, and refuses one evaluated as another.
func TestEvalsRecordFilesAgainstARelease(t *testing.T) {
	prev := evalRecorder
	t.Cleanup(func() { evalRecorder = prev })
	var sent evalRecordRequest
	evalRecorder = func(_ context.Context, _ string, req, out any) error {
		sent = req.(evalRecordRequest)
		out.(*evalRecordResponse).EvalRunID = "er-1"
		return nil
	}
	dir := t.TempDir()
	verdict := filepath.Join(dir, "verdict.json")
	doc := `{"schema":"forge.eval-verdict/v1","ok":true,"exit_code":0,"gate":"eval:support","env":"staging","suite":"support","verdict":"pass",
	  "candidate":{"results":"c.jsonl","eval_set_digest":"sha256:e","items":2,"extra":"kept"}}`
	if err := os.WriteFile(verdict, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runMLEvalRecord(context.Background(), "staging", mlEvalRecordOptions{verdict: verdict, release: "v1.5.0", stdout: io.Discard}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Candidate struct {
			Extra   string         `json:"extra"`
			Subject mleval.Subject `json:"subject"`
		} `json:"candidate"`
	}
	if err := json.Unmarshal([]byte(sent.VerdictJSON), &got); err != nil {
		t.Fatal(err)
	}
	if got.Candidate.Subject.Kind != mleval.SubjectRelease || got.Candidate.Subject.ID != "v1.5.0" || got.Candidate.Extra != "kept" {
		t.Fatalf("sent candidate = %+v", got.Candidate)
	}

	other := `{"schema":"forge.eval-verdict/v1","verdict":"pass","candidate":{"subject":{"kind":"release","id":"v1.4.0","release":"v1.4.0"}}}`
	_ = os.WriteFile(verdict, []byte(other), 0o644)
	if err := runMLEvalRecord(context.Background(), "staging", mlEvalRecordOptions{verdict: verdict, release: "v1.5.0", stdout: io.Discard}); exitCodeForError(err) != exitWrong {
		t.Fatalf("a verdict for another release was re-filed: %v", err)
	}
}

func TestEvalsDatasetDigestAndAdd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "evals", "support.jsonl")

	// add creates the dataset with a header.
	doc := evalDatasetDoc{Path: path}
	if err := evalDatasetAdd(&doc, evalDatasetAddOptions{id: "q1", input: "reset my password", expected: `{"answer":"Settings"}`, segments: []string{"account"}, source: "api"}); err != nil {
		t.Fatal(err)
	}
	if doc.Items != 1 || doc.PreviousDigest != "" || doc.Added != "q1" {
		t.Fatalf("first add = %+v", doc)
	}
	first := doc.Digest
	doc = evalDatasetDoc{Path: path}
	if err := evalDatasetAdd(&doc, evalDatasetAddOptions{id: "q2", input: `{"messages":[{"role":"user","content":"refund?"}]}`, source: "trace:abc"}); err != nil {
		t.Fatal(err)
	}
	if doc.Items != 2 || doc.PreviousDigest != first || doc.Digest == first {
		t.Fatalf("second add = %+v", doc)
	}
	data, _ := os.ReadFile(path)
	ds, err := mleval.ParseDataset(data)
	if err != nil || ds.Header == nil || ds.Header.Name != "support" {
		t.Fatalf("dataset = %+v, %v", ds, err)
	}
	if string(ds.Items[0].Input) != `"reset my password"` || string(ds.Items[1].Input) != `{"messages":[{"role":"user","content":"refund?"}]}` || ds.Items[1].Source != "trace:abc" {
		t.Fatalf("items = %+v", ds.Items)
	}
	// An existing id is refused and leaves the file as it was.
	doc = evalDatasetDoc{Path: path}
	if err := evalDatasetAdd(&doc, evalDatasetAddOptions{id: "q1", input: "again"}); exitCodeForError(err) != exitWrong {
		t.Fatalf("duplicate add: %v", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
		t.Fatal("a refused add changed the dataset")
	}
	// Bad metadata is refused.
	if err := evalDatasetAdd(&evalDatasetDoc{Path: path}, evalDatasetAddOptions{id: "q9", input: "x", metadata: "[1]"}); exitCodeForError(err) != exitWrong {
		t.Fatalf("non-object metadata: %v", err)
	}

	// digest reads the same version, in the --json document.
	var out bytes.Buffer
	d := evalDatasetDoc{Path: path}
	if err := emitEvalDataset(&out, d, evalDatasetDigest(&d), true); err != nil {
		t.Fatal(err)
	}
	var got evalDatasetDoc
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Schema != schemaEvalDataset || !got.OK || got.Digest != mleval.DatasetDigest(data) || got.EvalSetSHA256 != strings.TrimPrefix(got.Digest, "sha256:") || got.Items != 2 {
		t.Fatalf("digest document = %+v", got)
	}
	if err := evalDatasetDigest(&evalDatasetDoc{Path: filepath.Join(dir, "missing.jsonl")}); exitCodeForError(err) != exitUndetermined {
		t.Fatalf("missing dataset: %v", err)
	}
}

// TestPlanEvalGatesAreDisplayFirst: a declared suite is shown on every
// plan; it weighs on the promotion only where required_gates names it.
func TestPlanEvalGatesAreDisplayFirst(t *testing.T) {
	suites := []EvalSuiteEntity{{Suite: mleval.Suite{Name: "support"}, Gate: "eval:support"}, {Suite: mleval.Suite{Name: "smoke"}}}
	gates := []release.Gate{{Name: "eval:support", Status: release.GateStatusFailed, Summary: "eval support regressed: helpfulness"}}

	got := planEvalGates(suites, nil, gates)
	if len(got) != 2 || got[0].Mode != evalGateDisplay || got[0].Status != "failed" || got[1].Gate != "eval:smoke" || got[1].Status != evalGateMissing {
		t.Fatalf("no policy: %+v", got)
	}
	pol := &release.ShapeDeliveryPolicy{RequiredGates: &release.ShapeRequiredGates{Mode: release.DeliveryEnforce, Names: []string{"eval:smoke"}}}
	got = planEvalGates(suites, pol, gates)
	if got[0].Mode != evalGateDisplay || got[1].Mode != string(release.DeliveryEnforce) {
		t.Fatalf("smoke required: %+v", got)
	}
	pol.RequiredGates.Mode = release.DeliveryOff
	if got = planEvalGates(suites, pol, gates); got[1].Mode != evalGateDisplay {
		t.Fatalf("required_gates off: %+v", got)
	}
	if planEvalGates(nil, pol, gates) != nil {
		t.Fatal("an env with no suite has no eval section")
	}

	var out bytes.Buffer
	renderPlanEvals(&out, planEvalGates(suites, nil, gates))
	text := out.String()
	if !strings.Contains(text, "eval:support display only") || !strings.Contains(text, "eval:smoke display only") || !strings.Contains(text, "no verdict") {
		t.Fatalf("plan text:\n%s", text)
	}
}

// TestEvalsVerbBesideMLEval: `forge evals` is the general verb and `forge
// ml eval` keeps its three verbs (semver: nothing removed).
func TestEvalsVerbBesideMLEval(t *testing.T) {
	names := func(sub []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range sub {
			m[s] = true
		}
		return m
	}
	var evals, mlEval []string
	for _, c := range newEvalsCmd().Commands() {
		evals = append(evals, c.Name())
	}
	for _, c := range newMLEvalCmd().Commands() {
		mlEval = append(mlEval, c.Name())
	}
	e, m := names(evals), names(mlEval)
	for _, want := range []string{"run", "check", "record", "dataset"} {
		if !e[want] {
			t.Errorf("forge evals has no %s (has %v)", want, evals)
		}
	}
	for _, want := range []string{"run", "check", "record"} {
		if !m[want] {
			t.Errorf("forge ml eval lost %s (has %v)", want, mlEval)
		}
	}
	// ml eval run still requires --endpoint; evals run does not.
	mlRun, _, _ := newMLEvalCmd().Find([]string{"run"})
	evRun, _, _ := newEvalsCmd().Find([]string{"run"})
	if ann := mlRun.Flags().Lookup("endpoint").Annotations; len(ann) == 0 {
		t.Error("ml eval run's --endpoint is no longer required")
	}
	if ann := evRun.Flags().Lookup("endpoint").Annotations; len(ann) != 0 {
		t.Error("evals run requires --endpoint")
	}
	for _, f := range []string{"release", "release-digest", "change"} {
		if mlRun.Flags().Lookup(f) == nil || evRun.Flags().Lookup(f) == nil {
			t.Errorf("run lacks --%s", f)
		}
	}
}
