package templates_test

import (
	"strings"
	"testing"
)

// TestReviewSkillsPinScopeAndProvenance pins the answer to a customer's
// critique of an agent-written code review: it read the default branch while
// the live work sat on a branch 200 commits ahead, never said which commit it
// read, called finished work "not built", ignored two weeks of red CI, gave
// verified facts and guesses the same weight, and mixed recommendations for
// Reliant's own products into the findings. Our own research agents made the
// same mistake reading local checkouts 500-900 commits behind origin.
//
// code-review and research-methodology are the two skills a reviewer or
// researcher preloads, so each carries the preflight and the output contract
// inline rather than pointing at a skill the agent may never load.
func TestReviewSkillsPinScopeAndProvenance(t *testing.T) {
	t.Parallel()
	skills := shippedSkills(t)
	for _, rel := range []string{"general/code-review/SKILL.md", "general/research-methodology/SKILL.md"} {
		body, ok := skills[rel]
		if !ok {
			t.Fatalf("skills/%s is not shipped", rel)
		}
		for _, want := range []string{
			// Preflight: fetch, detect a snapshot, measure staleness, find the live branch, read CI.
			"Scope & provenance",
			"No `.git`",
			"git fetch --prune origin",
			"git rev-list --left-right --count HEAD...$def",
			"git for-each-ref --sort=-committerdate",
			"gh run list --branch <branch>",
			// Output contract: scope header, per-finding verification, vendor section.
			"Scope: <repo URL or path> · <branch> @ <sha> (<commit date>)",
			"CI: <",
			"[verified]",
			"[inferred]",
			"[not checked]",
			"An absence claim",
			"Recommendations involving Reliant/forge",
			"These recommend Reliant's own products",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("skills/%s must contain %q", rel, want)
			}
		}
	}
}
