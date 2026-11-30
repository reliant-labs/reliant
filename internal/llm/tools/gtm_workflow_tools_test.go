// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

func gtmWorkflowMock(t *testing.T) *gtm.MockService {
	t.Helper()
	agent := func(a gtm.Actor) { assert.Equal(t, gtmAgent, a, "the tools act as the chat's agent") }
	finder := gtm.WorkflowTemplate{Key: "prospect-finder", Name: "Prospect finder", Purpose: gtm.WorkflowProspectFinder, Definition: "name: x", NeedsMCP: true,
		DefaultMachinePoolID: "pool-1", DefaultMachinePoolName: "outreach-pool", Revision: 2}
	drafter := gtm.WorkflowTemplate{Key: "drafter", Name: "Weekly drafter", Purpose: gtm.WorkflowDrafter, Definition: "name: y", Revision: 1}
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

	drafter := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{"key":"drafter"}`))
	assert.Equal(t, false, drafter["needs_mcp"])
	assert.Nil(t, drafter["default_machine_pool"])
	assert.Contains(t, drafter["run_on"], "no_machine")
	for _, out := range []map[string]any{finder, drafter} {
		assert.Contains(t, out["run_on"], "Enable it in a GTM project you own. Create one if you don't have one; it needs no repo.", "the enabler's own project")
	}
	assert.Contains(t, tool.Description(), "GTM project they own")

	list := decodeGTM(t, runGTM(t, tool, gtmTestChat, `{}`))
	require.Len(t, list["templates"], 2)
	assert.Equal(t, "drafter", list["templates"].([]any)[0].(map[string]any)["key"])

	missing := runGTM(t, tool, gtmTestChat, `{"key":"nope"}`)
	assert.True(t, missing.IsError)
	assert.Contains(t, missing.Content, "never guess")
}

func TestGTMWorkflowTools_RunOnWithNoPool(t *testing.T) {
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true}), "No default pool is set")
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true}), "it needs no repo")
	assert.Contains(t, gtmWorkflowRunOn(gtm.WorkflowTemplate{NeedsMCP: true, DefaultMachinePoolID: "pool-9"}), "id pool-9")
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
