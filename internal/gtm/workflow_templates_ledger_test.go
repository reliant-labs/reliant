// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// finallyNodes is a seed's finally handler's nodes, by id.
func finallyNodes(t *testing.T, key string) map[string]map[string]any {
	t.Helper()
	seed, _ := seedNodes(t, key)
	var doc struct {
		Finally struct {
			Sequence []map[string]any `yaml:"sequence"`
		} `yaml:"finally"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
	out := map[string]map[string]any{}
	for _, n := range doc.Finally.Sequence {
		out[n["id"].(string)] = n
	}
	return out
}

// Teardown outreach claims the prospects it picked in the work ledger, so
// the service skips one another run holds, one blocked after three failed
// runs, and one torn down within retry_after_days; it works only on what it
// claimed, and its finally closes every claim: DONE resting
// retry_after_days when the run finished, FAILED with where it stopped when
// it did not.
func TestTeardownOutreachWorkLedger(t *testing.T) {
	seed, nodes := seedNodes(t, "teardown-outreach")
	assert.Contains(t, seed.RequiredTools, "claim_gtm_work")
	assert.Contains(t, seed.RequiredTools, "finish_gtm_work")
	claim := nodes["claim"]
	assert.Equal(t, "claim_gtm_work", claim["tool"])
	params := claim["params"].(map[string]any)
	assert.Equal(t, "teardown-outreach", params["workflow_key"])
	assert.Equal(t, "contact", params["subject_kind"])
	assert.Equal(t, 3, params["max_attempts"])

	picked := []any{map[string]any{"contact_id": "C1"}, map[string]any{"contact_id": "C2"}, map[string]any{"contact_id": "C3"}}
	ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{}, Nodes: map[string]any{
		"picked": map[string]any{"targets": picked},
		"claim":  map[string]any{"is_error": false, "data": map[string]any{"claimed": []any{"C1", "C3"}, "skipped": []any{map[string]any{"subject_id": "C2", "reason": "blocked"}}}},
	}}
	got := evalOut(t, nodes["targets"], "targets", ctx).([]any)
	assert.Equal(t, []any{picked[0], picked[2]}, got, "only what was claimed")
	ctx.Nodes["claim"] = map[string]any{"is_error": true, "content": "not found"}
	assert.Empty(t, evalOut(t, nodes["targets"], "targets", ctx), "a failed claim works on nobody")
	assert.Equal(t, "not found", evalOut(t, nodes["targets"], "claim_error", ctx))

	finish := finallyNodes(t, "teardown-outreach")["finish"]
	require.NotNil(t, finish, "the finally closes the claims")
	assert.Equal(t, "finish_gtm_work", finish["tool"])
	results := finish["params"].(map[string]any)["results"].(string)
	eval := func(status, failedAt string, ran bool) []any {
		ns := map[string]any{"targets": map[string]any{"targets": []any{map[string]any{"contact_id": "C1"}, map[string]any{"contact_id": "C3"}}}}
		if ran {
			ns["findings"] = map[string]any{"targets": []any{}}
		}
		v, err := wfcel.EvaluateTemplate(results, &wfcel.NodeResolutionContext{
			Inputs: map[string]any{"retry_after_days": 60, wfcel.RunInputKey: map[string]any{"status": status},
				wfcel.FailureInputKey: map[string]any{"node_id": failedAt, "node_path": "", "error": "", "error_code": "", "attempt": 1}},
			Nodes: ns,
		})
		require.NoError(t, err)
		return v.([]any)
	}
	done := eval("completed", "", true)
	require.Len(t, done, 2)
	assert.Equal(t, map[string]any{"subject_id": "C1", "outcome": "done", "retry_after_days": int64(60), "error": ""}, done[0])
	failed := eval("failed", "verify", false)
	assert.Equal(t, map[string]any{"subject_id": "C3", "outcome": "failed", "retry_after_days": int64(0), "error": "the run failed at verify"}, failed[1])
	assert.Equal(t, "failed", eval("cancelled", "", true)[0].(map[string]any)["outcome"], "a cancelled run did not finish")

	// A prospect whose email passed the checks is DONE only when the save
	// step reports it saved with its evidence; one without an email is DONE.
	saved := func(attached []any) []any {
		v, err := wfcel.EvaluateTemplate(results, &wfcel.NodeResolutionContext{
			Inputs: map[string]any{"retry_after_days": 60, wfcel.RunInputKey: map[string]any{"status": "completed"},
				wfcel.FailureInputKey: map[string]any{"node_id": "", "node_path": "", "error": "", "error_code": "", "attempt": 1}},
			Nodes: map[string]any{
				"targets":  map[string]any{"targets": []any{map[string]any{"contact_id": "C1"}, map[string]any{"contact_id": "C3"}, map[string]any{"contact_id": "C4"}}},
				"findings": map[string]any{"targets": []any{}},
				"final":    map[string]any{"passed": []any{map[string]any{"contact_id": "C1"}, map[string]any{"contact_id": "C3"}}},
				"save":     map[string]any{"completed": true, "response": map[string]any{"attached": attached}},
			},
		})
		require.NoError(t, err)
		return v.([]any)
	}
	closed := saved([]any{"C1"})
	assert.Equal(t, "done", closed[0].(map[string]any)["outcome"], "saved with its evidence")
	assert.Equal(t, map[string]any{"subject_id": "C3", "outcome": "failed", "retry_after_days": int64(0), "error": "its email was not saved with its evidence"}, closed[1])
	assert.Equal(t, "done", closed[2].(map[string]any)["outcome"], "no email to save")
	tdSeed, _ := seedNodes(t, "teardown-outreach")
	td := tdSeed.Definition
	assert.Contains(t, td, "attach its evidence anyway.")
	assert.NotContains(t, td, "attach nothing to it again", "a retry never leaves a saved item without its evidence")
}

// The prospect finder drops the people the org already holds, by their
// source key, before it spends a credit on them; when that read fails it
// keeps everyone (the save still matches them). Web rows are keyed.
func TestProspectFinderSkipsHeldProspects(t *testing.T) {
	seed, nodes := seedNodes(t, "prospect-finder")
	assert.Contains(t, seed.RequiredTools, "filter_new_gtm_prospects")
	assert.Equal(t, "filter_new_gtm_prospects", nodes["known"]["tool"])
	shortlist := []any{
		map[string]any{"key": "a1", "apollo_person_id": "a1", "apollo_has_email": true, "name": "Ann", "company_name": "Acme", "why": "fits"},
		map[string]any{"key": "a2", "apollo_person_id": "a2", "apollo_has_email": true, "name": "Bo", "company_name": "Beta", "why": "fits"},
	}
	ctx := prospectCtx("apollo", 25, 25, shortlist)
	assert.Equal(t, []any{"a1", "a2"}, evalOut(t, nodes["keys"], "refs", ctx))
	ctx.Nodes["keys"] = map[string]any{"refs": []any{"a1", "a2"}}
	ctx.Nodes["known"] = map[string]any{"is_error": false, "data": map[string]any{"new_refs": []any{"a2"}}}
	got := evalOut(t, nodes["select"], "shortlist", ctx).([]any)
	require.Len(t, got, 1)
	assert.Equal(t, "a2", got[0].(map[string]any)["key"])
	assert.EqualValues(t, 1, evalOut(t, nodes["select"], "already_held", ctx))
	ctx.Nodes["known"] = map[string]any{"is_error": true}
	assert.Len(t, evalOut(t, nodes["select"], "shortlist", ctx), 2)

	web := []any{map[string]any{"key": " acme.example Ann ", "name": "Ann", "company_name": "Acme", "why": "fits"}}
	wctx := prospectCtx("web", 25, 25, web)
	assert.Equal(t, []any{"web:acme.example ann"}, evalOut(t, nodes["keys"], "refs", wctx))
	wctx.Nodes["known"] = map[string]any{"is_error": false, "data": map[string]any{"new_refs": []any{}}}
	assert.Empty(t, evalOut(t, nodes["select"], "shortlist", wctx))
}

// Fundraising research drops the opportunities the org already holds, by
// their URL, before it fetches them.
func TestFundraisingResearchSkipsHeldOpportunities(t *testing.T) {
	seed, nodes := seedNodes(t, "fundraising-research")
	assert.Contains(t, seed.RequiredTools, "filter_new_gtm_prospects")
	assert.Equal(t, "web", nodes["known"]["params"].(map[string]any)["source"])
	cands := []any{map[string]any{"url": "https://grants.example/a", "name": "A"}, map[string]any{"url": "https://grants.example/b", "name": "B"}}
	ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{"max_sources": 10}, Nodes: map[string]any{
		"research": map[string]any{"completed": true, "response": map[string]any{"candidates": cands}},
		"known":    map[string]any{"is_error": false, "data": map[string]any{"new_refs": []any{"https://grants.example/b"}}},
	}}
	got := evalOut(t, nodes["sources"], "candidates", ctx).([]any)
	require.Len(t, got, 1)
	assert.Equal(t, "B", got[0].(map[string]any)["name"])
	assert.EqualValues(t, 1, evalOut(t, nodes["sources"], "already_held", ctx))
}

// A save then a link: event follow-ups name each save, so a retry finds
// the item instead of saving another; fundraising deadlines are keyed too.
func TestSaveThenLinkIsIdempotent(t *testing.T) {
	_, nodes := seedNodes(t, "event-follow-up")
	save := nodes["save"]["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
	assert.Contains(t, save, "'idempotency_key': 'event-follow-up:' + string(p.?event_id.orValue('')) + ':' + string(p.key)")
	assert.Contains(t, save, "existing true")
	seed, _ := seedNodes(t, "fundraising-review")
	assert.Contains(t, seed.Definition, `idempotency_key "fundraising-deadline:"`)
	_, td := seedNodes(t, "teardown-outreach")
	assert.Contains(t, td["save"]["thread"].(map[string]any)["inject"].(map[string]any)["content"], "'idempotency_key': 'teardown-outreach:' + p.contact_id")
}
