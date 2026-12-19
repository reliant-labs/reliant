// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// prospect-finder v2: no MCP and no machine; the private brief never reaches
// a step with web or Apollo tools; enrichment is the workflow's, capped by
// max_enrichments; the rows saved are the workflow's, bound into the save.
func TestProspectFinderTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "prospect-finder")
	assert.Equal(t, int32(4), seed.Version)
	assert.False(t, seed.NeedsMCP)
	assert.False(t, seed.NeedsMachine)
	assert.NotContains(t, seed.Definition, "mcp__")
	for _, s := range []string{"max_enrichments", "1 Apollo credit", "public web only", "never guesses an email", "GitHub", "contacts and sends nothing"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}

	assert.Equal(t, []string{"get_gtm_campaign_brief"}, agentTools(t, nodes["plan"]), "the brief step has no web or Apollo tool")
	assert.Equal(t, []string{"apollo__people_search", "list_gtm_prospects", "websearch", "fetch"}, agentTools(t, nodes["research_apollo"]),
		"search only: no enrichment, no credit spend, no save")
	assert.Equal(t, []string{"list_gtm_prospects", "websearch", "fetch"}, agentTools(t, nodes["research_web"]))
	assert.Equal(t, map[string]any{"apollo": "{{ inputs.apollo_connection }}"}, nodes["research_apollo"]["args"].(map[string]any)["connections"])
	for _, id := range []string{"research_apollo", "research_web"} {
		thread := nodes[id]["thread"].(map[string]any)
		assert.Equal(t, "new", thread["mode"], "%s starts from nothing", id)
		prompt := thread["inject"].(map[string]any)["content"].(string)
		assert.NotContains(t, prompt, "get_gtm_campaign_brief", "%s never reads the brief", id)
		assert.Contains(t, prompt, "Never guess or construct an email address")
		assert.Contains(t, prompt, "GitHub")
	}

	assert.Equal(t, "apollo/profile.get@1", nodes["apollo_check"]["uses"], "the free check")
	match := inlineNode(t, nodes["enrich"], "match")
	assert.Equal(t, "apollo/people.enrich@1", match["uses"])
	assert.Equal(t, "{{ inputs.apollo_connection }}", match["connection"])
	assert.Equal(t, "{{ nodes.budget.to_enrich }}", nodes["enrich"]["items"], "only what the workflow picked is enriched")
	actions := 0
	for _, n := range nodes {
		if n["type"] == "action" {
			actions++
		}
	}
	assert.Equal(t, 1, actions, "the only top-level action is the free check; enrichment is in the loop")

	assert.Equal(t, []string{"save_gtm_prospect"}, agentTools(t, nodes["save"]))
	assert.Equal(t, map[string]any{"campaign_id": "{{ inputs.campaign_id }}", "prospects": "{{ nodes.rows.rows }}"},
		boundParams(nodes["save"], "save_gtm_prospect"), "the model cannot change what is saved")
}

func prospectCtx(mode string, maxProspects, maxEnrichments int, shortlist []any) *wfcel.NodeResolutionContext {
	research := "research_apollo"
	if mode == "web" {
		research = "research_web"
	}
	return &wfcel.NodeResolutionContext{
		Inputs: map[string]any{"campaign_id": "camp-1", "max_prospects": maxProspects, "max_enrichments": maxEnrichments, "apollo_connection": ""},
		Nodes: map[string]any{
			"plan":         map[string]any{"completed": true, "response": map[string]any{"segment": "ml-leads", "target": "ML leads at small AI companies"}},
			"apollo_check": map[string]any{"is_error": mode == "web", "content": "no Apollo connection"},
			research:       map[string]any{"completed": true, "response": map[string]any{"prospects": shortlist}},
		},
	}
}

func evalOut(t *testing.T, node map[string]any, name string, ctx *wfcel.NodeResolutionContext) any {
	t.Helper()
	v, err := wfcel.EvaluateTemplate(output(node, name), ctx)
	require.NoError(t, err, name)
	return v
}

// The workflow keeps one prospect per key and at most max_prospects, and
// sends to enrichment only Apollo results with an email, at most
// max_enrichments: whatever the model shortlists, the credits spent are capped.
func TestProspectFinderEnrichmentCap(t *testing.T) {
	_, nodes := seedNodes(t, "prospect-finder")
	shortlist := []any{
		map[string]any{"key": "a1", "apollo_person_id": "a1", "apollo_has_email": true, "name": "Ann", "company_name": "Acme", "why": "ML lead"},
		map[string]any{"key": "a1", "apollo_person_id": "a1", "apollo_has_email": true, "name": "Ann again", "company_name": "Acme", "why": "dup"},
		map[string]any{"key": "a2", "apollo_person_id": "a2", "apollo_has_email": false, "name": "Bo", "company_name": "Beta", "why": "no email"},
		map[string]any{"key": "a3", "apollo_person_id": "a3", "apollo_has_email": true, "name": "Cy", "company_name": "Gamma", "why": "fit"},
		map[string]any{"key": "a4", "apollo_person_id": "../x", "apollo_has_email": true, "name": "Di", "company_name": "Delta", "why": "bad id"},
		map[string]any{"key": "", "name": "No key", "company_name": "X", "why": "dropped"},
		map[string]any{"key": "a5", "apollo_person_id": "a5", "apollo_has_email": true, "name": "Ed", "company_name": "Eps", "why": "fit"},
	}
	ctx := prospectCtx("apollo", 25, 2, shortlist)
	selected := evalOut(t, nodes["select"], "shortlist", ctx).([]any)
	require.Len(t, selected, 5, "one per key, none without a key")
	ctx.Nodes["select"] = map[string]any{"mode": "apollo", "shortlist": selected}
	toEnrich := evalOut(t, nodes["budget"], "to_enrich", ctx).([]any)
	require.Len(t, toEnrich, 2, "max_enrichments")
	assert.Equal(t, "a1", toEnrich[0].(map[string]any)["key"])
	assert.Equal(t, "a3", toEnrich[1].(map[string]any)["key"], "no email and a malformed id are never enriched")

	ctx = prospectCtx("apollo", 2, 25, shortlist)
	assert.Len(t, evalOut(t, nodes["select"], "shortlist", ctx).([]any), 2, "max_prospects")

	ctx.Nodes["select"] = map[string]any{"mode": "web", "shortlist": selected}
	assert.Empty(t, evalOut(t, nodes["budget"], "to_enrich", ctx), "no Apollo: nothing is enriched")
}

func TestProspectFinderRowsNullableEnrichment(t *testing.T) {
	_, nodes := seedNodes(t, "prospect-finder")
	for _, person := range []map[string]any{
		{"email": nil, "name": nil, "title": nil, "linkedin_url": nil, "email_status": nil},
		{},
	} {
		shortlist := []any{map[string]any{"key": "a1", "apollo_person_id": "a1", "name": "Ann", "title": "Lead", "linkedin_url": "https://linkedin.com/in/ann", "company_name": "Acme", "why": "Fits."}}
		ctx := prospectCtx("apollo", 25, 1, shortlist)
		ctx.Nodes["select"] = map[string]any{"mode": "apollo", "shortlist": shortlist}
		ctx.Nodes["enrich"] = map[string]any{"_results": map[string]any{
			"a1": map[string]any{"person": person, "error": ""},
		}}
		rows := evalOut(t, nodes["rows"], "rows", ctx).([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, map[string]any{
			"name": "Ann", "title": "Lead", "email": "", "linkedin_url": "https://linkedin.com/in/ann",
			"segment": "ml-leads", "research_md": "Why they fit: Fits.",
		}, rows[0].(map[string]any)["contact"])
		assert.EqualValues(t, 1, evalOut(t, nodes["rows"], "enriched", ctx))
		assert.Empty(t, evalOut(t, nodes["rows"], "enrich_errors", ctx))
	}
}

func TestProspectFinderRowsFailedEnrichment(t *testing.T) {
	_, nodes := seedNodes(t, "prospect-finder")
	for _, tc := range []struct {
		name   string
		result map[string]any
		error  string
	}{
		{"action error", map[string]any{"person": nil, "error": "Temporary failure"}, "a1: Temporary failure"},
		{"no match", map[string]any{"person": nil, "error": ""}, "a1: No matching person returned by Apollo"},
		{"person with error", map[string]any{"person": map[string]any{"email": "ann@acme.example"}, "error": "Temporary failure"}, "a1: Temporary failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shortlist := []any{
				map[string]any{"key": "a1", "apollo_person_id": "a1", "company_name": "Acme", "why": "Fits."},
				map[string]any{"key": "a2", "apollo_person_id": "a2", "company_name": "Beta", "why": "Also fits."},
			}
			ctx := prospectCtx("apollo", 25, 2, shortlist)
			ctx.Nodes["select"] = map[string]any{"mode": "apollo", "shortlist": shortlist}
			ctx.Nodes["enrich"] = map[string]any{"_results": map[string]any{
				"a1": tc.result,
				"a2": map[string]any{"person": map[string]any{"name": "Bo"}, "error": ""},
			}}
			rows := evalOut(t, nodes["rows"], "rows", ctx).([]any)
			require.Len(t, rows, 1, "failed candidates remain unrecorded for a later run")
			assert.Equal(t, "a2", rows[0].(map[string]any)["source"].(map[string]any)["ref"])
			assert.EqualValues(t, 1, evalOut(t, nodes["rows"], "enriched", ctx))
			assert.Equal(t, []any{tc.error}, evalOut(t, nodes["rows"], "enrich_errors", ctx))
		})
	}
}

// The rows saved: an enriched person's details from Apollo, the rest from the
// shortlist; with Apollo only the people enriched are recorded (unless
// max_enrichments is 0); on the web, every shortlisted person, source kind web.
func TestProspectFinderRows(t *testing.T) {
	_, nodes := seedNodes(t, "prospect-finder")
	shortlist := []any{
		map[string]any{"key": "a1", "apollo_person_id": "a1", "apollo_has_email": true, "name": "Ann", "title": "Head of ML", "company_name": "Acme", "company_domain": "acme.example", "why": "Leads ML."},
		map[string]any{"key": "a3", "apollo_person_id": "a3", "apollo_has_email": true, "name": "Cy", "company_name": "Gamma", "why": "Fits."},
	}
	ctx := prospectCtx("apollo", 25, 1, shortlist)
	ctx.Nodes["select"] = map[string]any{"mode": "apollo", "shortlist": shortlist}
	ctx.Nodes["enrich"] = map[string]any{"_results": map[string]any{
		"a1": map[string]any{"person": map[string]any{"name": "Ann Lee", "title": "Head of Machine Learning", "email": "ann@acme.example", "email_status": "verified", "linkedin_url": "https://www.linkedin.com/in/ann"}, "error": ""},
	}}
	rows := evalOut(t, nodes["rows"], "rows", ctx).([]any)
	require.Len(t, rows, 1, "only the person enriched is recorded")
	row := rows[0].(map[string]any)
	contact := row["contact"].(map[string]any)
	assert.Equal(t, "Ann Lee", contact["name"])
	assert.Equal(t, "ann@acme.example", contact["email"])
	assert.Equal(t, "Head of Machine Learning", contact["title"])
	assert.Equal(t, "ml-leads", contact["segment"])
	assert.True(t, strings.HasPrefix(contact["research_md"].(string), "Why they fit: Leads ML."))
	assert.Contains(t, contact["research_md"], "verified")
	assert.Equal(t, map[string]any{"kind": "apollo", "ref": "a1", "url": ""}, row["source"])
	assert.Equal(t, "acme.example", row["account"].(map[string]any)["domain"])
	assert.EqualValues(t, 1, evalOut(t, nodes["rows"], "enriched", ctx))

	ctx.Inputs["max_enrichments"] = 0
	ctx.Nodes["enrich"] = map[string]any{"_results": map[string]any{}}
	rows = evalOut(t, nodes["rows"], "rows", ctx).([]any)
	require.Len(t, rows, 2, "max_enrichments 0 records the search results")
	assert.Equal(t, "", rows[0].(map[string]any)["contact"].(map[string]any)["email"])

	web := []any{map[string]any{"key": "acme.example Ann", "apollo_person_id": "made-up", "name": "Ann Lee", "company_name": "Acme", "source_url": "https://acme.example/team", "why": "On the team page."}}
	ctx = prospectCtx("web", 25, 25, web)
	ctx.Nodes["select"] = map[string]any{"mode": "web", "shortlist": web}
	rows = evalOut(t, nodes["rows"], "rows", ctx).([]any)
	require.Len(t, rows, 1)
	assert.Equal(t, map[string]any{"kind": "web", "ref": "web:acme.example ann", "url": "https://acme.example/team"}, rows[0].(map[string]any)["source"],
		"a web row never carries an Apollo id")
}
