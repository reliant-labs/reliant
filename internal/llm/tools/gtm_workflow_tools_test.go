// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/rctx"
)

func gtmWorkflowMock(t *testing.T) *gtm.MockService {
	t.Helper()
	agent := func(a gtm.Actor) { assert.Equal(t, gtmAgent, a, "the tools act as the chat's agent") }
	finder := gtm.WorkflowTemplate{Key: "prospect-finder", Name: "Prospect finder", Purpose: gtm.WorkflowProspectFinder, Definition: "name: x", NeedsMCP: true, NeedsMachine: true,
		DefaultMachinePoolID: "pool-1", DefaultMachinePoolName: "outreach-pool", Available: true, Revision: 2}
	drafter := gtm.WorkflowTemplate{Key: "drafter", Name: "Weekly drafter", Purpose: gtm.WorkflowDrafter, Definition: "name: y", Revision: 1,
		MissingTools: []string{"get_gtm_campaign_brief", "get_gtm_drafting_brief"}}
	return &gtm.MockService{
		LinkCampaignWorkflowFunc: func(_ context.Context, a gtm.Actor, in gtm.LinkCampaignWorkflowInput) (gtm.LinkCampaignWorkflowResult, error) {
			agent(a)
			return gtm.LinkCampaignWorkflowResult{Created: true, Workflow: gtm.CampaignWorkflow{
				ID: "link-1", CampaignID: in.CampaignID, WorkflowID: in.WorkflowID, WorkflowName: "Prospects", Purpose: in.Purpose, Label: in.Label,
			}}, nil
		},
		GetWorkflowTemplateFunc: func(_ context.Context, a gtm.Actor, in gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error) {
			agent(a)
			switch in.Key {
			case "prospect-finder":
				return finder, nil
			case "drafter":
				return drafter, nil
			}
			return gtm.WorkflowTemplate{}, gtm.ErrNotFound
		},
		ListWorkflowTemplatesFunc: func(_ context.Context, a gtm.Actor, _ gtm.ListWorkflowTemplatesInput) (gtm.ListWorkflowTemplatesResult, error) {
			agent(a)
			return gtm.ListWorkflowTemplatesResult{Templates: []gtm.WorkflowTemplate{drafter, finder}}, nil
		},
	}
}

func TestGTMWorkflowTools_Link(t *testing.T) {
	m := gtmWorkflowMock(t)
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolLinkGtmWorkflow, m, nil), gtmTestChat,
		`{"campaign_id":"camp-1","workflow_id":"wf-1","purpose":"PROSPECT_FINDER","label":"Weekly"}`))
	in := lastInput[gtm.LinkCampaignWorkflowInput](t, m, "LinkCampaignWorkflow")
	assert.Equal(t, gtm.LinkCampaignWorkflowInput{CampaignID: "camp-1", WorkflowID: "wf-1", Purpose: gtm.WorkflowProspectFinder, Label: "Weekly"}, in)
	assert.Equal(t, "link-1", out["link_id"])
	assert.Equal(t, "PROSPECT_FINDER", out["purpose"])
	assert.Equal(t, false, out["enabled"])
	assert.Contains(t, out["next"], "Do not enable it yourself")
	assert.Contains(t, out["next"], "Enable it in a GTM project you own. Create one if you don't have one; it needs no repo.")
	assert.Contains(t, NewLinkGtmWorkflowTool(gtmChats{}, m).Description(), "it needs no repo")
}

func TestGTMWorkflowTools_Template(t *testing.T) {
	m := gtmWorkflowMock(t)
	tool := newGTMTestTool(ToolGetGtmWorkflowTemplate, m, nil)

	finder := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"key":"prospect-finder"}`))
	assert.Equal(t, true, finder["needs_mcp"])
	assert.Equal(t, map[string]any{"id": "pool-1", "name": "outreach-pool"}, finder["default_machine_pool"])
	assert.Contains(t, finder["run_on"], `"outreach-pool" (id pool-1)`)
	assert.Contains(t, finder["run_on"], "never with no machine")
	assert.Equal(t, "PROSPECT_FINDER", finder["purpose"])
	assert.Equal(t, true, finder["available"])
	assert.Equal(t, true, finder["needs_machine"])
	assert.Nil(t, finder["not_usable"])

	drafter := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"key":"drafter"}`))
	assert.Equal(t, false, drafter["needs_mcp"])
	assert.Nil(t, drafter["default_machine_pool"])
	assert.Contains(t, drafter["run_on"], "no_machine")
	assert.Equal(t, false, drafter["available"])
	assert.Equal(t, []any{"get_gtm_campaign_brief", "get_gtm_drafting_brief"}, drafter["missing_tools"])
	assert.Contains(t, drafter["not_usable"], "not usable yet")
	assert.Contains(t, drafter["not_usable"], "get_gtm_drafting_brief")
	assert.Contains(t, drafter["not_usable"], "Do not create a workflow from it")
	for _, out := range []map[string]any{finder, drafter} {
		assert.Contains(t, out["run_on"], "Enable it in a GTM project you own. Create one if you don't have one; it needs no repo.", "the enabler's own project")
	}
	assert.Contains(t, tool.Description(), "GTM project they own")

	list := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{}`))
	require.Len(t, list["templates"], 2)
	first := list["templates"].([]any)[0].(map[string]any)
	assert.Equal(t, "drafter", first["key"])
	assert.Equal(t, false, first["available"])
	assert.NotEmpty(t, first["missing_tools"])

	missing := runGTM(t, tool, gtmTestChat, `{"key":"nope"}`)
	assert.True(t, missing.IsError)
	assert.Contains(t, missing.Content, "never guess")
}

func TestGTMWorkflowTools_RunOnWithNoPool(t *testing.T) {
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true}), "No default pool is set")
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true}), "it needs no repo")
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true, DefaultMachinePoolID: "pool-9"}), "id pool-9")
}

// A pool the caller cannot see the name of is another person's: the agent
// is told so, and to use a machine or pool of the person's own.
func TestGTMWorkflowTools_RunOnOthersPool(t *testing.T) {
	runOn := gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true, NeedsMachine: true, DefaultMachinePoolID: "pool-9"})
	assert.Contains(t, runOn, "(id pool-9) is another person's pool")
	assert.Contains(t, runOn, "of their own")
	assert.Contains(t, runOn, "never with no machine")
}

// needs_machine without MCP (the blog publisher's checkout) is a machine,
// never no_machine.
func TestGTMWorkflowTools_RunOnNeedsMachine(t *testing.T) {
	runOn := gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMachine: true})
	assert.Contains(t, runOn, "Needs a machine")
	assert.Contains(t, runOn, "checkout of the site repository")
	assert.Contains(t, runOn, "never with no machine")
	assert.NotContains(t, runOn, "is fine")
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{}), "no_machine) is fine")
}

// The tools' own errors read as their fixed messages, never an internal one.
func TestGTMWorkflowTools_Errors(t *testing.T) {
	m := gtmWorkflowMock(t)
	m.LinkCampaignWorkflowFunc = func(context.Context, gtm.Actor, gtm.LinkCampaignWorkflowInput) (gtm.LinkCampaignWorkflowResult, error) {
		return gtm.LinkCampaignWorkflowResult{}, gtm.ErrWorkflowOtherOrg
	}
	resp := runGTM(t, newGTMTestTool(ToolLinkGtmWorkflow, m, nil), gtmTestChat, `{"campaign_id":"camp-1","workflow_id":"wf-1","purpose":"OTHER"}`)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "another organization")
	assert.Contains(t, resp.Content, "Nothing was saved")

	// The link was saved; only the workflow's org was not set.
	m.LinkCampaignWorkflowFunc = func(context.Context, gtm.Actor, gtm.LinkCampaignWorkflowInput) (gtm.LinkCampaignWorkflowResult, error) {
		return gtm.LinkCampaignWorkflowResult{}, gtm.ErrWorkflowOrgUnset
	}
	resp = runGTM(t, newGTMTestTool(ToolLinkGtmWorkflow, m, nil), gtmTestChat, `{"campaign_id":"camp-1","workflow_id":"wf-1","purpose":"OTHER"}`)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "the link was saved, but the workflow's organization could not be set: link it again")
	assert.NotContains(t, resp.Content, "Nothing was saved")
}

// Over the real service, an org the gate refuses reads exactly as a missing
// row, and a service that is not one reads as GTM unavailable.
func TestGTMWorkflowTools_GateAndUnavailable(t *testing.T) {
	svc, _ := gtmRealService(gtmRows{})
	tool := newGTMTestTool(ToolLinkGtmWorkflow, svc, nil)
	in := `{"campaign_id":"camp-9","workflow_id":"wf-9","purpose":"OTHER"}`
	refused := runGTM(t, tool, gtmOtherChat, in)
	assert.True(t, refused.IsError)
	assert.Contains(t, refused.Content, "never guess")

	resp := runGTM(t, NewToolsFactory(&ToolsOptions{}).GetGtmWorkflowTemplate(), gtmTestChat, `{}`)
	assert.True(t, resp.IsError)
}

// A template longer than one tool result arrives in parts that, joined,
// are the whole definition, each part within the tool output ceiling, so
// the wrapper never cuts one.
func TestGTMWorkflowTools_TemplatePages(t *testing.T) {
	var big string
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if len(d.Definition) > len(big) {
			big = d.Definition
		}
	}
	// A 256 KiB template, the largest a template may be.
	for len(big)+40 < gtm.MaxWorkflowTemplateBytes {
		big += "# a comment line that pads the template\n"
	}
	require.LessOrEqual(t, len(big), gtm.MaxWorkflowTemplateBytes)
	m := &gtm.MockService{GetWorkflowTemplateFunc: func(context.Context, gtm.Actor, gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error) {
		return gtm.WorkflowTemplate{Key: "big", Name: "Big", Purpose: gtm.WorkflowDrafter, Definition: big, Available: true, DescriptionMD: strings.Repeat("d", 4000)}, nil
	}}
	var got strings.Builder
	start, column, pages := 1, 1, 0
	for {
		resp := runGTM(t, newGTMTestTool(ToolGetGtmWorkflowTemplate, m, nil), gtmTestChat, fmt.Sprintf(`{"key":"big","start_line":%d,"start_column":%d}`, start, column))
		require.False(t, resp.IsError, resp.Content)
		require.LessOrEqual(t, len(resp.Content), MaxOutputSize, "a part fits one result: the wrapper never cuts it")
		out := decodeGTM(t, resp)
		got.WriteString(out["definition"].(string))
		assert.Contains(t, out["definition_lines"], " of ")
		pages++
		next, ok := out["next_start_line"].(float64)
		if !ok {
			break
		}
		start = int(next)
		column = int(out["next_start_column"].(float64))
		require.Less(t, pages, 40)
	}
	assert.Equal(t, big, got.String(), "the parts are the whole definition")
	assert.Greater(t, pages, 8)

	small := decodeGTM(t, runGTM(t, newGTMTestTool(ToolGetGtmWorkflowTemplate, gtmWorkflowMock(t), nil), gtmTestChat, `{"key":"prospect-finder"}`))
	assert.Equal(t, "name: x", small["definition"])
	assert.NotContains(t, small, "definition_lines", "a short definition comes whole, as before")
	assert.Contains(t, getGtmWorkflowTemplateDescription, "create_workflow gtm_template")
}

// A description as long as a template may have (and longer once
// JSON-escaped) never starves the definition: it comes once, cut to fit,
// and every part still makes progress.
func TestGTMWorkflowTools_TemplatePagesLongDescription(t *testing.T) {
	big := strings.Repeat("step: \"a line of the template\"\n", 3000)
	description := strings.Repeat("\"<雪>\"", gtm.MaxShortTextLen/5)
	m := &gtm.MockService{GetWorkflowTemplateFunc: func(context.Context, gtm.Actor, gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error) {
		return gtm.WorkflowTemplate{Key: "big", Definition: big, Available: true, DescriptionMD: description}, nil
	}}
	var got strings.Builder
	line, column := 1, 1
	for pages := 0; ; pages++ {
		require.Less(t, pages, 40)
		resp := runGTM(t, newGTMTestTool(ToolGetGtmWorkflowTemplate, m, nil), gtmTestChat, fmt.Sprintf(`{"key":"big","start_line":%d,"start_column":%d}`, line, column))
		require.False(t, resp.IsError, resp.Content)
		require.LessOrEqual(t, len(resp.Content), MaxOutputSize)
		out := decodeGTM(t, resp)
		if pages == 0 {
			assert.True(t, strings.HasPrefix(description, out["description_md"].(string)))
			assert.NotEmpty(t, out["description_md"])
			assert.Equal(t, true, out["description_truncated"])
		} else {
			assert.NotContains(t, out, "description_md", "the description comes with the first part only")
		}
		part := out["definition"].(string)
		require.NotEmpty(t, part, "every part makes progress")
		got.WriteString(part)
		next, ok := out["next_start_line"].(float64)
		if !ok {
			break
		}
		line, column = int(next), int(out["next_start_column"].(float64))
	}
	assert.Equal(t, big, got.String())
}

func TestGTMWorkflowTools_OversizedLine(t *testing.T) {
	big := "prompt: " + strings.Repeat("\\\"\\\\\t<雪>", 18000) + "\nend: true\n"
	require.LessOrEqual(t, len(big), gtm.MaxWorkflowTemplateBytes)
	m := &gtm.MockService{GetWorkflowTemplateFunc: func(context.Context, gtm.Actor, gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error) {
		return gtm.WorkflowTemplate{Key: "big", Definition: big, Available: true}, nil
	}}
	var got strings.Builder
	line, column := 1, 1
	for pages := 0; ; pages++ {
		require.Less(t, pages, 100)
		resp := runGTM(t, newGTMTestTool(ToolGetGtmWorkflowTemplate, m, nil), gtmTestChat, fmt.Sprintf(`{"key":"big","start_line":%d,"start_column":%d}`, line, column))
		require.False(t, resp.IsError, resp.Content)
		require.LessOrEqual(t, len(resp.Content), MaxOutputSize)
		out := decodeGTM(t, resp)
		part := out["definition"].(string)
		require.NotEmpty(t, part)
		got.WriteString(part)
		next, ok := out["next_start_line"].(float64)
		if !ok {
			break
		}
		line, column = int(next), int(out["next_start_column"].(float64))
	}
	assert.Equal(t, big, got.String())
}

// create_workflow's gtm_template reads the definition on the server, so a
// template no agent could copy through a tool call (up to 256 KiB) still
// becomes a workflow; an unusable or unknown one is refused.
func TestGTMWorkflowTools_TemplateSource(t *testing.T) {
	src := gtmTemplateSource(gtmChats{}, gtmWorkflowMock(t))
	require.NotNil(t, src)
	ctx := rctx.NewToolContext(context.Background(), gtmTestChat, "thread-1", nil, nil)
	def, err := src(ctx, "prospect-finder")
	require.NoError(t, err)
	assert.Equal(t, "name: x", def)
	_, err = src(ctx, "drafter")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not usable yet")
	_, err = src(ctx, "nope")
	require.Error(t, err)
	assert.Nil(t, gtmTemplateSource(gtmChats{}, nil), "no GTM service: no source")
}
