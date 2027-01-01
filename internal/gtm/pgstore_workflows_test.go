// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The linked-workflow tables over a migrated Postgres: links are unique per
// campaign and same-org, a deleted campaign takes its links with it, and the
// templates seed once, refresh only an untouched seed, and keep keys unique.
func TestPGStoreWorkflows(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	cat := &fakeCatalog{workflows: map[string]*WorkflowInfo{
		"wf-1":       {ID: "wf-1", Name: "One", Slug: "one", OwnerID: person.UserID, OrgID: orgA},
		"wf-orgless": {ID: "wf-orgless", Name: "Old", Slug: "old", OwnerID: person.UserID},
		"wf-b":       {ID: "wf-b", Name: "B", Slug: "b", OwnerID: person.UserID, OrgID: orgB},
	}}
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB), Workflows: cat})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}

	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	camp, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Outreach", StrategyID: strategy.ID})
	require.NoError(t, err)

	t.Run("an item keeps the chat and workflow that drafted it through an update", func(t *testing.T) {
		cat.chats = map[string]string{agent.ChatID: "wf-1"}
		it, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "Text"})
		require.NoError(t, err)
		_, err = svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Title: ptr("Edited")})
		require.NoError(t, err)
		got, err := svc.GetItem(ctx, person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, "Edited", got.Title)
		assert.Equal(t, agent.ChatID, got.CreatedChatID)
		assert.Equal(t, "wf-1", got.CreatedWorkflowID)
	})

	t.Run("link, re-link, list, unlink", func(t *testing.T) {
		res, err := svc.LinkCampaignWorkflow(ctx, agent, LinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-1", Purpose: WorkflowDrafter, Label: "Mondays"})
		require.NoError(t, err)
		require.True(t, res.Created)
		again, err := svc.LinkCampaignWorkflow(ctx, person, LinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-1", Purpose: WorkflowOther})
		require.NoError(t, err)
		assert.False(t, again.Created)
		assert.Equal(t, res.Workflow.ID, again.Workflow.ID)

		orgless, err := svc.LinkCampaignWorkflow(ctx, person, LinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
		require.NoError(t, err)
		assert.True(t, orgless.Created)
		assert.Equal(t, orgA, cat.workflows["wf-orgless"].OrgID, "assigned the campaign's org on link")

		_, err = svc.LinkCampaignWorkflow(ctx, person, LinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-b", Purpose: WorkflowOther})
		require.ErrorIs(t, err, ErrWorkflowOtherOrg)

		links, err := st.ListWorkflowLinks(ctx, orgA, 1)
		require.NoError(t, err)
		assert.Equal(t, []WorkflowLink{{WorkflowID: "wf-orgless", CampaignID: camp.ID, CampaignName: "Outreach", Purpose: WorkflowOther}}, links, "newest first, at most limit")
		links, err = st.ListWorkflowLinks(ctx, orgB, 10)
		require.NoError(t, err)
		assert.Empty(t, links)
		names, err := st.CampaignNames(ctx, orgA, []string{camp.ID, "nope"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{camp.ID: "Outreach"}, names)
		names, err = st.CampaignNames(ctx, orgB, []string{camp.ID})
		require.NoError(t, err)
		assert.Empty(t, names)

		list, err := svc.ListCampaignWorkflows(ctx, person, ListCampaignWorkflowsInput{CampaignID: camp.ID})
		require.NoError(t, err)
		require.Len(t, list.Workflows, 2)
		assert.Equal(t, "wf-1", list.Workflows[0].WorkflowID, "oldest first")
		assert.Equal(t, WorkflowDrafter, list.Workflows[0].Purpose)
		assert.Equal(t, "Mondays", list.Workflows[0].Label)
		assert.Equal(t, "One", list.Workflows[0].WorkflowName)

		_, err = svc.ListCampaignWorkflows(ctx, personB, ListCampaignWorkflowsInput{CampaignID: camp.ID})
		require.ErrorIs(t, err, ErrNotFound, "another org's campaign")
		require.ErrorIs(t, svc.UnlinkCampaignWorkflow(ctx, personB, UnlinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-1"}), ErrNotFound)

		require.NoError(t, svc.UnlinkCampaignWorkflow(ctx, person, UnlinkCampaignWorkflowInput{CampaignID: camp.ID, WorkflowID: "wf-orgless"}))
		list, err = svc.ListCampaignWorkflows(ctx, person, ListCampaignWorkflowsInput{CampaignID: camp.ID})
		require.NoError(t, err)
		assert.Len(t, list.Workflows, 1)
	})

	t.Run("a link to another org's campaign is refused by the composite key", func(t *testing.T) {
		row := &store.GtmCampaignWorkflow{ID: "link-x", OrgID: orgB, CampaignID: camp.ID, WorkflowID: "wf-b", WorkflowOwnerID: "u", Purpose: string(WorkflowOther), CreatedBy: "u", CreatedAt: time.Now()}
		err := st.InTx(ctx, func(ctx context.Context) error { return st.CreateCampaignWorkflow(ctx, row) })
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "campaign_id", link.Field)
	})

	t.Run("an unknown purpose is a CHECK", func(t *testing.T) {
		row := &store.GtmCampaignWorkflow{ID: "link-y", OrgID: orgA, CampaignID: camp.ID, WorkflowID: "wf-9", WorkflowOwnerID: "u", Purpose: "GTM_WORKFLOW_PURPOSE_UNSPECIFIED", CreatedBy: "u", CreatedAt: time.Now()}
		err := st.InTx(ctx, func(ctx context.Context) error { return st.CreateCampaignWorkflow(ctx, row) })
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("templates seed once per org, with needs_mcp", func(t *testing.T) {
		res, err := svc.ListWorkflowTemplates(ctx, agent, ListWorkflowTemplatesInput{})
		require.NoError(t, err)
		require.Len(t, res.Templates, len(DefaultWorkflowTemplates()))
		for _, tpl := range res.Templates {
			assert.False(t, tpl.NeedsMCP, tpl.Key)
			// Only the rebuild outreach clones and builds a repository.
			assert.Equal(t, tpl.Key == "rebuild-outreach", tpl.NeedsMachine, tpl.Key)
			assert.Empty(t, tpl.DefaultMachinePoolID, tpl.Key)
		}
		rows := []*store.GtmWorkflowTemplate{seededWorkflowTemplateRow(orgA, DefaultWorkflowTemplates()[0], time.Now())}
		require.NoError(t, st.InTx(ctx, func(ctx context.Context) error { return st.SeedWorkflowTemplates(ctx, rows) }), "a re-seed skips held keys")
		all, err := st.ListWorkflowTemplates(ctx, orgA)
		require.NoError(t, err)
		assert.Len(t, all, len(DefaultWorkflowTemplates()))
		b, err := svc.ListWorkflowTemplates(ctx, personB, ListWorkflowTemplatesInput{})
		require.NoError(t, err)
		assert.Len(t, b.Templates, len(DefaultWorkflowTemplates()), "every org gets its own")
		assert.NotEqual(t, res.Templates[0].ID, b.Templates[0].ID)
	})

	t.Run("a person's upserts round-trip; keys stay unique", func(t *testing.T) {
		tpl, err := svc.GetWorkflowTemplate(ctx, person, GetWorkflowTemplateInput{Key: "crm-sync"})
		require.NoError(t, err)
		up, err := svc.UpsertWorkflowTemplate(ctx, person, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: tpl.Revision, DefaultMachinePoolID: ptr("pool-abc")})
		require.NoError(t, err)
		assert.Equal(t, "pool-abc", up.Template.DefaultMachinePoolID)
		assert.Equal(t, tpl.Revision+1, up.Template.Revision)
		assert.Equal(t, WorkflowTemplateSeed, up.Template.Source)
		assert.Equal(t, person.UserID, up.Template.UpdatedBy)

		_, err = svc.UpsertWorkflowTemplate(ctx, agent, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: up.Template.Revision, DefaultMachinePoolID: ptr("")})
		require.ErrorIs(t, err, ErrPersonOnly)

		created, err := svc.UpsertWorkflowTemplate(ctx, person, UpsertWorkflowTemplateInput{Key: "webinar", Name: ptr("Webinar"), Purpose: ptr(WorkflowOther), Definition: ptr(DefaultWorkflowTemplates()[2].Definition)})
		require.NoError(t, err)
		assert.Equal(t, WorkflowTemplatePerson, created.Template.Source)
		_, err = svc.UpsertWorkflowTemplate(ctx, person, UpsertWorkflowTemplateInput{Key: "webinar", Name: ptr("Again"), Purpose: ptr(WorkflowOther), Definition: ptr(DefaultWorkflowTemplates()[2].Definition)})
		require.ErrorIs(t, err, ErrWorkflowTemplateExists)
		// A definition up to 256 KiB is stored (the database's CHECK agrees
		// with MaxWorkflowTemplateBytes); one byte more is refused.
		big := DefaultWorkflowTemplates()[2].Definition
		for len(big) < MaxWorkflowTemplateBytes {
			big += "#"
		}
		big = big[:MaxWorkflowTemplateBytes]
		large, err := svc.UpsertWorkflowTemplate(ctx, person, UpsertWorkflowTemplateInput{Key: "large", Name: ptr("Large"), Purpose: ptr(WorkflowOther), Definition: ptr(big)})
		require.NoError(t, err)
		got, err := svc.GetWorkflowTemplate(ctx, person, GetWorkflowTemplateInput{Key: "large"})
		require.NoError(t, err)
		assert.Equal(t, big, got.Definition)
		// Bypass service validation to exercise the migrated CHECK itself.
		_, err = env.SQL.Exec(`UPDATE gtm_workflow_templates SET definition = $1 WHERE id = $2`, big+"#", large.Template.ID)
		require.Error(t, err, "the database rejects 256 KiB + 1 independently of the service")
		assert.Contains(t, err.Error(), "23514", "check_violation")
		_, err = svc.UpsertWorkflowTemplate(ctx, person, UpsertWorkflowTemplateInput{ID: large.Template.ID, ExpectedRevision: large.Template.Revision, Definition: ptr(big + "#")})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("a newer seed refreshes an untouched seed only, keeping its pool", func(t *testing.T) {
		_, err := env.SQL.Exec(`UPDATE gtm_workflow_templates SET seed_version = 0, definition = 'old' WHERE org_id = $1`, orgA)
		require.NoError(t, err)
		_, err = env.SQL.Exec(`UPDATE gtm_workflow_templates SET source = 'GTM_WORKFLOW_TEMPLATE_SOURCE_PERSON' WHERE org_id = $1 AND key = 'drafter'`, orgA)
		require.NoError(t, err)
		res, err := svc.ListWorkflowTemplates(ctx, person, ListWorkflowTemplatesInput{})
		require.NoError(t, err)
		for _, tpl := range res.Templates {
			switch tpl.Key {
			case "drafter", "webinar", "large":
				assert.NotEqual(t, WorkflowTemplateSeed, tpl.Source)
			case "crm-sync":
				assert.Equal(t, "pool-abc", tpl.DefaultMachinePoolID)
				assert.NotEqual(t, "old", tpl.Definition)
			default:
				assert.NotEqual(t, "old", tpl.Definition, tpl.Key)
			}
		}
		drafter, err := svc.GetWorkflowTemplate(ctx, person, GetWorkflowTemplateInput{Key: "drafter"})
		require.NoError(t, err)
		assert.Equal(t, "old", drafter.Definition, "a person's template is never replaced")
	})

	t.Run("deleting a campaign removes its links", func(t *testing.T) {
		_, err := env.SQL.Exec(`DELETE FROM gtm_campaigns WHERE id = $1`, camp.ID)
		require.NoError(t, err)
		n, err := st.CountCampaignWorkflows(ctx, orgA, camp.ID)
		require.NoError(t, err)
		assert.Zero(t, n)
	})
}
