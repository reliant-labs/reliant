package ciguard

import (
	"os"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// D2 (research/pinning/OPTIONS.md): a forge PR that breaks pkg/ must declare it
// and ship its codemod (the API gate). These tests pin the wiring, not the
// logic — the logic has its own tests in internal/apigate.

func TestAPIGateRunsOnPullRequestsInThePRChecksJob(t *testing.T) {
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var wf stepsWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	checks, ok := wf.Jobs["pr-checks"]
	if !ok {
		t.Fatal("ci.yml has no pr-checks job")
	}
	found := false
	for _, s := range checks.Steps {
		if !strings.Contains(s.Run, "internal/apigate") {
			continue
		}
		found = true
		if strings.TrimSpace(s.If) != "${{ github.event_name == 'pull_request' }}" {
			t.Errorf("the API gate step has if: %q; it must run on pull_request only (it reads the pull request's labels and body; a push is already merged)", s.If)
		}
		for _, want := range []string{"-base HEAD^1", "-pr"} {
			if !strings.Contains(s.Run, want) {
				t.Errorf("the API gate step runs %q; it must pass %q (the merge commit's first parent, and the PR's live labels and body)", s.Run, want)
			}
		}
	}
	if !found {
		t.Error("ci.yml's pr-checks job does not run internal/apigate: an undeclared break of forge/pkg could merge")
	}
}

func TestAPIGateHasNoJobOfItsOwn(t *testing.T) {
	// Every job a pull request adds is another runner to queue for (ci.yml,
	// "FEWER JOBS"); the gate shares pr-checks with the CHANGELOG guard.
	wf := readWorkflow(t)
	for name := range wf.Jobs {
		if strings.Contains(name, "apigate") || strings.Contains(name, "api-gate") {
			t.Errorf("job %q: the API gate is a step of `pr-checks`, not a job", name)
		}
	}
}
