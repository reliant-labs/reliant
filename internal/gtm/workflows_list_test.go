// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
)

const gtmDef = `name: x
description: %s
%striggers:
  - name: weekly
    schedule: {cron: "0 8 * * 1", timezone: UTC}
  - name: mail
    integration: {integration: gmail, events: [message.received]}
nodes:
  - {id: a, type: workflow, args: {tools: [list_gtm_calendar]}}
`

func TestListWorkflows(t *testing.T) {
	f := newWorkflowFixture(t)
	c := f.campaign(t, person)
	add := func(id, owner, org, def string) {
		f.cat.workflows[id] = &WorkflowInfo{ID: id, Name: id, Slug: id, OwnerID: owner, OrgID: org, Complete: true}
		f.cat.defs[id] = def
	}
	f.cat.defs = map[string]string{
		"wf-private": fmt.Sprintf(gtmDef, "Secret plan", ""),
		"wf-mate":    fmt.Sprintf(gtmDef, "Shared one", ""),
		"wf-other":   fmt.Sprintf(gtmDef, "Org B's", ""),
	}
	add("wf-watch", person.UserID, orgA, fmt.Sprintf(gtmDef, "Watches signals", ""))
	add("wf-comment", person.UserID, orgA, "name: x\n# list_gtm_calendar is not used\nnodes: []\n")
	add("wf-input", person.UserID, orgA, fmt.Sprintf(gtmDef, "Drafts", "inputs: {campaign_id: {type: string, default: "+c.ID+"}}\n"))
	add("wf-unset", person.UserID, orgA, fmt.Sprintf(gtmDef, "Drafts", "inputs: {campaign_id: {type: string, required: true}}\n"))
	add("wf-mate-linked", "u-mate", orgA, fmt.Sprintf(gtmDef, "Mate's private notes", "inputs: {campaign_id: {type: string}}\n"))
	for _, l := range []LinkCampaignWorkflowInput{{CampaignID: c.ID, WorkflowID: "wf-mine", Purpose: WorkflowProspectFinder, Label: "Weekly"}} {
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, l)
		require.NoError(t, err)
	}
	mate := Actor{UserID: "u-mate", OrgID: orgA, Kind: ActorPerson}
	_, err := f.svc.LinkCampaignWorkflow(ctx(), mate, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mate-linked", Purpose: WorkflowDrafter})
	require.NoError(t, err)

	list := func(a Actor) map[string]Workflow {
		t.Helper()
		res, err := f.svc.ListWorkflows(ctx(), a)
		require.NoError(t, err)
		assert.False(t, res.Truncated)
		out := map[string]Workflow{}
		for _, w := range res.Workflows {
			out[w.ID] = w
		}
		return out
	}
	got := list(person)
	ids := make([]string, 0, len(got))
	for id := range got {
		ids = append(ids, id)
	}
	assert.ElementsMatch(t, []string{"wf-mine", "wf-mate-linked", "wf-mate", "wf-watch", "wf-input", "wf-unset"}, ids,
		"linked, own and shared; never a teammate's private one, another org's, or one that only mentions a tool")

	mine := got["wf-mine"]
	assert.Equal(t, []WorkflowLink{{WorkflowID: "wf-mine", CampaignID: c.ID, CampaignName: "Outreach", Purpose: WorkflowProspectFinder, Label: "Weekly"}}, mine.Campaigns)
	assert.Equal(t, "chat-run-1", mine.Activity.LastRunChatID)

	watch := got["wf-watch"]
	assert.Equal(t, "Watches signals", watch.Description)
	assert.Empty(t, watch.Campaigns)
	assert.False(t, watch.CampaignUnset, "it takes no campaign: the whole org's")
	assert.Equal(t, []WorkflowTrigger{
		{Kind: WorkflowTriggerSchedule, Schedule: &WorkflowSchedule{Cron: []string{"0 8 * * 1"}, Timezone: "UTC"}},
		{Kind: WorkflowTriggerIntegration, Integration: "gmail", Events: []string{"message.received"}},
	}, watch.Triggers, "what it declares, before it is set up")

	assert.Equal(t, []WorkflowLink{{WorkflowID: "wf-input", CampaignID: c.ID, CampaignName: "Outreach"}}, got["wf-input"].Campaigns, "the campaign its input names")
	assert.True(t, got["wf-unset"].CampaignUnset)

	linked := got["wf-mate-linked"]
	assert.Empty(t, linked.Description, "a private one's text stays its owner's")
	assert.Empty(t, linked.Triggers)
	assert.False(t, linked.CampaignUnset)
	assert.Empty(t, got["wf-mate"].Activity.LastRunChatID, "a teammate's run is never linked")
	assert.Equal(t, WorkflowRunFailed, got["wf-mate"].Activity.LastRunState)

	assert.Contains(t, list(mate), "wf-private", "its owner sees it")
	assert.Equal(t, "Mate's private notes", list(mate)["wf-mate-linked"].Description)
	assert.NotContains(t, list(Actor{UserID: person.UserID, OrgID: orgB, Kind: ActorPerson}), "wf-watch")
}

func TestListWorkflowsBounded(t *testing.T) {
	f := newWorkflowFixture(t)
	f.cat.defs = map[string]string{}
	for i := range MaxListedWorkflows + 5 {
		id := fmt.Sprintf("wf-%03d", i)
		f.cat.workflows[id] = &WorkflowInfo{ID: id, Name: id, OwnerID: person.UserID, OrgID: orgA}
		f.cat.defs[id] = fmt.Sprintf(gtmDef, "d", "")
	}
	res, err := f.svc.ListWorkflows(ctx(), person)
	require.NoError(t, err)
	assert.Len(t, res.Workflows, MaxListedWorkflows)
	assert.True(t, res.Truncated)

	t.Run("workflows that only mention a tool do not crowd out one that uses it", func(t *testing.T) {
		f := newWorkflowFixture(t)
		f.cat.defs = map[string]string{"wf-zz": fmt.Sprintf(gtmDef, "d", "")}
		f.cat.workflows["wf-zz"] = &WorkflowInfo{ID: "wf-zz", Name: "wf-zz", OwnerID: person.UserID, OrgID: orgA}
		for i := range MaxListedWorkflows + 5 {
			id := fmt.Sprintf("wf-%03d", i)
			f.cat.workflows[id] = &WorkflowInfo{ID: id, Name: id, OwnerID: person.UserID, OrgID: orgA}
			f.cat.defs[id] = "name: x\n# list_gtm_calendar is not used\nnodes: []\n"
		}
		res, err := f.svc.ListWorkflows(ctx(), person)
		require.NoError(t, err)
		require.Len(t, res.Workflows, 1)
		assert.Equal(t, "wf-zz", res.Workflows[0].ID)
		assert.False(t, res.Truncated)
	})
}

// The text the catalog looks for is in every GTM tool's name, so a new tool
// named otherwise fails here rather than hiding the workflows that use it.
func TestGTMToolNames(t *testing.T) {
	// Product analytics is GTM-gated but no GTM record: a workflow that uses
	// it alone is not a GTM one.
	notGTM := map[string]bool{"read_product_analytics": true}
	for name, feature := range toolcatalog.FeatureGatedTools() {
		if feature == "gtm" && !strings.HasPrefix(name, "cogny__") && !notGTM[name] {
			assert.True(t, gtmTool(name), name)
		}
	}
	for _, d := range DefaultWorkflowTemplates() {
		assert.True(t, parseWorkflowDefinition(d.Definition).usesGTM, d.Key)
	}
	assert.False(t, gtmTool("!list_gtm_ads"))
	assert.True(t, gtmTool("tag:gtm"))
}

func TestWorkflowTemplateOrgWide(t *testing.T) {
	f := newWorkflowFixture(t)
	res, err := f.svc.ListWorkflowTemplates(ctx(), person, ListWorkflowTemplatesInput{})
	require.NoError(t, err)
	orgWide := map[string]bool{}
	for _, tpl := range res.Templates {
		orgWide[tpl.Key] = tpl.OrgWide
	}
	assert.True(t, orgWide["signal-watch"])
	assert.True(t, orgWide["reply-watcher"])
	assert.False(t, orgWide["drafter"])
}
