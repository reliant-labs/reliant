// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import (
	"os"
	"strings"
	"testing"
)

// The Engine dogfood's workflow (dev-docs/design/engine-dogfood.md) is what
// the app publishes to the catalog at cutover. These pin, before anyone holds
// a key, that it passes the publish gate as written and that a run of it
// needs no machine: slice 1's compute is no machine or BYOC, and the dogfood
// is the no-machine half.

const dogfoodPRReview = "../../sdk/ts/engine/examples/pr-review/pr-review.yaml"

func dogfoodBundle(t *testing.T) Bundle {
	t.Helper()
	content, err := os.ReadFile(dogfoodPRReview)
	if err != nil {
		t.Fatalf("read %s: %v", dogfoodPRReview, err)
	}
	return Bundle{Workflows: []File{{Path: "pr-review.yaml", Content: content}}}
}

func TestDogfoodPRReviewPublishesAndNeedsNoMachine(t *testing.T) {
	p := mustPrepare(t, "", dogfoodBundle(t))
	if p.Name != "pr-review" {
		t.Fatalf("catalog name %q, want pr-review", p.Name)
	}
	if len(p.MachineRequirements) != 0 {
		t.Fatalf("a run needs a machine: %s", strings.Join(p.MachineRequirements, "; "))
	}
	if got := p.Root.GetApproval().GetDecider(); got != "end_user" {
		t.Fatalf("approval decider %q, want end_user: the dogfood exercises approvals decided by an end-user session", got)
	}
}

// The PR pipeline (control-plane .reliant/workflows/pr.yaml) trusts review
// bodies carrying `<!-- review-` verdict markers. The dogfood's review runs
// beside the pipeline and must never be read as a verdict.
func TestDogfoodPRReviewCarriesNoPipelineMarker(t *testing.T) {
	b := dogfoodBundle(t)
	if strings.Contains(string(b.Workflows[0].Content), "<!-- review-") {
		t.Fatal("pr-review.yaml writes a `<!-- review-` marker, which the PR pipeline reads as a verdict")
	}
}
