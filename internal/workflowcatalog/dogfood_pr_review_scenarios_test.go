// Copyright (c) 2025 Reliant Labs

package workflowcatalog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfscenario "github.com/reliant-labs/reliant/internal/workflow/scenario"
	"github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// TestDogfoodPRReviewScenarios runs the Engine dogfood workflow's scenarios
// (sdk/ts/engine/examples/pr-review/pr-review/scenarios, the layout
// `reliant workflow scenario run --dir sdk/ts/engine/examples/pr-review` reads)
// on the real workflow runtime with only activities mocked, as the builtin
// corpus is run: how a review becomes COMMENT or REQUEST_CHANGES, and when the
// maintainers' approval is asked for.
func TestDogfoodPRReviewScenarios(t *testing.T) {
	const dir = "../../sdk/ts/engine/examples/pr-review"
	content, err := os.ReadFile(filepath.Join(dir, "pr-review.yaml"))
	if err != nil {
		t.Fatalf("read the workflow: %v", err)
	}
	wf, err := wfyaml.ParseWorkflow(content)
	if err != nil {
		t.Fatalf("parse the workflow: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "pr-review", "scenarios", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenarios found (%v)", err)
	}
	r := runner.NewRunner(wf)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		sc, err := wfscenario.ParseScenarioFile(data, strings.TrimSuffix(filepath.Base(f), ".yaml"))
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		t.Run(sc.Name, func(t *testing.T) {
			res := r.Run(sc)
			if res.Status == wfscenario.StatusPassed {
				return
			}
			t.Logf("Outcome: %s; nodes reached: %v", res.Execution.Outcome, res.Execution.NodesReached)
			if res.Execution.Error != nil {
				t.Logf("Error: %s", res.Execution.Error.Message)
			}
			for _, m := range res.Mismatches {
				t.Errorf("Mismatch: %s", m)
			}
			if len(res.Mismatches) == 0 {
				t.Errorf("scenario %s: status %s", sc.Name, res.Status)
			}
		})
	}
}
