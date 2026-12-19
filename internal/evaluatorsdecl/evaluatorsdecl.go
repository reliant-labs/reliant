// Package evaluatorsdecl reads evals.yaml, the project-level declaration of
// its online evaluators (docs/proposals/llm-agent-observability.md §6.2,
// decisions 5 and 6): which GenAI spans each one judges, the score it
// writes, and the LLM judge (a model, reached through the LLM gateway, and a
// rubric) that scores a span. The release declares what an evaluator IS;
// whether it runs, at what sample rate and under what monthly judge budget
// is the control plane's live state, off until a person turns it on.
//
// The file is optional. A project without one declares no evaluator, and its
// release shape carries no evaluators key.
//
//	version: 1
//	evaluators:
//	  helpfulness:
//	    description: Is the reply helpful to a support customer?
//	    score: {name: helpfulness, type: numeric}   # numeric | boolean | categorical
//	    filter: {operation: chat, workflow: support} # every set field must match
//	    judge:
//	      model: claude-haiku-4-5
//	      rubric: evals/rubrics/helpfulness.md     # read, and shipped in the shape
//	    sample_rate: 0.05                          # the default; the live rate is the control plane's
//
//forge:exclude-contract: a parsed declaration (data types and pure functions); there is no behaviour to substitute
package evaluatorsdecl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/release"
)

// FileName is the declaration's path, relative to the project root.
const FileName = "evals.yaml"

// Version is the only schema version this package reads.
const Version = 1

// DefaultSampleRate is the declared rate when an evaluator names none.
const DefaultSampleRate = 0.05

type fileDoc struct {
	Version    int                     `yaml:"version"`
	Evaluators map[string]evaluatorDoc `yaml:"evaluators"`
}

type evaluatorDoc struct {
	Description string   `yaml:"description"`
	Score       scoreDoc `yaml:"score"`
	Filter      struct {
		Operation string `yaml:"operation"`
		Workflow  string `yaml:"workflow"`
		Agent     string `yaml:"agent"`
		Model     string `yaml:"model"`
	} `yaml:"filter"`
	Judge struct {
		Model  string `yaml:"model"`
		Rubric string `yaml:"rubric"`
	} `yaml:"judge"`
	SampleRate *float64 `yaml:"sample_rate"`
}

type scoreDoc struct {
	Name       string   `yaml:"name"`
	Type       string   `yaml:"type"`
	Categories []string `yaml:"categories"`
}

// Load reads projectDir/evals.yaml and returns its evaluators in shape
// vocabulary, each rubric read from the repository and each version set. A
// project without the file declares none: (nil, nil).
func Load(projectDir string) (map[string]release.ShapeEvaluator, error) {
	data, err := os.ReadFile(filepath.Join(projectDir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	return Parse(FileName, data, func(p string) ([]byte, error) { return readRubric(projectDir, p) })
}

// Parse validates data as an evals.yaml named name (for messages), reading
// each rubric through read. Every problem is reported.
func Parse(name string, data []byte, read func(path string) ([]byte, error)) (map[string]release.ShapeEvaluator, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc fileDoc
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s is invalid: %v", name, err)
	}
	var errs []string
	if doc.Version != Version {
		errs = append(errs, fmt.Sprintf("version %d is not supported (declare `version: %d`)", doc.Version, Version))
	}
	if len(doc.Evaluators) > release.MaxShapeEvaluators {
		errs = append(errs, fmt.Sprintf("declares %d evaluators (at most %d)", len(doc.Evaluators), release.MaxShapeEvaluators))
	}
	keys := make([]string, 0, len(doc.Evaluators))
	for k := range doc.Evaluators {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]release.ShapeEvaluator, len(keys))
	for _, key := range keys {
		e, err := evaluator(key, doc.Evaluators[key], read)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		out[key] = e
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s is invalid:\n  %s", name, strings.Join(errs, "\n  "))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func evaluator(key string, d evaluatorDoc, read func(string) ([]byte, error)) (release.ShapeEvaluator, error) {
	if !release.ValidEvaluatorKey(key) {
		return release.ShapeEvaluator{}, fmt.Errorf("evaluator key %q is invalid: a lowercase letter, then up to 63 of a-z 0-9 _ . -", key)
	}
	e := release.ShapeEvaluator{
		Description: d.Description,
		Score:       release.ShapeEvaluatorScore{Name: d.Score.Name, Type: d.Score.Type, Categories: d.Score.Categories},
		Filter: release.ShapeEvaluatorFilter{Operation: d.Filter.Operation, Workflow: d.Filter.Workflow,
			Agent: d.Filter.Agent, Model: d.Filter.Model},
		Judge:      release.ShapeEvaluatorJudge{Model: d.Judge.Model, RubricPath: d.Judge.Rubric},
		SampleRate: DefaultSampleRate,
	}
	if e.Score.Name == "" {
		e.Score.Name = key
	}
	if e.Filter.Operation == "" {
		e.Filter.Operation = "chat"
	}
	if d.SampleRate != nil {
		e.SampleRate = *d.SampleRate
	}
	if err := release.CheckEvaluatorRubricPath(e.Judge.RubricPath); err != nil {
		return release.ShapeEvaluator{}, fmt.Errorf("evaluator %q: judge.rubric %v", key, err)
	}
	text, err := read(e.Judge.RubricPath)
	if err != nil {
		return release.ShapeEvaluator{}, fmt.Errorf("evaluator %q: judge.rubric %v", key, err)
	}
	e.Judge.Rubric = string(text)
	sum := sha256.Sum256(text)
	e.Judge.RubricSHA256 = hex.EncodeToString(sum[:])
	e.Version = release.EvaluatorVersion(e)
	if err := (release.Shape{Kind: release.EnvSelfManaged, Evaluators: map[string]release.ShapeEvaluator{key: e}}).Validate(); err != nil {
		return release.ShapeEvaluator{}, fmt.Errorf("evaluator %q: %v", key, strings.TrimPrefix(err.Error(), release.ErrInvalid.Error()+": "))
	}
	return e, nil
}

// readRubric reads root/p, refusing a file that is missing, not regular, too
// large, or reached through a symlink that leaves root.
func readRubric(root, p string) ([]byte, error) {
	full := filepath.Join(root, filepath.FromSlash(p))
	resolved, err := filepath.EvalSymlinks(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%q does not exist (it is read from the repository root)", p)
	}
	if err != nil {
		return nil, err
	}
	if rootResolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		if rel, rerr := filepath.Rel(rootResolved, resolved); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%q leaves the repository through a symlink", p)
		}
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", p)
	}
	if info.Size() > release.MaxEvaluatorRubricBytes {
		return nil, fmt.Errorf("%q is %d bytes (at most %d: the judge reads it with every sample)", p, info.Size(), release.MaxEvaluatorRubricBytes)
	}
	return os.ReadFile(resolved)
}
