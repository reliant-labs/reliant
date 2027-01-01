// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// fakeCatalog is a WorkflowCatalog over a map: readers maps a workflow to
// the users who may read it (its owner always may).
type fakeCatalog struct {
	workflows map[string]*WorkflowInfo
	readers   map[string][]string
	defs      map[string]string
	// chats is each chat's saved workflow, openTo who may open it; chatErr
	// fails both reads.
	chats    map[string]string
	openTo   map[string]string
	chatErr  error
	assigned []string
	// assignTo, when set, is the org AssignOrg reports the workflow has (one
	// that took another org first); assignErr fails it.
	assignTo  string
	assignErr error
}

func (c *fakeCatalog) Get(_ context.Context, userID, id string) (WorkflowInfo, error) {
	w, ok := c.workflows[id]
	if !ok {
		return WorkflowInfo{}, ErrNotFound
	}
	if w.OwnerID != userID && !strings.Contains(strings.Join(c.readers[id], ","), userID) {
		return WorkflowInfo{}, ErrNotFound
	}
	info := *w
	info.CallerOwns = w.OwnerID == userID
	return info, nil
}

func (c *fakeCatalog) AssignOrg(_ context.Context, ownerID, id, orgID string) (string, error) {
	w, ok := c.workflows[id]
	if !ok || w.OwnerID != ownerID {
		return "", ErrNotFound
	}
	switch {
	case c.assignErr != nil:
		return "", c.assignErr
	case c.assignTo != "":
		return c.assignTo, nil
	}
	if w.OrgID == "" {
		w.OrgID = orgID
		c.assigned = append(c.assigned, id)
	}
	return w.OrgID, nil
}

func (c *fakeCatalog) Describe(_ context.Context, orgID string, ids []string) (map[string]WorkflowInfo, error) {
	out := map[string]WorkflowInfo{}
	for _, id := range ids {
		if w, ok := c.workflows[id]; ok && w.OrgID == orgID {
			out[id] = *w
		}
	}
	return out, nil
}

func (c *fakeCatalog) OfChat(_ context.Context, chatID string) (string, error) {
	return c.chats[chatID], c.chatErr
}

func (c *fakeCatalog) CanOpenChat(_ context.Context, userID, chatID string) (bool, error) {
	return c.chatErr == nil && c.openTo[chatID] == userID, c.chatErr
}

// ListGTM reads every workflow of the org that is linked, or userID's to read
// and mentions a GTM tool, as the app's catalog does.
func (c *fakeCatalog) ListGTM(ctx context.Context, orgID, userID string, linked []string, limit int) ([]WorkflowSource, error) {
	var out []WorkflowSource
	for id, w := range c.workflows {
		isLinked := slices.Contains(linked, id)
		_, denied := c.Get(ctx, userID, id)
		if w.OrgID != orgID || (!isLinked && (denied != nil || !strings.Contains(c.defs[id], "gtm"))) {
			continue
		}
		src := WorkflowSource{WorkflowInfo: *w}
		if denied == nil {
			src.Definition = c.defs[id]
		}
		out = append(out, src)
	}
	slices.SortFunc(out, func(a, b WorkflowSource) int { return strings.Compare(a.ID, b.ID) })
	return out[:min(len(out), limit)], nil
}

// fakeTriggerStatus is each workflow's activity, as its owner (owners)
// reads it: anyone else gets no run, as the app's authz decision says.
type fakeTriggerStatus struct {
	acts   map[string]WorkflowActivity
	owners map[string]string
}

func (f fakeTriggerStatus) ForWorkflows(_ context.Context, _, viewerID string, ids []string) (map[string]WorkflowActivity, error) {
	out := map[string]WorkflowActivity{}
	for _, id := range ids {
		if a, ok := f.acts[id]; ok {
			if f.owners[id] != viewerID {
				a.LastRunChatID = ""
			}
			out[id] = a
		}
	}
	return out, nil
}

// fakeTools registers every tool but the ones named.
type fakeTools map[string]bool // tool -> not registered

func (f fakeTools) Has(name string) bool { return !f[name] }

type fakePools map[string]string // pool id -> owner

func (p fakePools) Name(_ context.Context, userID, poolID string) (string, error) {
	if p[poolID] == userID {
		return "pool " + poolID, nil
	}
	return "", nil
}

type workflowFixture struct {
	*fixture
	cat *fakeCatalog
}

func newWorkflowFixture(t *testing.T) *workflowFixture {
	t.Helper()
	f := newFixture(t)
	fired := t0.Add(-time.Hour)
	cat := &fakeCatalog{
		workflows: map[string]*WorkflowInfo{
			"wf-mine":         {ID: "wf-mine", Name: "Prospects", Slug: "prospects", OwnerID: person.UserID, OrgID: orgA, Complete: true},
			"wf-orgless":      {ID: "wf-orgless", Name: "Old", Slug: "old", OwnerID: person.UserID},
			"wf-mate-orgless": {ID: "wf-mate-orgless", Name: "Mate's old", Slug: "mates-old", OwnerID: "u-mate"},
			"wf-other":        {ID: "wf-other", Name: "B's", Slug: "bs", OwnerID: person.UserID, OrgID: orgB},
			"wf-mate":         {ID: "wf-mate", Name: "Shared", Slug: "shared", OwnerID: "u-mate", OrgID: orgA},
			"wf-private":      {ID: "wf-private", Name: "Private", Slug: "private", OwnerID: "u-mate", OrgID: orgA},
		},
		readers: map[string][]string{"wf-mate": {person.UserID}, "wf-mate-orgless": {person.UserID}},
	}
	triggers := fakeTriggerStatus{
		acts: map[string]WorkflowActivity{
			"wf-mine": {Activations: 1, Enabled: true, LastFiredAt: &fired, LastRunState: WorkflowRunSucceeded, LastRunChatID: "chat-run-1"},
			"wf-mate": {Activations: 2, Enabled: false, LastFiredAt: &fired, LastRunState: WorkflowRunFailed, LastRunChatID: "chat-run-2"},
		},
		owners: map[string]string{"wf-mine": person.UserID, "wf-mate": "u-mate"},
	}
	f.svc = New(Deps{
		Store:     f.store,
		Gate:      allowGate(orgA, orgB),
		Clock:     &MockClock{NowFunc: func() time.Time { return f.now }},
		Workflows: cat,
		Triggers:  triggers,
		Pools:     fakePools{"pool-1": person.UserID},
		Tools:     fakeTools{"record_gtm_reply": true, "list_gtm_crm_outbox": true},
	})
	return &workflowFixture{fixture: f, cat: cat}
}

func (f *workflowFixture) campaign(t *testing.T, a Actor) Campaign {
	t.Helper()
	c, err := f.svc.CreateCampaign(ctx(), a, CreateCampaignInput{Name: "Outreach", StrategyID: f.strategy(t, a)})
	require.NoError(t, err)
	return c
}

func TestLinkCampaignWorkflow(t *testing.T) {
	f := newWorkflowFixture(t)
	c := f.campaign(t, person)

	t.Run("an agent links its user's workflow; a re-link changes nothing", func(t *testing.T) {
		res, err := f.svc.LinkCampaignWorkflow(ctx(), agent, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine", Purpose: WorkflowProspectFinder, Label: "Weekly"})
		require.NoError(t, err)
		assert.True(t, res.Created)
		assert.Equal(t, "Prospects", res.Workflow.WorkflowName)
		assert.Equal(t, person.UserID, res.Workflow.WorkflowOwnerID)
		assert.True(t, res.Workflow.Activity.Enabled, "the link reports the activation, it does not change it")
		again, err := f.svc.LinkCampaignWorkflow(ctx(), agent, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine", Purpose: WorkflowDrafter})
		require.NoError(t, err)
		assert.False(t, again.Created)
		assert.Equal(t, res.Workflow.ID, again.Workflow.ID)
		assert.Equal(t, WorkflowProspectFinder, again.Workflow.Purpose, "the existing link is unchanged")
	})

	t.Run("a workflow with no org takes the campaign's", func(t *testing.T) {
		res, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
		require.NoError(t, err)
		assert.True(t, res.Created)
		assert.Equal(t, []string{"wf-orgless"}, f.cat.assigned)
		assert.Equal(t, orgA, f.cat.workflows["wf-orgless"].OrgID)
	})

	t.Run("only its owner's link stamps an org-less workflow", func(t *testing.T) {
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mate-orgless", Purpose: WorkflowOther})
		var link *LinkError
		require.ErrorAs(t, err, &link, "a non-owner reads it as missing")
		assert.Equal(t, "workflow_id", link.Field)
		assert.Empty(t, f.cat.workflows["wf-mate-orgless"].OrgID, "never stamped")
		assert.NotContains(t, f.cat.assigned, "wf-mate-orgless")
	})

	t.Run("another org's workflow is refused", func(t *testing.T) {
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-other", Purpose: WorkflowOther})
		require.ErrorIs(t, err, ErrWorkflowOtherOrg)
		assert.Equal(t, orgB, f.cat.workflows["wf-other"].OrgID, "never reassigned")
	})

	t.Run("a workflow the actor cannot read is a missing link", func(t *testing.T) {
		for _, id := range []string{"wf-private", "wf-nope"} {
			_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: id, Purpose: WorkflowOther})
			var link *LinkError
			require.ErrorAs(t, err, &link, id)
			assert.Equal(t, "workflow_id", link.Field)
		}
	})

	t.Run("a shared workflow of a teammate links", func(t *testing.T) {
		res, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mate", Purpose: WorkflowCRMSync})
		require.NoError(t, err)
		assert.Equal(t, "u-mate", res.Workflow.WorkflowOwnerID)
		assert.Empty(t, res.Workflow.Activity.LastRunChatID, "only the owner gets the run")
	})

	t.Run("another org's campaign is not found", func(t *testing.T) {
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.LinkCampaignWorkflow(ctx(), other, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-other", Purpose: WorkflowOther})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.ListCampaignWorkflows(ctx(), other, ListCampaignWorkflowsInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound)
		require.ErrorIs(t, f.svc.UnlinkCampaignWorkflow(ctx(), other, UnlinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine"}), ErrNotFound)
	})

	t.Run("bad input", func(t *testing.T) {
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine"})
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine", Purpose: WorkflowOther, Label: strings.Repeat("x", 101)})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("list: names, status, and the run for its owner only", func(t *testing.T) {
		res, err := f.svc.ListCampaignWorkflows(ctx(), person, ListCampaignWorkflowsInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.Len(t, res.Workflows, 3)
		byID := map[string]CampaignWorkflow{}
		for _, w := range res.Workflows {
			byID[w.WorkflowID] = w
		}
		assert.Equal(t, "chat-run-1", byID["wf-mine"].Activity.LastRunChatID)
		assert.Equal(t, WorkflowRunFailed, byID["wf-mate"].Activity.LastRunState)
		assert.Empty(t, byID["wf-mate"].Activity.LastRunChatID)
		assert.Equal(t, 2, byID["wf-mate"].Activity.Activations)

		mate := Actor{UserID: "u-mate", OrgID: orgA, Kind: ActorPerson}
		res, err = f.svc.ListCampaignWorkflows(ctx(), mate, ListCampaignWorkflowsInput{CampaignID: c.ID})
		require.NoError(t, err)
		for _, w := range res.Workflows {
			if w.WorkflowID == "wf-mine" {
				assert.Empty(t, w.Activity.LastRunChatID, "a teammate never gets another's run")
				assert.True(t, w.Activity.Enabled)
			}
		}
	})

	t.Run("a workflow that left the org reads as missing", func(t *testing.T) {
		f.cat.workflows["wf-mate"].OrgID = orgB
		res, err := f.svc.ListCampaignWorkflows(ctx(), person, ListCampaignWorkflowsInput{CampaignID: c.ID})
		require.NoError(t, err)
		for _, w := range res.Workflows {
			assert.Equal(t, w.WorkflowID == "wf-mate", w.WorkflowMissing, w.WorkflowID)
		}
		f.cat.workflows["wf-mate"].OrgID = orgA
	})

	t.Run("unlink", func(t *testing.T) {
		require.NoError(t, f.svc.UnlinkCampaignWorkflow(ctx(), agent, UnlinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mate"}))
		require.ErrorIs(t, f.svc.UnlinkCampaignWorkflow(ctx(), agent, UnlinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mate"}), ErrNotFound)
		res, err := f.svc.ListCampaignWorkflows(ctx(), person, ListCampaignWorkflowsInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Len(t, res.Workflows, 2)
	})
}

// A link that fails stamps no org: the assignment comes after it.
func TestLinkCampaignWorkflow_FailedLinkAssignsNoOrg(t *testing.T) {
	f := newWorkflowFixture(t)
	c := f.campaign(t, person)
	for i := range MaxCampaignWorkflows {
		id := fmt.Sprintf("wf-fill-%02d", i)
		f.cat.workflows[id] = &WorkflowInfo{ID: id, Name: id, Slug: id, OwnerID: person.UserID, OrgID: orgA}
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: id, Purpose: WorkflowOther})
		require.NoError(t, err)
	}
	_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrTooManyCampaignWorkflows)
	assert.Empty(t, f.cat.workflows["wf-orgless"].OrgID, "a failed link leaves the org unset")
	assert.Empty(t, f.cat.assigned)
}

func TestLinkCampaignWorkflow_NoCatalogIsUnavailable(t *testing.T) {
	f := newFixture(t)
	c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "C", StrategyID: f.strategy(t, person)})
	require.NoError(t, err)
	_, err = f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrWorkflowsUnavailable)
}

func TestWorkflowsGateRefusal(t *testing.T) {
	f := newWorkflowFixture(t)
	outside := Actor{UserID: "u-c", OrgID: "org-c", Kind: ActorPerson}
	_, err := f.svc.ListWorkflowTemplates(ctx(), outside, ListWorkflowTemplatesInput{})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.GetWorkflowTemplate(ctx(), outside, GetWorkflowTemplateInput{Key: "drafter"})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.LinkCampaignWorkflow(ctx(), outside, LinkCampaignWorkflowInput{CampaignID: "c", WorkflowID: "wf-mine", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrNotFound)
	assert.Empty(t, f.store.wf().templates, "a refused caller seeds nothing")
}

func TestWorkflowTemplates(t *testing.T) {
	f := newWorkflowFixture(t)

	t.Run("seeded lazily, once, with needs_mcp, needs_machine and availability", func(t *testing.T) {
		res, err := f.svc.ListWorkflowTemplates(ctx(), agent, ListWorkflowTemplatesInput{})
		require.NoError(t, err)
		require.Len(t, res.Templates, len(DefaultWorkflowTemplates()))
		mcp, machine, missing := map[string]bool{}, map[string]bool{}, map[string][]string{}
		for _, tpl := range res.Templates {
			mcp[tpl.Key] = tpl.NeedsMCP
			machine[tpl.Key] = tpl.NeedsMachine
			assert.Equal(t, len(tpl.MissingTools) == 0, tpl.Available, tpl.Key)
			if !tpl.Available {
				missing[tpl.Key] = tpl.MissingTools
			}
			assert.Equal(t, WorkflowTemplateSeed, tpl.Source)
			assert.Empty(t, tpl.DefaultMachinePoolID)
		}
		assert.Equal(t, map[string]bool{
			"prospect-finder": false, "crm-sync": false,
			"drafter": false, "reply-watcher": false, "follow-up-sender": false, "blog-publisher": false, "blog-pr-publisher": false,
			"founder-reminders": false, "fundraising-research": false, "fundraising-review": false, "growth-review": false, "investor-update": false, "teardown-outreach": false, "video-shotlist": false, "deck-writer": false,
			"event-finder": false, "event-follow-up": false, "signal-watch": false, "ads-results": false, "event-calendar": false, "rebuild-outreach": false, "investor-finder": false,
		}, mcp)
		assert.Equal(t, map[string]bool{
			"prospect-finder": false, "crm-sync": false, "blog-publisher": false, "blog-pr-publisher": false,
			"drafter": false, "reply-watcher": false, "follow-up-sender": false,
			"founder-reminders": false, "fundraising-research": false, "fundraising-review": false, "growth-review": false, "investor-update": false, "teardown-outreach": false, "video-shotlist": false, "deck-writer": false,
			"event-finder": false, "event-follow-up": false, "signal-watch": false, "ads-results": false, "event-calendar": false, "investor-finder": false,
			// It clones and builds the prospect's repository.
			"rebuild-outreach": true,
		}, machine)
		assert.Equal(t, map[string][]string{"reply-watcher": {"record_gtm_reply"}, "crm-sync": {"list_gtm_crm_outbox"}}, missing)
		again, err := f.svc.ListWorkflowTemplates(ctx(), person, ListWorkflowTemplatesInput{Purpose: WorkflowCRMSync})
		require.NoError(t, err)
		require.Len(t, again.Templates, 1)
		assert.Len(t, f.store.wf().templates, len(DefaultWorkflowTemplates()), "a second read seeds nothing")
	})

	t.Run("only a person upserts", func(t *testing.T) {
		tpl, err := f.svc.GetWorkflowTemplate(ctx(), agent, GetWorkflowTemplateInput{Key: "prospect-finder"})
		require.NoError(t, err)
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), agent, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: tpl.Revision, DefaultMachinePoolID: ptr("pool-1")})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), agent, UpsertWorkflowTemplateInput{Key: "mine", Name: ptr("Mine"), Purpose: ptr(WorkflowOther), Definition: ptr(tpl.Definition)})
		require.ErrorIs(t, err, ErrPersonOnly)
	})

	t.Run("a person sets the default pool; the seed stays the seed", func(t *testing.T) {
		tpl, err := f.svc.GetWorkflowTemplate(ctx(), person, GetWorkflowTemplateInput{Key: "prospect-finder"})
		require.NoError(t, err)
		res, err := f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: tpl.Revision, DefaultMachinePoolID: ptr("pool-1")})
		require.NoError(t, err)
		assert.Equal(t, "pool-1", res.Template.DefaultMachinePoolID)
		assert.Equal(t, "pool pool-1", res.Template.DefaultMachinePoolName, "named for its owner")
		assert.Equal(t, WorkflowTemplateSeed, res.Template.Source)
		assert.False(t, res.Template.NeedsMCP, "prospect-finder v2 runs with no machine")

		mate := Actor{UserID: "u-mate", OrgID: orgA, Kind: ActorAgent}
		got, err := f.svc.GetWorkflowTemplate(ctx(), mate, GetWorkflowTemplateInput{Key: "prospect-finder"})
		require.NoError(t, err)
		assert.Equal(t, "pool-1", got.DefaultMachinePoolID)
		assert.Empty(t, got.DefaultMachinePoolName, "another user's pool is not named")

		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: tpl.Revision, NeedsMCP: ptr(true)})
		var conflict *RevisionConflictError
		require.ErrorAs(t, err, &conflict)

		res, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{ID: tpl.ID, ExpectedRevision: res.Template.Revision, NeedsMCP: ptr(true)})
		require.NoError(t, err)
		assert.True(t, res.Template.NeedsMCP)
		assert.Equal(t, WorkflowTemplatePerson, res.Template.Source, "a content edit makes it the person's")
	})

	t.Run("a person creates one; the definition is checked", func(t *testing.T) {
		def := "name: mine\ninputs:\n  campaign_id:\n    type: string\nnodes: []\n"
		res, err := f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "mine", Name: ptr("Mine"), Purpose: ptr(WorkflowOther), Definition: ptr(def), NeedsMCP: ptr(true)})
		require.NoError(t, err)
		assert.True(t, res.Created)
		assert.True(t, res.Template.NeedsMCP)
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "mine", Name: ptr("Again"), Purpose: ptr(WorkflowOther), Definition: ptr(def)})
		require.ErrorIs(t, err, ErrWorkflowTemplateExists)

		for _, bad := range []string{
			"name: x\nnodes: []\n",
			"name: x\ninputs:\n  other: {type: string}\n",
			"name: x\nenabled: true\ninputs:\n  campaign_id: {type: string}\n",
			"name: x\ninputs:\n  campaign_id: {type: string}\ntriggers:\n  - name: t\n    enabled: true\n",
			"- not a mapping",
		} {
			_, err := f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "bad", Name: ptr("Bad"), Purpose: ptr(WorkflowOther), Definition: ptr(bad)})
			require.ErrorIs(t, err, ErrInvalidArgument, bad)
		}
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "Bad Key", Name: ptr("Bad"), Purpose: ptr(WorkflowOther), Definition: ptr(def)})
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "pool", Name: ptr("P"), Purpose: ptr(WorkflowOther), Definition: ptr(def), DefaultMachinePoolID: ptr("bad pool id")})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	// A reply watcher works for no one campaign (one per mailbox), so its
	// definition needs no campaign_id; it cannot then become another
	// purpose's, whose definition must name the campaign.
	t.Run("a reply watcher's definition needs no campaign_id, and keeps its purpose", func(t *testing.T) {
		def := "name: watch\nnodes: []\n"
		res, err := f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "watch", Name: ptr("Watch"), Purpose: ptr(WorkflowReplyWatcher), Definition: ptr(def)})
		require.NoError(t, err)
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{ID: res.Template.ID, ExpectedRevision: res.Template.Revision, Purpose: ptr(WorkflowOther)})
		require.ErrorIs(t, err, ErrInvalidArgument, "its definition names no campaign")
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{ID: res.Template.ID, ExpectedRevision: res.Template.Revision, Definition: ptr("name: watch2\nnodes: []\n")})
		require.NoError(t, err, "a change that gives no purpose is checked for the stored one")
		_, err = f.svc.UpsertWorkflowTemplate(ctx(), person, UpsertWorkflowTemplateInput{Key: "other", Name: ptr("Other"), Purpose: ptr(WorkflowOther), Definition: ptr(def)})
		require.ErrorIs(t, err, ErrInvalidArgument, "any other purpose's must name the campaign")
	})

	t.Run("an unknown key is not found", func(t *testing.T) {
		_, err := f.svc.GetWorkflowTemplate(ctx(), person, GetWorkflowTemplateInput{Key: "nope"})
		require.ErrorIs(t, err, ErrNotFound)
	})
}

// A seed's newer version replaces a SEED row nobody edited, keeping its pool,
// and never a person's.
func TestWorkflowTemplateSeedRefresh(t *testing.T) {
	f := newWorkflowFixture(t)
	_, err := f.svc.ListWorkflowTemplates(ctx(), person, ListWorkflowTemplatesInput{})
	require.NoError(t, err)
	for _, tpl := range f.store.wf().templates {
		tpl.SeedVersion = 0
		tpl.Definition = "old"
		if tpl.Key == "drafter" {
			tpl.Source = string(WorkflowTemplatePerson)
		}
		if tpl.Key == "crm-sync" {
			tpl.DefaultMachinePoolID = "pool-1"
		}
	}
	res, err := f.svc.ListWorkflowTemplates(ctx(), person, ListWorkflowTemplatesInput{})
	require.NoError(t, err)
	for _, tpl := range res.Templates {
		if tpl.Key == "drafter" {
			assert.Equal(t, "old", tpl.Definition, "a person's template is never replaced")
			continue
		}
		assert.NotEqual(t, "old", tpl.Definition, tpl.Key)
		if tpl.Key == "crm-sync" {
			assert.Equal(t, "pool-1", tpl.DefaultMachinePoolID, "the pool a person set is kept")
		}
	}
}

// actionRef is an action node's uses reference (integration/action@major).
var actionRef = regexp.MustCompile(`uses: [a-z][a-z0-9_]*/[a-z][a-z0-9_.]*@[0-9]+`)

// Every seed: a purpose, YAML that declares inputs.campaign_id (but the
// per-mailbox reply watcher, which has none) and never enables itself, and
// (but the reply watcher and the org-wide CRM sync) a prompt that starts
// from the campaign brief. Nothing org-specific in a public repo.
func TestDefaultWorkflowTemplatesShape(t *testing.T) {
	purposes := map[WorkflowPurpose]bool{}
	for _, d := range DefaultWorkflowTemplates() {
		t.Run(d.Key, func(t *testing.T) {
			require.NoError(t, CheckWorkflowTemplateDefinition(d.Purpose, d.Definition))
			assert.True(t, workflowTemplateKey.MatchString(d.Key))
			assert.Positive(t, d.Version)
			assert.Equal(t, RequiredTools(d.Definition), d.RequiredTools, "RequiredTools lists what the definition names")
			assert.True(t, !d.NeedsMCP || d.NeedsMachine, "MCP needs a machine")
			assert.Contains(t, d.DescriptionMD, "Enable it in a GTM project you own. Create one if you don't have one; it needs no repo.")
			assert.NotContains(t, d.Definition, "enabled:")
			orgWide := slices.Contains(orgWidePurposes, d.Purpose)
			if d.Purpose == WorkflowReplyWatcher {
				assert.NotContains(t, d.Definition, "campaign_id", "one per mailbox: no campaign to name")
				assert.Contains(t, d.DescriptionMD, "stored where every member of the org can read them")
			} else if orgWide {
				assert.NotContains(t, d.Definition, "campaign_id", "org-wide: no campaign to name")
				if d.Purpose != WorkflowSignalWatch {
					assert.Contains(t, d.DescriptionMD, "no campaign to set")
				}
			} else if d.Purpose != WorkflowCRMSync && d.Purpose != WorkflowBlogPublisher && d.Key != "ads-results" {
				// The CRM sync drains the org's outbox, the blog publisher
				// the org's hosted blog and ads-results reads every ad of
				// the org: they name no campaign.
				assert.Contains(t, d.Definition, "{{ inputs.campaign_id }}")
			}
			// The CRM sync drains the org's outbox and the blog publisher
			// publishes texts a person approved: no campaign's brief.
			if !orgWide && d.Purpose != WorkflowCRMSync && d.Purpose != WorkflowBlogPublisher && d.Key != "ads-results" {
				assert.Contains(t, d.Definition, "get_gtm_campaign_brief", "a run reads the brief first")
			}
			text := d.Definition + d.DescriptionMD
			if d.Purpose == WorkflowCRMSync {
				// The one exception, by decision (Attio is the CRM GTM syncs
				// to): the CRM sync calls one CRM's REST API through that
				// CRM's integration, which fixes the origin the key goes to,
				// on an Attio connection; its description names the hosted
				// secret earlier versions read. Nothing else vendor- or
				// org-specific is allowed in it. (The attio actions' versions
				// would otherwise fail the "@" check.)
				for _, literal := range []string{"attio/request@1", "attio/self.get@1", "ATTIO_SECRET"} {
					require.Contains(t, text, literal)
					text = strings.ReplaceAll(text, literal, "")
				}
				text = regexp.MustCompile(`(?i)attio`).ReplaceAllString(text, "")
			}
			if d.Key == "rebuild-outreach" {
				// The rebuild outreach deploys with forge's own public CLI,
				// published to npm for anyone: a tool it runs, not org data.
				require.Contains(t, text, "@reliantlabs/forge@latest")
				text = strings.ReplaceAll(text, "@reliantlabs/forge@latest", "")
			}
			// An action node's uses names its integration action at a
			// major version (slack/message.post@1): the "@" there is the
			// reference's syntax, not an address.
			text = actionRef.ReplaceAllString(text, "uses: ")
			lower := strings.ToLower(text)
			for _, specific := range []string{"attio", "hubspot", "reliantlabs", "reliant-labs", "@"} {
				assert.NotContains(t, lower, specific)
			}
		})
		purposes[d.Purpose] = true
	}
	var followUp DefaultWorkflowTemplate
	for _, d := range DefaultWorkflowTemplates() {
		if d.Key == "follow-up-sender" {
			followUp = d
		}
	}
	require.Equal(t, "follow-up-sender", followUp.Key)
	assert.Equal(t, int32(4), followUp.Version)
	assert.Contains(t, followUp.Definition, "send_gtm_email")
	assert.Contains(t, followUp.Definition, "An unattended send that no auto-approve rule covers is refused: leave that follow-up APPROVED for a person to send, and say so in your output.")
	assert.Contains(t, followUp.DescriptionMD, "unattended only where an auto-approve rule a person made covers the send")
	for _, p := range workflowPurposes {
		assert.True(t, purposes[p], "no seed for %s", p)
	}
}

// RequiredTools keeps literal tool names only, from every tools list.
func TestRequiredTools(t *testing.T) {
	def := "name: x\nnodes:\n  - id: a\n    args:\n      tools: [b_tool, \"tag:web\", \"mcp__apollo__*\", \"mcp__crm__x\", \"!shell\", \"gtm_*\", \"{{ inputs.tools }}\", a_tool]\n  - id: b\n    args:\n      tools: [a_tool, c_tool]\n"
	assert.Equal(t, []string{"a_tool", "b_tool", "c_tool"}, RequiredTools(def))
	assert.Empty(t, RequiredTools("- not: [a mapping"))
	invoke := "name: x\nnodes:\n  - id: a\n    type: invoke_tool\n    tool: d_tool\n  - id: b\n    type: compute\n    tool: not_a_tool\n"
	assert.Equal(t, []string{"d_tool"}, RequiredTools(invoke), "an invoke_tool node's tool, and only its")
}

// An org-less workflow that took another org between the read and the stamp:
// the link this call made is removed, and one that was there before is kept.
func TestLinkCampaignWorkflow_StampRaceUndoesOnlyItsOwnLink(t *testing.T) {
	f := newWorkflowFixture(t)
	c := f.campaign(t, person)
	f.cat.assignTo = orgB

	_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrWorkflowOtherOrg)
	_, err = f.store.GetCampaignWorkflow(ctx(), orgA, c.ID, "wf-orgless")
	require.ErrorIs(t, err, ErrNotFound, "the link this call created is removed")

	existing := f.addLink(t, c.ID, "wf-orgless")
	_, err = f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrWorkflowOtherOrg)
	kept, err := f.store.GetCampaignWorkflow(ctx(), orgA, c.ID, "wf-orgless")
	require.NoError(t, err, "a link that was there before is kept")
	assert.Equal(t, existing, kept.ID)
}

// A stamp that fails after the link is saved is ErrWorkflowOrgUnset, and the
// link stays: linking again sets the org.
func TestLinkCampaignWorkflow_StampFailureKeepsTheLink(t *testing.T) {
	f := newWorkflowFixture(t)
	c := f.campaign(t, person)
	f.cat.assignErr = fmt.Errorf("lock wait: %w", ErrNotFound)

	_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
	require.ErrorIs(t, err, ErrWorkflowOrgUnset)
	_, err = f.store.GetCampaignWorkflow(ctx(), orgA, c.ID, "wf-orgless")
	require.NoError(t, err, "the link was saved")
	assert.Empty(t, f.cat.workflows["wf-orgless"].OrgID)

	f.cat.assignErr = nil
	res, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-orgless", Purpose: WorkflowOther})
	require.NoError(t, err)
	assert.False(t, res.Created)
	assert.Equal(t, orgA, f.cat.workflows["wf-orgless"].OrgID, "linking again sets it")
}

// addLink stores a link of workflowID to campaignID directly, as one made
// before this call, and returns its id.
func (f *workflowFixture) addLink(t *testing.T, campaignID, workflowID string) string {
	t.Helper()
	row := &store.GtmCampaignWorkflow{ID: "link-before", OrgID: orgA, CampaignID: campaignID, WorkflowID: workflowID,
		WorkflowOwnerID: person.UserID, Purpose: string(WorkflowOther), CreatedBy: person.UserID, CreatedAt: t0}
	require.NoError(t, f.store.CreateCampaignWorkflow(ctx(), row))
	return row.ID
}
