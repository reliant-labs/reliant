package evaluatorsdecl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

const example = `version: 1
evaluators:
  helpfulness:
    description: Is the reply helpful to a support customer?
    score: {name: helpfulness, type: numeric}
    filter: {workflow: support}
    judge:
      model: claude-haiku-4-5
      rubric: evals/rubrics/helpfulness.md
  tone:
    score: {type: categorical, categories: [friendly, neutral, rude]}
    judge: {model: claude-haiku-4-5, rubric: evals/rubrics/tone.md}
    sample_rate: 0.5
`

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoad(t *testing.T) {
	if got, err := Load(t.TempDir()); got != nil || err != nil {
		t.Fatalf("no evals.yaml: %v, %v", got, err)
	}
	dir := writeProject(t, map[string]string{
		FileName:                       example,
		"evals/rubrics/helpfulness.md": "Score 1 when the reply resolves the question.\n",
		"evals/rubrics/tone.md":        "Label the reply's tone.\n",
	})
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := got["helpfulness"]
	if h.Filter.Operation != "chat" || h.Filter.Workflow != "support" || h.SampleRate != DefaultSampleRate ||
		h.Judge.Rubric != "Score 1 when the reply resolves the question.\n" || len(h.Judge.RubricSHA256) != 64 || h.Version != release.EvaluatorVersion(h) {
		t.Fatalf("helpfulness = %+v", h)
	}
	tone := got["tone"]
	if tone.Score.Name != "tone" || tone.SampleRate != 0.5 || len(tone.Score.Categories) != 3 {
		t.Fatalf("tone = %+v", tone)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, Evaluators: got}).Validate(); err != nil {
		t.Fatalf("the shape does not validate: %v", err)
	}
}

func TestLoadRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml  string
		files map[string]string
		want  string
	}{
		"missing rubric":   {example, map[string]string{"evals/rubrics/tone.md": "x"}, `evaluator "helpfulness": judge.rubric "evals/rubrics/helpfulness.md" does not exist`},
		"unknown field":    {"version: 1\nevaluators:\n  a:\n    judges: {}\n", nil, "judges"},
		"bad version":      {"version: 2\n", nil, "version 2 is not supported"},
		"bad score type":   {"version: 1\nevaluators:\n  a:\n    score: {type: stars}\n    judge: {model: m, rubric: r.md}\n", map[string]string{"r.md": "x"}, "stars"},
		"rubric escapes":   {"version: 1\nevaluators:\n  a:\n    score: {type: boolean}\n    judge: {model: m, rubric: ../r.md}\n", nil, "not a clean path"},
		"rate above one":   {"version: 1\nevaluators:\n  a:\n    score: {type: boolean}\n    judge: {model: m, rubric: r.md}\n    sample_rate: 2\n", map[string]string{"r.md": "x"}, "sample_rate 2"},
		"no judge model":   {"version: 1\nevaluators:\n  a:\n    score: {type: boolean}\n    judge: {rubric: r.md}\n", map[string]string{"r.md": "x"}, "judge.model"},
		"too big a rubric": {"version: 1\nevaluators:\n  a:\n    score: {type: boolean}\n    judge: {model: m, rubric: r.md}\n", map[string]string{"r.md": strings.Repeat("x", release.MaxEvaluatorRubricBytes+1)}, "at most"},
	} {
		files := map[string]string{FileName: tc.yaml}
		for k, v := range tc.files {
			files[k] = v
		}
		_, err := Load(writeProject(t, files))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
