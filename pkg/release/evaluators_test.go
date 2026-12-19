package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func helpfulness() ShapeEvaluator {
	rubric := "Score 1 when the reply resolves the customer's question, 0 when it does not.\n"
	sum := sha256.Sum256([]byte(rubric))
	e := ShapeEvaluator{
		Description: "Is the reply helpful?",
		Score:       ShapeEvaluatorScore{Name: "helpfulness", Type: EvaluatorScoreNumeric},
		Filter:      ShapeEvaluatorFilter{Operation: "chat", Workflow: "support"},
		Judge:       ShapeEvaluatorJudge{Model: "claude-haiku-4-5", Rubric: rubric, RubricPath: "evals/rubrics/helpfulness.md", RubricSHA256: hex.EncodeToString(sum[:])},
		SampleRate:  0.05,
	}
	e.Version = EvaluatorVersion(e)
	return e
}

func TestShapeEvaluatorValidate(t *testing.T) {
	if err := helpfulness().validate("helpfulness"); err != nil {
		t.Fatalf("a valid evaluator: %v", err)
	}
	for name, mutate := range map[string]func(*ShapeEvaluator){
		"bad score type":          func(e *ShapeEvaluator) { e.Score.Type = "text" },
		"categorical without any": func(e *ShapeEvaluator) { e.Score.Type = EvaluatorScoreCategorical },
		"numeric with categories": func(e *ShapeEvaluator) { e.Score.Categories = []string{"a", "b"} },
		"no judge model":          func(e *ShapeEvaluator) { e.Judge.Model = "" },
		"rubric digest mismatch":  func(e *ShapeEvaluator) { e.Judge.Rubric += "x" },
		"rubric path escapes":     func(e *ShapeEvaluator) { e.Judge.RubricPath = "../r.md" },
		"zero sample rate":        func(e *ShapeEvaluator) { e.SampleRate = 0 },
		"rate above one":          func(e *ShapeEvaluator) { e.SampleRate = 1.5 },
		"stale version":           func(e *ShapeEvaluator) { e.Filter.Agent = "triager" },
	} {
		e := helpfulness()
		mutate(&e)
		if err := e.validate("helpfulness"); err == nil {
			t.Errorf("%s: validated", name)
		}
	}
	if err := helpfulness().validate("Bad Key"); err == nil {
		t.Error("an invalid key validated")
	}
	cat := helpfulness()
	cat.Score = ShapeEvaluatorScore{Name: "tone", Type: EvaluatorScoreCategorical, Categories: []string{"friendly", "neutral", "rude"}}
	cat.Version = EvaluatorVersion(cat)
	if err := cat.validate("tone"); err != nil {
		t.Errorf("a categorical evaluator: %v", err)
	}
}

// TestEvaluatorVersionTracksTheRubric: a rubric edit is a new version; the
// same declaration is the same version.
func TestEvaluatorVersionTracksTheRubric(t *testing.T) {
	a, b := helpfulness(), helpfulness()
	if a.Version != b.Version || !strings.HasPrefix(a.Version, "sha256:") {
		t.Fatalf("versions %s / %s", a.Version, b.Version)
	}
	b.Judge.Rubric += "Be strict.\n"
	sum := sha256.Sum256([]byte(b.Judge.Rubric))
	b.Judge.RubricSHA256 = hex.EncodeToString(sum[:])
	if EvaluatorVersion(b) == a.Version {
		t.Fatal("a rubric edit kept the version")
	}
}

func TestEvaluatorsAreAFeature(t *testing.T) {
	s := Shape{Kind: EnvSelfManaged, Evaluators: map[string]ShapeEvaluator{"helpfulness": helpfulness()}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if old := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s); old.Evaluators != nil {
		t.Errorf("a reader without the feature was sent evaluators: %+v", old.Evaluators)
	}
	if s.Evaluators == nil {
		t.Fatal("LimitShape modified the shape it was given")
	}
	if full := (&BundleReader{Features: []string{BundleFeatureEvaluators}}).LimitShape(s); !reflect.DeepEqual(full.Evaluators, s.Evaluators) {
		t.Errorf("a reader of the feature lost them: %+v", full.Evaluators)
	}
	raw, _ := json.Marshal(Shape{Kind: EnvSelfManaged}.Canonical())
	if strings.Contains(string(raw), "evaluators") {
		t.Errorf("a shape with no evaluator encodes the key: %s", raw)
	}
}

func TestCheckEvaluatorRubricPath(t *testing.T) {
	for _, bad := range []string{"", "/r.md", "../r.md", "a//r.md", `a\r.md`} {
		if CheckEvaluatorRubricPath(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := CheckEvaluatorRubricPath("evals/rubrics/helpfulness.md"); err != nil {
		t.Error(err)
	}
}
