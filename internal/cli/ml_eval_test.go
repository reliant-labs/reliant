package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/reliant-labs/forge/internal/mleval"
	"github.com/reliant-labs/forge/pkg/release"
)

const evalTestDigest = "sha256:" + "aa"

// evalTestRender is an env render declaring suite "support": accuracy over
// all items, recall on segment billing (min 20).
const evalTestRender = `{"output": {"evals": [{
  "name": "support", "gate": "eval:support",
  "eval_set": "oci://reg.example.com/evalsets/support@sha256:aa", "eval_set_digest": "` + evalTestDigest + `",
  "harness": {"image": "ghcr.io/acme/eval:1", "command": [], "args": ["--n", "5"], "env": {"B": "2", "A": "1"},
              "cluster": "", "namespace": "evals", "service_account": "", "timeout_seconds": 600},
  "metrics": [{"name": "accuracy", "max_regression": 0.01, "higher_is_better": true}],
  "segments": [{"name": "billing", "metrics": [{"name": "recall", "higher_is_better": true}], "max_regression": 0.03, "min_samples": 20}],
  "confidence": 0.95}]}}`

func useEvalRender(t *testing.T, raw string) {
	t.Helper()
	prev := mlEvalRender
	t.Cleanup(func() { mlEvalRender = prev })
	mlEvalRender = func(context.Context, string, string) ([]byte, error) { return []byte(raw), nil }
}

// writeEvalResults writes n items; acc(i) and recall(i) (−1 = absent) give
// each item's metrics, and items i >= n-seg are in segment billing.
func writeEvalResults(t *testing.T, path, digest, model string, n, seg int, acc, recall func(int) float64) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, `{"schema":"forge.eval-results/v1","suite":"support","eval_set_digest":%q,"model_digest":%q}`+"\n", digest, model)
	for i := 0; i < n; i++ {
		m := map[string]float64{"accuracy": acc(i)}
		it := map[string]any{"item_id": fmt.Sprintf("q%04d", i), "metrics": m}
		if i >= n-seg {
			it["segments"] = []string{"billing"}
			m["recall"] = recall(i)
		}
		line, _ := json.Marshal(it)
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func evalOne(int) float64 { return 1 }

func evalBit(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

var metav1ListAll = metav1.ListOptions{}

func runEvalCheckJSON(t *testing.T, dir string, o mlEvalCheckOptions) (evalVerdictDoc, int, []byte) {
	t.Helper()
	var out bytes.Buffer
	o.suite, o.jsonOut, o.projectDir, o.stdout = "support", true, dir, &out
	err := runMLEvalCheck(context.Background(), "staging", o)
	var doc evalVerdictDoc
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("--json output is not a document: %v\n%s", jerr, out.String())
	}
	if doc.ExitCode != exitCodeForError(err) {
		t.Fatalf("document exit_code %d, process %d", doc.ExitCode, exitCodeForError(err))
	}
	return doc, exitCodeForError(err), out.Bytes()
}

func TestMLEvalCheckVerdicts(t *testing.T) {
	useEvalRender(t, evalTestRender)
	dir := t.TempDir()
	base := filepath.Join(dir, "base.jsonl")
	writeEvalResults(t, base, evalTestDigest, "sha256:v13", 400, 100, evalOne, evalOne)

	cases := []struct {
		name    string
		digest  string
		seg     int
		acc     func(int) float64
		recall  func(int) float64
		code    int
		verdict mleval.Verdict
		gate    release.GateStatus
	}{
		{"pass", evalTestDigest, 100, evalOne, evalOne, exitOK, mleval.Pass, release.GateStatusPassed},
		{"segment regressed while aggregate flat", evalTestDigest, 100, evalOne, func(i int) float64 { return evalBit(i%4 != 0) }, exitWrong, mleval.Regressed, release.GateStatusFailed},
		{"different eval set is not proven", "sha256:bb", 100, evalOne, evalOne, exitUndetermined, mleval.NotProven, release.GateStatusError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := filepath.Join(t.TempDir(), "cand.jsonl")
			gate := filepath.Join(t.TempDir(), "gate.json")
			writeEvalResults(t, cand, tc.digest, "sha256:v14", 400, tc.seg, tc.acc, tc.recall)
			doc, code, raw := runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: cand, baseline: base, gateJSON: gate})
			if code != tc.code || doc.Verdict != string(tc.verdict) {
				t.Fatalf("exit %d verdict %s (%s), want %d %s", code, doc.Verdict, doc.Reason, tc.code, tc.verdict)
			}
			if doc.Schema != schemaEvalVerdict || doc.Gate != "eval:support" || doc.Candidate.ModelDigest != "sha256:v14" || doc.Baseline.ModelDigest != "sha256:v13" {
				t.Errorf("document head = %+v", doc)
			}
			// The --json document is the gate `env deploy --gate <file>` reads.
			g, err := gateFromDocument(raw, "")
			if err != nil {
				t.Fatalf("verdict document is not a gate: %v", err)
			}
			if g.Name != "eval:support" || g.Status != tc.gate {
				t.Errorf("gate = %s %s, want eval:support %s", g.Name, g.Status, tc.gate)
			}
			// --gate-json writes the same gate.
			wrote, err := gateFromDocumentFile(gate, "")
			if err != nil || wrote.Name != g.Name || wrote.Status != g.Status {
				t.Errorf("--gate-json gate = %+v, %v; want %s %s", wrote, err, g.Name, g.Status)
			}
			// And --gate <file> on a promote resolves it the same way.
			promoted, err := parsePromoteGate(gate)
			if err != nil || promoted.Name != "eval:support" {
				t.Errorf("promote --gate %s = %+v, %v", gate, promoted, err)
			}
		})
	}
}

func TestMLEvalCheckNullMeasurementsCannotPass(t *testing.T) {
	useEvalRender(t, evalTestRender)
	for _, nullSide := range []string{"candidate", "baseline"} {
		t.Run(nullSide, func(t *testing.T) {
			dir := t.TempDir()
			base, cand := filepath.Join(dir, "base.jsonl"), filepath.Join(dir, "cand.jsonl")
			zero := func(int) float64 { return 0 }
			writeEvalResults(t, base, evalTestDigest, "sha256:base", 100, 30, zero, zero)
			writeEvalResults(t, cand, evalTestDigest, "sha256:cand", 100, 30, zero, zero)
			path := cand
			if nullSide == "baseline" {
				path = base
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			data = bytes.ReplaceAll(data, []byte(`"accuracy":0`), []byte(`"accuracy":null`))
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			gate := filepath.Join(dir, "gate.json")
			doc, code, raw := runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: cand, baseline: base, gateJSON: gate})
			if code != exitUndetermined || !strings.Contains(doc.Error, "null") {
				t.Fatalf("null %s: exit %d document %+v", nullSide, code, doc)
			}
			if g, err := gateFromDocument(raw, ""); err != nil || g.Status != release.GateStatusError {
				t.Errorf("gate = %+v, %v", g, err)
			}
			if g, err := gateFromDocumentFile(gate, ""); err != nil || g.Status != release.GateStatusError {
				t.Errorf("--gate-json gate = %+v, %v", g, err)
			}
		})
	}
}

func TestMLEvalCheckBaselineByEnv(t *testing.T) {
	useEvalRender(t, evalTestRender)
	dir := t.TempDir()
	saved := filepath.Join(evalResultsDir(dir, "prod", "support"), "latest.jsonl")
	if err := os.MkdirAll(filepath.Dir(saved), 0o755); err != nil {
		t.Fatal(err)
	}
	writeEvalResults(t, saved, evalTestDigest, "sha256:prod", 100, 30, evalOne, evalOne)
	cand := filepath.Join(dir, "cand.jsonl")
	writeEvalResults(t, cand, evalTestDigest, "sha256:v14", 100, 30, evalOne, evalOne)
	doc, code, _ := runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: cand, baseline: "prod"})
	if code != exitOK || doc.Baseline.ModelDigest != "sha256:prod" {
		t.Fatalf("exit %d baseline %+v (%s)", code, doc.Baseline, doc.Error)
	}
	doc, code, _ = runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: cand, baseline: "staging"})
	if code != exitUndetermined || doc.Verdict != "" || len(doc.Suggested) == 0 || !strings.Contains(doc.Error, "no results saved") {
		t.Errorf("missing env baseline: exit %d doc %+v", code, doc)
	}
}

func TestMLEvalCheckUnknownSuiteIsUndetermined(t *testing.T) {
	useEvalRender(t, `{"output": {}}`)
	dir := t.TempDir()
	f := filepath.Join(dir, "r.jsonl")
	writeEvalResults(t, f, evalTestDigest, "", 10, 0, evalOne, evalOne)
	doc, code, raw := runEvalCheckJSON(t, dir, mlEvalCheckOptions{candidate: f, baseline: f})
	if code != exitUndetermined || !strings.Contains(doc.Error, "declares no eval suite") {
		t.Fatalf("exit %d error %q", code, doc.Error)
	}
	// A check that could not judge is an error gate, never a pass.
	if g, err := gateFromDocument(raw, ""); err != nil || g.Status != release.GateStatusError {
		t.Errorf("gate = %+v, %v", g, err)
	}
}

func TestMLEvalCheckWarnsAboutUndeclaredSegments(t *testing.T) {
	s := mleval.Suite{Name: "support", Segments: []mleval.Segment{{Name: "billing"}}}
	r := mleval.Results{Items: []mleval.Item{{ID: "a", Segments: []string{"billing", "biling"}}}}
	if w := undeclaredSegments(s, r, r); len(w) != 1 || !strings.Contains(w[0], `"biling"`) {
		t.Errorf("warnings = %v", w)
	}
}

func TestRenderEvalJob(t *testing.T) {
	suite, err := evalSuiteFromRender([]byte(evalTestRender), "staging", "support")
	if err != nil {
		t.Fatal(err)
	}
	job := renderEvalJob("staging", suite, evalJobInputs{Endpoint: "http://vllm.models:8000/v1", Model: "opt-125m", ModelDigest: "sha256:m", RunID: "20261202T101010-ABC"})
	if job.Name != "forge-eval-support-20261202t101010-abc" || job.Namespace != "evals" {
		t.Errorf("job %s/%s", job.Namespace, job.Name)
	}
	if *job.Spec.BackoffLimit != 0 || *job.Spec.ActiveDeadlineSeconds != 600 || job.Spec.Template.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Errorf("job spec = %+v", job.Spec)
	}
	if job.Labels[evalLabelSuite] != "support" || job.Labels[evalLabelEnv] != "staging" || job.Labels[evalLabelManagedBy] != "forge" {
		t.Errorf("labels = %v", job.Labels)
	}
	c := job.Spec.Template.Spec.Containers[0]
	var names []string
	env := map[string]string{}
	for _, e := range c.Env {
		names = append(names, e.Name)
		env[e.Name] = e.Value
	}
	if strings.Join(names[:2], ",") != "A,B" {
		t.Errorf("declared env not sorted first: %v", names)
	}
	want := map[string]string{
		"FORGE_EVAL_ENDPOINT": "http://vllm.models:8000/v1", "FORGE_EVAL_SET_DIGEST": evalTestDigest,
		"FORGE_EVAL_SUITE": "support", "FORGE_EVAL_MODEL": "opt-125m", "FORGE_EVAL_MODEL_DIGEST": "sha256:m",
		"FORGE_EVAL_SET": "oci://reg.example.com/evalsets/support@sha256:aa",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("env %s = %q, want %q", k, env[k], v)
		}
	}
	if c.Image != "ghcr.io/acme/eval:1" || strings.Join(c.Args, " ") != "--n 5" {
		t.Errorf("container = %+v", c)
	}
	longSuite := renderedEvalSuite{Suite: mleval.Suite{Name: strings.Repeat("s", 58)}}
	var previous string
	for _, runID := range []string{"20261202t101010-abcdef", "20261202t101010-123456"} {
		long := renderEvalJob("staging", longSuite, evalJobInputs{RunID: runID})
		if len(long.Name) > 63 || long.Namespace != "default" {
			t.Errorf("long name %q (%d) ns %q", long.Name, len(long.Name), long.Namespace)
		}
		if !strings.HasSuffix(long.Name, "-"+runID) || long.Name == previous {
			t.Errorf("long suite lost unique run suffix: %q (previous %q)", long.Name, previous)
		}
		previous = long.Name
	}
}

// completingClient is a fake cluster whose Jobs finish with cond as soon as
// they are created.
func completingClient(cond batchv1.JobConditionType) *fake.Clientset {
	kube := fake.NewClientset()
	kube.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		job := a.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		job.Status.Conditions = []batchv1.JobCondition{{Type: cond, Status: corev1.ConditionTrue}}
		return false, nil, nil
	})
	return kube
}

func TestMLEvalRun(t *testing.T) {
	useEvalRender(t, evalTestRender)
	results := `{"schema":"forge.eval-results/v1","suite":"support","eval_set_digest":"` + evalTestDigest + `","model_digest":"sha256:m"}` + "\n" +
		`{"item_id":"a","metrics":{"accuracy":1}}` + "\n" + `{"item_id":"b","metrics":{"accuracy":0}}`
	logOf := func(s string) func(context.Context, kubernetes.Interface, string, string) (string, error) {
		return func(context.Context, kubernetes.Interface, string, string) (string, error) { return s, nil }
	}

	t.Run("collects and saves the results", func(t *testing.T) {
		dir := t.TempDir()
		kube := completingClient(batchv1.JobComplete)
		var out bytes.Buffer
		err := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{
			suite: "support", endpoint: "http://e", projectDir: dir, stdout: &out, jsonOut: true, runID: "r1", kube: kube,
			podLogs: logOf("loading\n" + mleval.BeginMarker + "\n" + results + "\n" + mleval.EndMarker + "\ndone\n"),
		})
		if err != nil {
			t.Fatalf("run: %v\n%s", err, out.String())
		}
		var doc evalRunDoc
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Items != 2 || doc.Job != "forge-eval-support-r1" || doc.Namespace != "evals" || doc.ModelDigest != "sha256:m" {
			t.Errorf("doc = %+v", doc)
		}
		for _, p := range []string{doc.Results, filepath.Join(evalResultsDir(dir, "staging", "support"), "latest.jsonl")} {
			if r, err := readEvalResults(p); err != nil || len(r.Items) != 2 {
				t.Errorf("%s: %v %+v", p, err, r)
			}
		}
		// The finished Job is deleted unless --keep.
		if jobs, _ := kube.BatchV1().Jobs("evals").List(context.Background(), metav1ListAll); len(jobs.Items) != 0 {
			t.Errorf("job left behind: %d", len(jobs.Items))
		}
	})

	for _, tc := range []struct {
		name, log string
		cond      batchv1.JobConditionType
		code      int
		msg       string
	}{
		{"a failed job", "boom", batchv1.JobFailed, exitUndetermined, "failed"},
		{"no results block", "nothing here", batchv1.JobComplete, exitUndetermined, "printed no results"},
		{"wrong eval set", mleval.BeginMarker + "\n" + strings.Replace(results, evalTestDigest, "sha256:zz", 1) + "\n" + mleval.EndMarker, batchv1.JobComplete, exitWrong, "declares"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runMLEvalRun(context.Background(), "staging", mlEvalRunOptions{
				suite: "support", endpoint: "http://e", projectDir: t.TempDir(), stdout: &bytes.Buffer{}, runID: "r2",
				kube: completingClient(tc.cond), podLogs: logOf(tc.log),
			})
			if exitCodeForError(err) != tc.code || err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Errorf("err = %v (exit %d), want exit %d containing %q", err, exitCodeForError(err), tc.code, tc.msg)
			}
		})
	}
}

func TestMLEvalRecord(t *testing.T) {
	dir := t.TempDir()
	verdict := filepath.Join(dir, "v.json")
	if err := os.WriteFile(verdict, []byte(`{"schema":"forge.eval-verdict/v1","ok":true,"exit_code":0,"gate":"eval:support","suite":"support","verdict":"pass"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := evalRecorder
	t.Cleanup(func() { evalRecorder = prev })

	var sent evalRecordRequest
	evalRecorder = func(_ context.Context, _ string, req, out any) error {
		sent = req.(evalRecordRequest)
		out.(*evalRecordResponse).EvalRunID = "er_1"
		return nil
	}
	var buf bytes.Buffer
	if err := runMLEvalRecord(context.Background(), "staging", mlEvalRecordOptions{verdict: verdict, samplesURI: "gs://b/s", stdout: &buf}); err != nil {
		t.Fatal(err)
	}
	if sent.Env != "staging" || sent.SamplesURI != "gs://b/s" || !strings.Contains(sent.VerdictJSON, `"verdict":"pass"`) || !strings.Contains(buf.String(), "er_1") {
		t.Errorf("sent %+v, printed %q", sent, buf.String())
	}

	evalRecorder = func(context.Context, string, any, any) error { return errors.New("unimplemented: no such procedure") }
	if err := runMLEvalRecord(context.Background(), "staging", mlEvalRecordOptions{verdict: verdict, stdout: &buf}); exitCodeForError(err) != exitUndetermined {
		t.Errorf("unsupported server: %v", err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"schema":"forge.obs.check/v1"}`), 0o644)
	if err := runMLEvalRecord(context.Background(), "staging", mlEvalRecordOptions{verdict: bad, stdout: &buf}); exitCodeForError(err) != exitWrong {
		t.Errorf("non-verdict document: %v", err)
	}
}
