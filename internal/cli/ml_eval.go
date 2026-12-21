package cli

// `forge ml eval`: an eval suite as a promotion gate (docs/proposals/ml-mvp.md
// §2.5, decisions 22, 51, 52).
//
//	forge ml eval run   <env> --suite <s> --endpoint <url>      the harness, as a Job in the env's cluster
//	forge ml eval check <env> --suite <s> --candidate <f> --baseline <f|env> [--json]
//	forge ml eval record <env> --verdict <f>                    the verdict, to the env's control plane
//
// The suite is declared on the env's Bundle (`evals`, kcl/eval.k) and read
// from its render. check is fully local (start anywhere): it needs no control
// plane, and its `forge.eval-verdict/v1` document is what `forge env deploy
// <env> <v> --gate verdict.json` carries as the `eval:<suite>` gate. The gate
// is display-only until the env names it in delivery_policy.required_gates.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/mleval"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/release"
)

// schemaEvalVerdict names `forge ml eval check --json`'s document.
const schemaEvalVerdict = "forge.eval-verdict/v1"

// evalGatePrefix makes a suite's gate name: eval:<suite>.
const evalGatePrefix = "eval:"

func newMLEvalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Judge a model release on an eval suite: run the harness, check candidate against baseline, record the verdict",
		Long: `Judge a model release on an eval suite declared on the env's Bundle (` + "`evals`" + `).

  run     runs the suite's harness as a Kubernetes Job in the env's cluster against
          an endpoint, and saves its per-item results (forge.eval-results/v1 JSONL)
  check   compares a candidate's results with a baseline's, per item, for the
          aggregate and every segment: exit 0 pass, 1 regressed, 2 not proven
  record  sends a verdict to the env's control plane

A metric regresses only when the drop exceeds both its confidence interval and
its max_regression; one failing segment fails the verdict; a segment under its
min_samples is not proven. The verdict gates a promotion only when the env names
` + "`eval:<suite>`" + ` in delivery_policy.required_gates:

  ` + Name() + ` ml eval check staging --suite support --candidate cand.jsonl --baseline prod --json > verdict.json
  ` + Name() + ` env deploy prod v14 --gate verdict.json`,
	}
	cmd.AddCommand(newMLEvalCheckCmd(), newMLEvalRunCmd(), newMLEvalRecordCmd())
	return cmdutil.StrictGroup(cmd)
}

// ─── the suite, as rendered ─────────────────────────────────────────────────

// EvalSuiteEntity is one output.evals[] entry (kcl/eval.k _eval_render): a
// declared eval suite, its gate, eval set and harness, and its judging rule.
type EvalSuiteEntity struct {
	mleval.Suite
	Gate    string            `json:"gate"`
	EvalSet string            `json:"eval_set"`
	Harness EvalHarnessEntity `json:"harness"`
}

// EvalHarnessEntity is a suite's harness: an image run as a Job, or a
// command (Exec) run where `forge evals run` runs.
type EvalHarnessEntity struct {
	Image          string            `json:"image"`
	Exec           []string          `json:"exec"`
	Command        []string          `json:"command"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	Cluster        string            `json:"cluster"`
	Namespace      string            `json:"namespace"`
	ServiceAccount string            `json:"service_account"`
	TimeoutSeconds int               `json:"timeout_seconds"`
}

// mlEvalRender renders an env; tests replace it.
var mlEvalRender = func(ctx context.Context, projectDir, env string) ([]byte, error) {
	return renderKCLRawHook(ctx, projectDir, env)
}

// evalSuiteFromRender finds suite in an env's render.
func evalSuiteFromRender(raw []byte, env, suite string) (EvalSuiteEntity, error) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return EvalSuiteEntity{}, fmt.Errorf("env %s's render is not JSON: %w", env, err)
	}
	if inner, ok := wrapper["output"]; ok && len(inner) > 0 {
		wrapper = nil
		if err := json.Unmarshal(inner, &wrapper); err != nil {
			return EvalSuiteEntity{}, fmt.Errorf("env %s's render output is not an object: %w", env, err)
		}
	}
	var suites []EvalSuiteEntity
	if evals, ok := wrapper["evals"]; ok {
		if err := json.Unmarshal(evals, &suites); err != nil {
			return EvalSuiteEntity{}, fmt.Errorf("env %s's evals did not parse: %w", env, err)
		}
	}
	var names []string
	for _, s := range suites {
		if s.Name == suite {
			return s, nil
		}
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return EvalSuiteEntity{}, fmt.Errorf("env %s declares no eval suite: add `evals = [forge.EvalSuite {name = %q, ...}]` to deploy/kcl/%s/main.k", env, suite, env)
	}
	return EvalSuiteEntity{}, fmt.Errorf("env %s declares no eval suite %q (it declares %s)", env, suite, strings.Join(names, ", "))
}

func loadEvalSuite(ctx context.Context, projectDir, env, suite string) (EvalSuiteEntity, error) {
	if projectDir == "" {
		root, err := projectRoot()
		if err != nil {
			return EvalSuiteEntity{}, fmt.Errorf("an eval suite is declared on an env's Bundle: run inside a forge project: %w", err)
		}
		projectDir = root
	}
	raw, err := mlEvalRender(ctx, projectDir, env)
	if err != nil {
		return EvalSuiteEntity{}, fmt.Errorf("render env %s: %w", env, err)
	}
	return evalSuiteFromRender(raw, env, suite)
}

// evalResultsDir is where `run` saves results and `--baseline <env>` reads
// them: .forge/evals/<env>/<suite>/.
func evalResultsDir(projectDir, env, suite string) string {
	return filepath.Join(projectDir, ".forge", "evals", env, suite)
}

// ─── check ──────────────────────────────────────────────────────────────────

type mlEvalCheckOptions struct {
	suite      string
	candidate  string
	baseline   string
	jsonOut    bool
	gateJSON   string
	projectDir string
	stdout     io.Writer
}

// evalVerdictDoc is the forge.eval-verdict/v1 document.
type evalVerdictDoc struct {
	obsout.Head
	Gate          string         `json:"gate"`
	Env           string         `json:"env"`
	Suite         string         `json:"suite"`
	Verdict       string         `json:"verdict,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	Method        string         `json:"method,omitempty"`
	Confidence    float64        `json:"confidence,omitempty"`
	EvalSetDigest string         `json:"eval_set_digest,omitempty"`
	Candidate     *evalSideDoc   `json:"candidate,omitempty"`
	Baseline      *evalSideDoc   `json:"baseline,omitempty"`
	Unpaired      *evalUnpaired  `json:"unpaired,omitempty"`
	Scopes        []mleval.Scope `json:"scopes,omitempty"`
	Failing       []string       `json:"failing,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
	Suggested     []string       `json:"suggested,omitempty"`
}

type evalSideDoc struct {
	Results       string `json:"results"`
	ModelDigest   string `json:"model_digest,omitempty"`
	Model         string `json:"model,omitempty"`
	EvalSetDigest string `json:"eval_set_digest"`
	Items         int    `json:"items"`
	// Subject is what the side's results evaluated: a model, a release or
	// a Change variant (decision 10). Absent when its header names none.
	Subject *mleval.Subject `json:"subject,omitempty"`
}

type evalUnpaired struct {
	CandidateOnly int `json:"candidate_only"`
	BaselineOnly  int `json:"baseline_only"`
}

func newMLEvalCheckCmd() *cobra.Command {
	o := mlEvalCheckOptions{}
	cmd := &cobra.Command{
		Use:   "check <env> --suite <suite> --candidate <results.jsonl> --baseline <results.jsonl|env>",
		Short: "Compare a candidate's eval results with a baseline's: exit 0 pass, 1 regressed, 2 not proven",
		Long: `Compare a candidate's per-item eval results with a baseline's on the same eval
set, under the suite env declares (Bundle.evals).

Per item, Δ = candidate − baseline; for the aggregate and every segment the
verdict is a paired t interval of mean(Δ) at the suite's confidence. A metric
regresses only when the interval excludes zero on the wrong side AND the drop
exceeds max_regression. Any regressed scope fails the verdict. A segment with
fewer than min_samples paired items, results on different eval-set digests, or
items present on one side only are not proven.

--baseline is a results file, or an env name: the newest results ` + "`ml eval run`" + `
saved for that env (.forge/evals/<env>/<suite>/latest.jsonl).

Exit codes (the same as ` + "`obs check`" + `):
  0  pass
  1  regressed
  2  not proven, or the inputs could not be read

The --json document (forge.eval-verdict/v1) is a gate: ` + "`" + Name() + ` env deploy <env> <v> --gate verdict.json` + "`" + `
carries it as eval:<suite>, which gates only an env that names it in
delivery_policy.required_gates.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.stdout = cmd.OutOrStdout()
			return runMLEvalCheck(cmd.Context(), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.suite, "suite", "", "the eval suite (Bundle.evals[].name)")
	f.StringVar(&o.candidate, "candidate", "", "the candidate's results (forge.eval-results/v1 JSONL)")
	f.StringVar(&o.baseline, "baseline", "", "the baseline's results file, or an env whose saved results to use")
	f.BoolVar(&o.jsonOut, "json", false, "print the forge.eval-verdict/v1 document")
	f.StringVar(&o.gateJSON, "gate-json", "", "also write the verdict to `FILE` as a gate document")
	_ = cmd.MarkFlagRequired("suite")
	_ = cmd.MarkFlagRequired("candidate")
	_ = cmd.MarkFlagRequired("baseline")
	return cmd
}

func runMLEvalCheck(ctx context.Context, env string, o mlEvalCheckOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	doc, err := mlEvalCheck(ctx, env, o)
	if o.gateJSON != "" {
		if gerr := writeGateWithRun(o.gateJSON, gateWindow(evalGateOf(doc, err), started, time.Now())); gerr != nil {
			err = errors.Join(err, gerr)
		}
	}
	doc.Stamp(schemaEvalVerdict, err)
	if o.jsonOut {
		if werr := writeJSONDocument(o.stdout, doc); werr != nil {
			return errors.Join(err, werr)
		}
		return err
	}
	writeEvalVerdictText(o.stdout, doc)
	return err
}

// mlEvalCheck judges and returns the document with the error the process
// exits with: nil on pass, exitWrong on regressed, exitUndetermined on not
// proven or unreadable inputs.
func mlEvalCheck(ctx context.Context, env string, o mlEvalCheckOptions) (evalVerdictDoc, error) {
	doc := evalVerdictDoc{Gate: evalGatePrefix + o.suite, Env: env, Suite: o.suite}
	undetermined := func(err error) (evalVerdictDoc, error) {
		return doc, exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	if o.projectDir == "" {
		root, err := projectRoot()
		if err != nil {
			return undetermined(fmt.Errorf("an eval suite is declared on an env's Bundle: run inside a forge project: %w", err))
		}
		o.projectDir = root
	}
	suite, err := loadEvalSuite(ctx, o.projectDir, env, o.suite)
	if err != nil {
		return undetermined(err)
	}
	baselinePath := o.baseline
	if _, statErr := os.Stat(baselinePath); statErr != nil && !strings.ContainsAny(baselinePath, `/\.`) {
		baselinePath = filepath.Join(evalResultsDir(o.projectDir, baselinePath, o.suite), "latest.jsonl")
		if _, err := os.Stat(baselinePath); err != nil {
			doc.Suggested = []string{fmt.Sprintf("%s ml eval run %s --suite %s --endpoint <baseline endpoint>", Name(), o.baseline, o.suite)}
			return undetermined(fmt.Errorf("--baseline %s: no results saved for env %s (%s); run the suite against it first, or pass a results file", o.baseline, o.baseline, baselinePath))
		}
	}
	cand, err := readEvalResults(o.candidate)
	if err != nil {
		return undetermined(fmt.Errorf("--candidate: %w", err))
	}
	base, err := readEvalResults(baselinePath)
	if err != nil {
		return undetermined(fmt.Errorf("--baseline: %w", err))
	}
	doc.Candidate = sideDoc(o.candidate, cand)
	doc.Baseline = sideDoc(baselinePath, base)
	doc.Warnings = undeclaredSegments(suite.Suite, cand, base)

	r := mleval.Judge(suite.Suite, cand, base)
	doc.Verdict, doc.Reason, doc.Method, doc.Confidence = string(r.Verdict), r.Reason, r.Method, r.Confidence
	doc.EvalSetDigest = suite.EvalSetDigest
	doc.Unpaired = &evalUnpaired{CandidateOnly: r.CandidateOnly, BaselineOnly: r.BaselineOnly}
	doc.Scopes, doc.Failing = r.Scopes, r.Failing
	switch r.Verdict {
	case mleval.Regressed:
		return doc, exitCodeError{code: exitWrong, msg: "eval " + o.suite + " " + r.Reason, verdict: true}
	case mleval.NotProven:
		return doc, exitCodeError{code: exitUndetermined, msg: "eval " + o.suite + " " + r.Reason, verdict: true}
	}
	return doc, nil
}

func readEvalResults(path string) (mleval.Results, error) {
	f, err := os.Open(path)
	if err != nil {
		return mleval.Results{}, err
	}
	defer func() { _ = f.Close() }()
	r, err := mleval.ParseResults(f)
	if err != nil {
		return mleval.Results{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func sideDoc(path string, r mleval.Results) *evalSideDoc {
	return &evalSideDoc{Results: path, ModelDigest: r.Header.ModelDigest, Model: r.Header.Model,
		EvalSetDigest: r.Header.EvalSetDigest, Items: len(r.Items), Subject: r.Header.Subject()}
}

// undeclaredSegments warns about segments the results carry but the suite
// never judges: usually a typo between the harness and the declaration.
func undeclaredSegments(s mleval.Suite, cand, base mleval.Results) []string {
	declared := map[string]bool{}
	for _, g := range s.Segments {
		declared[g.Name] = true
	}
	var out []string
	for _, name := range mleval.SegmentsOf(append(append([]mleval.Item{}, cand.Items...), base.Items...)) {
		if !declared[name] {
			out = append(out, fmt.Sprintf("results tag segment %q, which suite %s does not declare: it is not judged", name, s.Name))
		}
	}
	return out
}

// evalGateOf is the gate a verdict document attests to: pass → passed,
// regressed → failed, anything else → error (could not reach a verdict).
func evalGateOf(doc evalVerdictDoc, verr error) release.Gate {
	g := release.Gate{Name: doc.Gate, Status: release.GateStatusError, Details: evalGateDetails(doc)}
	switch mleval.Verdict(doc.Verdict) {
	case mleval.Pass:
		g.Status, g.Summary = release.GateStatusPassed, "eval "+doc.Suite+" passed: "+doc.Reason
	case mleval.Regressed:
		g.Status, g.Summary = release.GateStatusFailed, "eval "+doc.Suite+" "+doc.Reason
	case mleval.NotProven:
		g.Summary = "eval " + doc.Suite + " " + doc.Reason
	default:
		g.Summary = "eval " + doc.Suite + ": could not judge: " + checkErrText(verr)
	}
	return g
}

func evalGateDetails(doc evalVerdictDoc) map[string]any {
	d := map[string]any{"suite": doc.Suite, "verdict": doc.Verdict, "eval_set_digest": doc.EvalSetDigest}
	if doc.Candidate != nil {
		d["candidate_model_digest"] = doc.Candidate.ModelDigest
		if s := doc.Candidate.Subject; s != nil {
			d["candidate_subject"] = string(s.Kind) + ":" + s.ID
		}
	}
	if doc.Baseline != nil {
		d["baseline_model_digest"] = doc.Baseline.ModelDigest
		if s := doc.Baseline.Subject; s != nil {
			d["baseline_subject"] = string(s.Kind) + ":" + s.ID
		}
	}
	if len(doc.Failing) > 0 {
		d["failing"] = doc.Failing
	}
	return d
}

func writeEvalVerdictText(w io.Writer, doc evalVerdictDoc) {
	if doc.Verdict == "" {
		return
	}
	fmt.Fprintf(w, "eval %s on %s: %s\n", doc.Suite, doc.Env, strings.ToUpper(doc.Verdict))
	if doc.Candidate != nil && doc.Baseline != nil {
		fmt.Fprintf(w, "  candidate %s (%d items)  baseline %s (%d items)  eval set %s\n",
			evalSideName(doc.Candidate), doc.Candidate.Items, evalSideName(doc.Baseline), doc.Baseline.Items, evalOrDash(doc.EvalSetDigest))
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "  SCOPE\tMETRIC\tN\tBASELINE\tCANDIDATE\tΔ\t%.0f%% CI OF Δ\tVERDICT\n", doc.Confidence*100)
	for _, s := range doc.Scopes {
		scope := "all items"
		if s.Scope == "segment" {
			scope = "segment " + s.Segment
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%.4f\t%.4f\t%+.4f\t[%+.4f, %+.4f]\t%s\n",
			scope, s.Metric, s.N, s.BaselineMean, s.CandidateMean, s.Delta, s.CILow, s.CIHigh, s.Verdict)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "  %s\n", doc.Reason)
	for _, warn := range doc.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", warn)
	}
}

// evalSideName is how the text verdict names a side: its subject, else its
// model digest.
func evalSideName(side *evalSideDoc) string {
	if s := side.Subject; s != nil && s.Kind != mleval.SubjectModel {
		return string(s.Kind) + " " + s.ID
	}
	return evalOrDash(side.ModelDigest)
}

func evalOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ─── record ─────────────────────────────────────────────────────────────────

// evalRecordProcedure is the control plane's recording rpc. A control plane
// that predates it answers Unimplemented / 404, which record reports as exit
// 2 ("this control plane cannot record eval runs yet"), never as a failure of
// the release.
const evalRecordProcedure = "/controlplane.v1.MlEarlyAccessService/RecordMlEvalRun"

type mlEvalRecordOptions struct {
	verdict    string
	samplesURI string
	// release files a verdict whose candidate named no release against one
	// (`forge evals record --release v1.4.0`).
	release string
	jsonOut bool
	stdout  io.Writer
}

// evalRecorder sends one record request; tests replace it.
var evalRecorder = func(ctx context.Context, env string, req, out any) error {
	root, err := projectRoot()
	if err != nil {
		return err
	}
	entities, err := RenderKCL(ctx, root, env)
	if err != nil {
		return fmt.Errorf("render deploy/kcl/%s: %w", env, err)
	}
	decl := declarationFromEntities(entities)
	if decl == nil {
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s has no control plane to record into: the verdict document is the record (keep it beside the release)", env)}
	}
	ep, err := projectEndpoint(env, decl)
	if err != nil {
		return err
	}
	cred, err := cloud.ResolveCredential("", ep)
	if err != nil {
		return err
	}
	return cloud.NewClient(ep, cred).Call(ctx, evalRecordProcedure, req, out)
}

func newMLEvalRecordCmd() *cobra.Command {
	o := mlEvalRecordOptions{}
	cmd := &cobra.Command{
		Use:   "record <env> --verdict <verdict.json>",
		Short: "Send an eval verdict (and its per-segment results) to the env's control plane",
		Long: `Send a forge.eval-verdict/v1 document to the env's control plane, against the
candidate's model digest, so the console shows it beside the release.

Samples stay in your bucket: --samples-uri records only where they are.
A control plane without eval recording answers exit 2; ` + "`ml eval check`" + ` and
the gate work without it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.stdout = cmd.OutOrStdout()
			return runMLEvalRecord(cmd.Context(), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.verdict, "verdict", "", "the forge.eval-verdict/v1 document that ml eval check --json wrote")
	f.StringVar(&o.samplesURI, "samples-uri", "", "where the run's per-item samples live (your bucket); only the URI is recorded")
	f.StringVar(&o.release, "release", "", "file the verdict against this release (an app's version) when its candidate names none")
	f.BoolVar(&o.jsonOut, "json", false, "print the control plane's answer as JSON")
	_ = cmd.MarkFlagRequired("verdict")
	return cmd
}

// evalRecordRequest is RecordMlEvalRunRequest's JSON. The verdict travels
// as the document's own text, so the control plane decodes it with its own
// types and a newer forge's extra keys never break an older server.
type evalRecordRequest struct {
	Env         string `json:"env"`
	VerdictJSON string `json:"verdictJson"`
	SamplesURI  string `json:"samplesUri,omitempty"`
}

type evalRecordResponse struct {
	EvalRunID string `json:"evalRunId"`
}

func runMLEvalRecord(ctx context.Context, env string, o mlEvalRecordOptions) error {
	data, err := os.ReadFile(o.verdict)
	if err != nil {
		return exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	var probe struct {
		Schema  string `json:"schema"`
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal(data, &probe); err != nil || probe.Schema != schemaEvalVerdict {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s is not a %s document", o.verdict, schemaEvalVerdict)}
	}
	if probe.Verdict == "" {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s reached no verdict (its check could not read its inputs): nothing to record", o.verdict)}
	}
	if o.release != "" {
		if data, err = withCandidateRelease(data, o.release); err != nil {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--release: %v", err)}
		}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return exitCodeError{code: exitWrong, msg: err.Error()}
	}
	var resp evalRecordResponse
	err = evalRecorder(ctx, env, evalRecordRequest{Env: env, VerdictJSON: compact.String(), SamplesURI: o.samplesURI}, &resp)
	if err != nil {
		if evalRecordUnsupported(err) {
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s's control plane cannot record eval runs yet (%v): the verdict document and the gate still work", env, err)}
		}
		return err
	}
	if o.jsonOut {
		return writeJSONDocument(o.stdout, map[string]any{"ok": true, "exit_code": 0, "env": env, "eval_run_id": resp.EvalRunID})
	}
	fmt.Fprintf(o.stdout, "recorded eval run %s on %s\n", resp.EvalRunID, env)
	return nil
}

// withCandidateRelease returns the verdict document with its candidate
// filed against release: the candidate's subject becomes the release (or,
// for a Change variant, gains it). A candidate that already names another
// release is refused. Every other key is kept.
func withCandidateRelease(data []byte, release string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	cand, _ := doc["candidate"].(map[string]any)
	if cand == nil {
		return nil, fmt.Errorf("the verdict has no candidate to file against %s", release)
	}
	subject, _ := cand["subject"].(map[string]any)
	if subject == nil {
		subject = map[string]any{}
	}
	if have, _ := subject["release"].(string); have != "" && have != release {
		return nil, fmt.Errorf("the verdict's candidate was evaluated as release %s, not %s", have, release)
	}
	subject["release"] = release
	if kind, _ := subject["kind"].(string); kind != string(mleval.SubjectChangeVariant) {
		subject["kind"], subject["id"] = string(mleval.SubjectRelease), release
	}
	cand["subject"] = subject
	return json.Marshal(doc)
}

func evalRecordUnsupported(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unimplemented") || strings.Contains(msg, "404") || strings.Contains(msg, "not found")
}

// ─── saving results ─────────────────────────────────────────────────────────

// saveEvalResults writes results under .forge/evals/<env>/<suite>/<run>.jsonl
// and latest.jsonl (or to out), returning the path written.
func saveEvalResults(projectDir, env, suite, runID, out string, data []byte) (string, error) {
	if out == "" {
		dir := evalResultsDir(projectDir, env, suite)
		out = filepath.Join(dir, runID+".jsonl")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		if err := atomicfile.WriteFile(filepath.Join(dir, "latest.jsonl"), data, 0o644); err != nil {
			return "", err
		}
	}
	return out, atomicfile.WriteFile(out, data, 0o644)
}
