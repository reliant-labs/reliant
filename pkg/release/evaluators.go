package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Online evaluators declared in the release (docs/proposals/
// llm-agent-observability.md §6.2, decisions 5 and 6). A project declares
// each evaluator once, in evals.yaml at its root: which spans it judges, the
// score it writes, and the LLM judge (a model and a rubric) that scores them.
// forge copies the declaration into every env's shape. Whether an evaluator
// runs, at what sample rate and under what monthly judge budget is LIVE state
// the control plane owns (off until a person turns it on), exactly as Changes
// keep who-gets-which-variant out of the release. A rubric change is reviewed
// and versioned like code, and every score names the evaluator version that
// produced it ([ShapeEvaluator.Version]).

// The score types an evaluator writes ([ShapeEvaluatorScore.Type]): the
// scores table's own (pkg/observe/genai ScoreType) minus text, which a
// judge's rationale already carries.
const (
	// EvaluatorScoreNumeric is a number in [0, 1].
	EvaluatorScoreNumeric = "numeric"
	// EvaluatorScoreBoolean is pass / fail.
	EvaluatorScoreBoolean = "boolean"
	// EvaluatorScoreCategorical is one of the declared categories.
	EvaluatorScoreCategorical = "categorical"
)

// Bounds of an evaluator declaration.
const (
	// MaxShapeEvaluators is the most evaluators one shape declares.
	MaxShapeEvaluators = 50
	// MaxEvaluatorRubricBytes bounds a rubric. The control plane's judge
	// worker sends it to the judge model with every sample, so it travels in
	// the shape, unlike a prompt file.
	MaxEvaluatorRubricBytes = 16 << 10
	// MaxEvaluatorCategories bounds a categorical score's categories.
	MaxEvaluatorCategories = 20
	// MaxEvaluatorDescription bounds a description, in bytes.
	MaxEvaluatorDescription = 500
)

var (
	// evaluatorKeyRE is an evaluator key: a change key's rule.
	evaluatorKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	// evaluatorScoreNameRE is a score name: pkg/observe/genai's.
	evaluatorScoreNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)
	// evaluatorFilterRE bounds a filter value: a name, never a pattern.
	evaluatorFilterRE = regexp.MustCompile(`^[^\x00-\x1f]{1,128}$`)
)

// ShapeEvaluator is one declared online evaluator (Shape.Evaluators, keyed by
// the evaluator key).
type ShapeEvaluator struct {
	// Description says what it judges, for a person reading a list.
	Description string `json:"description,omitempty"`
	// Score is the score it writes.
	Score ShapeEvaluatorScore `json:"score"`
	// Filter selects the spans it judges; every set field must match.
	Filter ShapeEvaluatorFilter `json:"filter"`
	// Judge is the LLM judge that scores a span.
	Judge ShapeEvaluatorJudge `json:"judge"`
	// SampleRate is the share of matching spans judged, in (0, 1]: the
	// declared default the control plane starts from. The live rate is the
	// control plane's.
	SampleRate float64 `json:"sample_rate"`
	// Version is EvaluatorVersion of the rest: "sha256:<hex>". Every score
	// the evaluator writes names it, so a rubric edit is a new version.
	Version string `json:"version"`
}

// ShapeEvaluatorScore is the score an evaluator writes.
type ShapeEvaluatorScore struct {
	// Name is the score's name ("helpfulness").
	Name string `json:"name"`
	// Type is one of the EvaluatorScore* values.
	Type string `json:"type"`
	// Categories are a categorical score's labels, 2 to
	// [MaxEvaluatorCategories]; empty for the other types.
	Categories []string `json:"categories,omitempty"`
}

// ShapeEvaluatorFilter selects spans by their GenAI attributes. An empty
// field matches anything; Operation defaults to "chat" (the model call).
type ShapeEvaluatorFilter struct {
	// Operation is gen_ai.operation.name: chat, invoke_agent, ...
	Operation string `json:"operation"`
	// Workflow is forge.ai.workflow.name.
	Workflow string `json:"workflow,omitempty"`
	// Agent is gen_ai.agent.name.
	Agent string `json:"agent,omitempty"`
	// Model is gen_ai.request.model.
	Model string `json:"model,omitempty"`
}

// ShapeEvaluatorJudge is an LLM judge: the model it calls through the LLM
// gateway and the rubric it is given.
type ShapeEvaluatorJudge struct {
	// Model is the judge model's name, as the LLM gateway routes it.
	Model string `json:"model"`
	// Rubric is the rubric's text (from RubricPath), at most
	// [MaxEvaluatorRubricBytes].
	Rubric string `json:"rubric"`
	// RubricPath is the file it was read from, relative to the repository.
	RubricPath string `json:"rubric_path"`
	// RubricSHA256 is the lowercase hex sha256 of Rubric.
	RubricSHA256 string `json:"rubric_sha256"`
}

// ValidEvaluatorKey reports whether key is a valid evaluator key.
func ValidEvaluatorKey(key string) bool { return evaluatorKeyRE.MatchString(key) }

// EvaluatorVersion is the version of e: "sha256:" and the hex sha256 of its
// canonical JSON with Version left empty. Two declarations with the same
// version judge alike.
func EvaluatorVersion(e ShapeEvaluator) string {
	e.Version = ""
	e.Filter = e.Filter.withDefaults()
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (f ShapeEvaluatorFilter) withDefaults() ShapeEvaluatorFilter {
	if f.Operation == "" {
		f.Operation = "chat"
	}
	return f
}

// validate checks one declared evaluator, keyed key.
func (e ShapeEvaluator) validate(key string) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: shape evaluator %q "+format, append([]any{ErrInvalid, key}, args...)...)
	}
	if !ValidEvaluatorKey(key) {
		return fmt.Errorf("%w: shape evaluator key %q (expected %s)", ErrInvalid, key, evaluatorKeyRE)
	}
	if len(e.Description) > MaxEvaluatorDescription || !utf8.ValidString(e.Description) {
		return bad("description is not UTF-8 of at most %d bytes", MaxEvaluatorDescription)
	}
	if err := e.Score.check(); err != nil {
		return bad("score %v", err)
	}
	for name, v := range map[string]string{"operation": e.Filter.Operation, "workflow": e.Filter.Workflow, "agent": e.Filter.Agent, "model": e.Filter.Model} {
		if v != "" && !evaluatorFilterRE.MatchString(v) {
			return bad("filter.%s %q is not a name of 1 to 128 printable characters", name, v)
		}
	}
	if e.Judge.Model == "" || !evaluatorFilterRE.MatchString(e.Judge.Model) {
		return bad("judge.model %q: name the judge model", e.Judge.Model)
	}
	if err := CheckEvaluatorRubricPath(e.Judge.RubricPath); err != nil {
		return bad("judge.rubric_path %v", err)
	}
	if strings.TrimSpace(e.Judge.Rubric) == "" || len(e.Judge.Rubric) > MaxEvaluatorRubricBytes || !utf8.ValidString(e.Judge.Rubric) {
		return bad("judge.rubric must be 1 to %d bytes of UTF-8", MaxEvaluatorRubricBytes)
	}
	sum := sha256.Sum256([]byte(e.Judge.Rubric))
	if e.Judge.RubricSHA256 != hex.EncodeToString(sum[:]) {
		return bad("judge.rubric_sha256 is not the rubric's sha256")
	}
	if math.IsNaN(e.SampleRate) || e.SampleRate <= 0 || e.SampleRate > 1 {
		return bad("sample_rate %g must be in (0, 1]", e.SampleRate)
	}
	if want := EvaluatorVersion(e); e.Version != want {
		return bad("version %q is not the declaration's (%s)", e.Version, want)
	}
	return nil
}

// CheckEvaluatorRubricPath reports why p is not a valid rubric path, or nil
// when it is: 1 to 512 bytes of UTF-8, relative, slash-separated and clean
// (no empty, "." or ".." element), so it names a file inside the repository.
func CheckEvaluatorRubricPath(p string) error {
	switch {
	case p == "":
		return fmt.Errorf("is empty")
	case len(p) > 512:
		return fmt.Errorf("is %d bytes (at most 512)", len(p))
	case !utf8.ValidString(p):
		return fmt.Errorf("is not valid UTF-8")
	case strings.Contains(p, `\`):
		return fmt.Errorf("%q has a backslash: write it with forward slashes", p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("%q is absolute: name it relative to the repository root", p)
	}
	for _, el := range strings.Split(p, "/") {
		if el == "" || el == "." || el == ".." {
			return fmt.Errorf("%q is not a clean path inside the repository", p)
		}
	}
	return nil
}

func (s ShapeEvaluatorScore) check() error {
	if !evaluatorScoreNameRE.MatchString(s.Name) {
		return fmt.Errorf("name %q (expected %s)", s.Name, evaluatorScoreNameRE)
	}
	switch s.Type {
	case EvaluatorScoreNumeric, EvaluatorScoreBoolean:
		if len(s.Categories) > 0 {
			return fmt.Errorf("type %s takes no categories", s.Type)
		}
	case EvaluatorScoreCategorical:
		if len(s.Categories) < 2 || len(s.Categories) > MaxEvaluatorCategories {
			return fmt.Errorf("categorical needs 2 to %d categories, has %d", MaxEvaluatorCategories, len(s.Categories))
		}
		seen := map[string]bool{}
		for _, c := range s.Categories {
			if c == "" || len(c) > 128 || !utf8.ValidString(c) || seen[c] {
				return fmt.Errorf("category %q is empty, too long or repeated", c)
			}
			seen[c] = true
		}
	default:
		return fmt.Errorf("type %q (expected numeric, boolean or categorical)", s.Type)
	}
	return nil
}

func validateShapeEvaluators(es map[string]ShapeEvaluator) error {
	if len(es) > MaxShapeEvaluators {
		return fmt.Errorf("%w: shape declares %d evaluators (at most %d)", ErrInvalid, len(es), MaxShapeEvaluators)
	}
	for key, e := range es {
		if err := e.validate(key); err != nil {
			return err
		}
	}
	return nil
}

// canonicalShapeEvaluators is nil for none, so a shape that declares no
// evaluator carries no key.
func canonicalShapeEvaluators(es map[string]ShapeEvaluator) map[string]ShapeEvaluator {
	if len(es) == 0 {
		return nil
	}
	return es
}
