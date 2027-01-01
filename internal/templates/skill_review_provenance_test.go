package templates_test

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/skillcatalog"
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

// TestDebugSkillsPinScopeAndProvenance holds the debug skills to the same
// preflight: a debugging agent reading a checkout 500 commits behind, or code
// other than the release that is running, chases a bug that is not there.
// debug is emit: both, so the preflight must survive the general audience's
// render (it sits outside the @forge-only blocks) and come before triage.
func TestDebugSkillsPinScopeAndProvenance(t *testing.T) {
	t.Parallel()
	skills := shippedSkills(t)
	debug := skills["forge/debug/SKILL.md"]
	general := string(skillcatalog.RenderSkillForAudience([]byte(debug), skillcatalog.SkillAudienceGeneral))
	for _, body := range []string{debug, general} {
		for _, want := range []string{
			"## Step 0: Which code, which commit, which release",
			"git fetch --prune origin",
			"git rev-list --left-right --count HEAD...$def",
			"gh run list --branch <branch>",
			"Read the code that runs.",
			"Scope: <repo> · <branch> @ <sha> (<date>) · running: <release or sha>",
			"[verified]", "[inferred]", "[not checked]",
			"An\nabsence claim",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("debug skill must contain %q (in every audience)", want)
			}
		}
		if strings.Index(body, "## Step 0") > strings.Index(body, "## Triage First") {
			t.Error("debug's Step 0 must come before triage")
		}
	}
	if !strings.Contains(skills["forge/debug/investigate/SKILL.md"], "`debug`'s Step 0") {
		t.Error("debug/investigate must start from debug's Step 0")
	}
}

// TestAgentSkillsFetchBeforeActing gives general-agent and planning-methodology
// the short form of the same preflight: an agent that plans or acts on a
// checkout hundreds of commits behind origin builds on code that is gone, and
// one that pulls into a checkout it does not own destroys someone's work.
func TestAgentSkillsFetchBeforeActing(t *testing.T) {
	t.Parallel()
	skills := shippedSkills(t)
	for _, rel := range []string{"general/general-agent/SKILL.md", "general/planning-methodology/SKILL.md"} {
		body, ok := skills[rel]
		if !ok {
			t.Fatalf("skills/%s is not shipped", rel)
		}
		for _, want := range []string{
			"git fetch --prune origin",
			"git rev-list --left-right --count HEAD...$def",
			"read the remote ref",
			"Never pull, reset or switch branches in a checkout you did not create",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("skills/%s must contain %q", rel, want)
			}
		}
	}
}
