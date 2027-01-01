// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// gtmOrgMembers is an authz.Membership: each user is a member of the orgs
// listed for them.
type gtmOrgMembers map[string][]string

func (m gtmOrgMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	for _, o := range m[userID] {
		if o == orgID {
			return true, true, nil
		}
	}
	return false, true, nil
}

// The linked-workflow adapters over a migrated Postgres.
func TestGtmWorkflowAdapters(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const owner, mate, outsider = storetest.SeedUserID, "gtm-mate", "gtm-outsider"
	org := gtmTestOrg
	other := "11111111-2222-3333-4444-555555555555"

	draft := func(id, slug string, orgID *string) {
		t.Helper()
		require.NoError(t, store.InsertWorkflowDraft(ctx, env.ORM, &core.WorkflowDraft{
			ID: id, UserID: owner, OrgID: orgID, Name: slug, Slug: slug, Definition: "name: " + slug,
			Status: core.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}))
	}
	draft("wf-orgless", "orgless", nil)
	draft("wf-private", "private", &org)
	draft("wf-shared", "shared", &org)
	_, err := env.SQL.Exec(`UPDATE workflow_drafts SET visibility = 'org', shared_at = now() WHERE id = 'wf-shared'`)
	require.NoError(t, err)

	members := gtmOrgMembers{owner: {org}, mate: {org}, outsider: {other}}
	person := func(userID string) context.Context {
		return auth.WithCredential(authz.WithMembership(auth.WithUser(ctx, userID, "user", ""), members), auth.CredentialSession)
	}

	// The viewer matrix of the read site (shareGuard.viewerReadSites): the
	// owner reads all as its owner, a viewer (a member of the org) only the
	// shared one and never as its owner, an outsider nothing.
	t.Run("gtmWorkflowCatalog.Get: owner, viewer, outsider", func(t *testing.T) {
		cat := gtmWorkflowCatalog{db: env.ORM}
		for _, id := range []string{"wf-orgless", "wf-private", "wf-shared"} {
			info, err := cat.Get(person(owner), owner, id)
			require.NoError(t, err, id)
			assert.Equal(t, owner, info.OwnerID, id)
			assert.True(t, info.CallerOwns, id)
		}
		for _, id := range []string{"wf-orgless", "wf-private", "wf-missing"} {
			_, err := cat.Get(person(mate), mate, id)
			require.ErrorIs(t, err, gtmsvc.ErrNotFound, "%s is not a teammate's to read", id)
		}
		info, err := cat.Get(person(mate), mate, "wf-shared")
		require.NoError(t, err, "a viewer reads a workflow shared with the org")
		assert.Equal(t, org, info.OrgID)
		assert.False(t, info.CallerOwns, "a viewer is never the owner: its link stamps nothing")
		for _, id := range []string{"wf-orgless", "wf-private", "wf-shared"} {
			_, err := cat.Get(person(outsider), outsider, id)
			require.ErrorIs(t, err, gtmsvc.ErrNotFound, "an outsider reads nothing (%s)", id)
		}
	})

	t.Run("gtmWorkflowCatalog.ListGTM: linked, own and shared; a teammate's private one never", func(t *testing.T) {
		gtmDraft := func(id, userID, orgID, def string) {
			t.Helper()
			require.NoError(t, store.InsertWorkflowDraft(ctx, env.ORM, &core.WorkflowDraft{
				ID: id, UserID: userID, OrgID: &orgID, Name: id, Slug: id, Definition: def, Status: core.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
			}))
		}
		const uses = "nodes: [{id: a, args: {tools: [save_gtm_item]}}]"
		gtmDraft("gtm-private", owner, org, uses)
		gtmDraft("gtm-linked", owner, org, uses)
		gtmDraft("gtm-shared", owner, org, uses)
		gtmDraft("gtm-hidden", owner, org, uses)
		gtmDraft("gtm-other-org", owner, other, uses)
		_, err := env.SQL.Exec(`UPDATE workflow_drafts SET visibility = 'org', shared_at = now() WHERE id = 'gtm-shared'`)
		require.NoError(t, err)
		_, err = env.SQL.Exec(`UPDATE workflow_drafts SET is_hidden = true WHERE id = 'gtm-hidden'`)
		require.NoError(t, err)

		list := func(userID string, limit int) map[string]gtmsvc.WorkflowSource {
			t.Helper()
			rows, err := gtmWorkflowCatalog{db: env.ORM}.ListGTM(person(userID), org, userID, []string{"gtm-linked", "gtm-other-org", "gone"}, limit)
			require.NoError(t, err)
			out := map[string]gtmsvc.WorkflowSource{}
			for _, r := range rows {
				out[r.ID] = r
			}
			return out
		}
		own := list(owner, 50)
		assert.Len(t, own, 3, "the org's own three; not a hidden one, another org's, or wf-* (no GTM tool)")
		for _, id := range []string{"gtm-private", "gtm-linked", "gtm-shared"} {
			require.Contains(t, own, id)
			assert.Equal(t, uses, own[id].Definition, id)
			assert.True(t, own[id].CallerOwns, id)
		}
		viewer := list(mate, 50)
		assert.Len(t, viewer, 2)
		assert.NotContains(t, viewer, "gtm-private")
		assert.Equal(t, uses, viewer["gtm-shared"].Definition)
		assert.False(t, viewer["gtm-shared"].CallerOwns)
		require.Contains(t, viewer, "gtm-linked")
		assert.Empty(t, viewer["gtm-linked"].Definition, "listed by its link, never read")
		assert.Contains(t, list(owner, 1), "gtm-linked", "the linked ones first")

		// An outsider is stopped at the gate; past it, they still read nothing.
		for id, w := range list(outsider, 50) {
			assert.Equal(t, "gtm-linked", id)
			assert.Empty(t, w.Definition)
		}
	})

	t.Run("gtmWorkflowCatalog.OfChat and CanOpenChat: a chat's workflow, and who may open it", func(t *testing.T) {
		cat := gtmWorkflowCatalog{db: env.ORM}
		chat := func(id, workflow string) {
			t.Helper()
			require.NoError(t, rowreads.Of(env.Repo).CreateChat(ctx, &db.Chat{ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: owner,
				OrgID: &org, WorkflowName: &workflow, CreatedAt: now, UpdatedAt: now, LastActive: now}))
		}
		chat("chat-by-slug", "private")
		chat("chat-by-ref", "project://Private")
		chat("chat-builtin", "builtin://agent")
		chat("chat-repo-workflow", "not-saved")
		for id, want := range map[string]string{
			"chat-by-slug": "wf-private", "chat-by-ref": "wf-private", "chat-builtin": "", "chat-repo-workflow": "", "chat-gone": "",
		} {
			got, err := cat.OfChat(ctx, id)
			require.NoError(t, err, id)
			assert.Equal(t, want, got, id)
		}

		_, err := env.SQL.Exec(`UPDATE chats SET visibility = 'org', shared_at = now() WHERE id = 'chat-by-ref'`)
		require.NoError(t, err)
		for _, tc := range []struct {
			user, chat string
			want       bool
		}{
			{owner, "chat-by-slug", true}, {owner, "chat-by-ref", true}, {owner, "chat-gone", false},
			{mate, "chat-by-slug", false}, {mate, "chat-by-ref", true},
			{outsider, "chat-by-slug", false}, {outsider, "chat-by-ref", false},
		} {
			got, err := cat.CanOpenChat(person(tc.user), tc.user, tc.chat)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got, "%s opens %s", tc.user, tc.chat)
		}
	})

	t.Run("gtmTriggerStatus.ForWorkflows: another org's trigger is ignored", func(t *testing.T) {
		config, err := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * 1"}, Timezone: "UTC", Overlap: core.ScheduleOverlapSkip})
		require.NoError(t, err)
		trigger := func(id, orgID string, enabled bool) {
			t.Helper()
			require.NoError(t, store.InsertTrigger(ctx, env.ORM, &core.Trigger{
				ID: id, UserID: owner, ProjectID: storetest.SeedProjectID, OrgID: &orgID, Name: id,
				Kind: core.TriggerKindSchedule, Enabled: enabled, Workflow: "private", Message: "go",
				Params: map[string]any{"campaign_id": "cmp-1"}, NoMachine: true, Config: config, ActingIdentity: core.ActingIdentityOwner, CreatedAt: now, UpdatedAt: now,
			}))
		}
		trigger("trg-in-org", org, false)
		trigger("trg-other-org", other, true)
		require.NoError(t, rowreads.Of(env.Repo).CreateChat(ctx, &db.Chat{ID: "chat-gtm-run", Title: "run", ProjectID: storetest.SeedProjectID, UserID: owner,
			CreatedAt: now, UpdatedAt: now, LastActive: now}))
		trg, chat := "trg-in-org", "chat-gtm-run"
		_, err = store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: "ev-gtm-1", TriggerID: &trg, UserID: owner,
			Kind: core.TriggerEventKindSchedule, DedupeKey: "ev-gtm-1", OccurredAt: now, Outcome: core.TriggerEventLaunched, ChatID: &chat, CreatedAt: now})
		require.NoError(t, err)

		acts, err := gtmTriggerStatus{db: env.ORM}.ForWorkflows(person(owner), org, owner, []string{"wf-private", "wf-shared"})
		require.NoError(t, err)
		require.Contains(t, acts, "wf-private")
		assert.Equal(t, 1, acts["wf-private"].Activations, "only the org's own activation counts")
		assert.False(t, acts["wf-private"].Enabled, "the other org's enabled trigger is not this org's")
		assert.NotContains(t, acts, "wf-shared")
		assert.Equal(t, chat, acts["wf-private"].LastRunChatID, "the owner gets the run")
		assert.Equal(t, gtmsvc.WorkflowRunRunning, acts["wf-private"].LastRunState)

		assert.Equal(t, []string{"cmp-1"}, acts["wf-private"].CampaignIDs)
		assert.Equal(t, []gtmsvc.WorkflowTrigger{{ID: "trg-in-org", Kind: gtmsvc.WorkflowTriggerSchedule,
			Schedule: &gtmsvc.WorkflowSchedule{Cron: []string{"0 9 * * 1"}, Timezone: "UTC"}}}, acts["wf-private"].Triggers)

		_, err = env.SQL.Exec(`UPDATE triggers SET own_schedule = '{"cron": ["30 7 * * 2"], "timezone": "owner"}' WHERE id = 'trg-in-org'`)
		require.NoError(t, err)
		viewer, err := gtmTriggerStatus{db: env.ORM}.ForWorkflows(person(mate), org, mate, []string{"wf-private"})
		require.NoError(t, err)
		assert.Equal(t, gtmsvc.WorkflowRunRunning, viewer["wf-private"].LastRunState, "a teammate sees the state")
		assert.Empty(t, viewer["wf-private"].LastRunChatID, "never the run")
		assert.Equal(t, []gtmsvc.WorkflowTrigger{{Kind: gtmsvc.WorkflowTriggerSchedule,
			Schedule: &gtmsvc.WorkflowSchedule{Cron: []string{"30 7 * * 2"}, Timezone: "owner", Own: true}}}, viewer["wf-private"].Triggers,
			"the schedule in force is the owner's own; the activation is not named to a teammate")
	})
}

// gtmOrgGate admits each user to the orgs gtmOrgMembers lists for them.
type gtmOrgGate struct{ gtmOrgMembers }

func (g gtmOrgGate) Allowed(ctx context.Context, _ featuregate.Feature, userID, orgID string) (bool, error) {
	member, _, err := g.IsMember(ctx, userID, orgID)
	return member, err
}

// Campaigns need no shared workflow (the apps no longer offer to share one):
// the owner links their own, a teammate sees it by that link without its
// definition, and no one else's unlinked one is listed.
func TestGtmCampaignWithAnUnsharedWorkflow(t *testing.T) {
	env := storetest.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	const owner, mate = storetest.SeedUserID, "gtm-mate"
	org := gtmTestOrg
	members := gtmOrgMembers{owner: {org}, mate: {org}}
	person := func(userID string) context.Context {
		return auth.WithCredential(authz.WithMembership(auth.WithUser(context.Background(), userID, "user", ""), members), auth.CredentialSession)
	}
	const definition = "name: outreach\ndescription: Drafts the Monday outreach\nnodes: [{id: a, args: {tools: [save_gtm_item]}}]"
	draft := func(id string, orgID *string) {
		t.Helper()
		require.NoError(t, store.InsertWorkflowDraft(context.Background(), env.ORM, &core.WorkflowDraft{
			ID: id, UserID: owner, OrgID: orgID, Name: id, Slug: id, Definition: definition,
			Status: core.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}))
	}
	draft("unshared", &org)
	draft("unshared-orgless", nil)

	svc := gtmsvc.New(gtmsvc.Deps{
		Store: gtmsvc.NewStore(env.ORM), Gate: gtmOrgGate{members},
		Workflows: gtmWorkflowCatalog{db: env.ORM, drafts: workflowdraftstest.New(t, env.Repo)},
		Triggers:  gtmTriggerStatus{db: env.ORM},
	})
	actor := func(userID string) gtmsvc.Actor {
		return gtmsvc.Actor{Kind: gtmsvc.ActorPerson, UserID: userID, OrgID: org}
	}
	strategy, err := svc.CreateStrategy(person(owner), actor(owner), gtmsvc.CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	campaign, err := svc.CreateCampaign(person(owner), actor(owner), gtmsvc.CreateCampaignInput{Name: "Outreach", StrategyID: strategy.ID})
	require.NoError(t, err)

	link := func(userID, workflowID string) (gtmsvc.LinkCampaignWorkflowResult, error) {
		return svc.LinkCampaignWorkflow(person(userID), actor(userID), gtmsvc.LinkCampaignWorkflowInput{
			CampaignID: campaign.ID, WorkflowID: workflowID, Purpose: gtmsvc.WorkflowDrafter,
		})
	}
	var linkErr *gtmsvc.LinkError
	_, err = link(mate, "unshared")
	require.ErrorAs(t, err, &linkErr, "a teammate links only what they can read")
	for _, id := range []string{"unshared", "unshared-orgless"} {
		res, err := link(owner, id)
		require.NoError(t, err, id)
		assert.True(t, res.Created, id)
	}

	for _, userID := range []string{owner, mate} {
		linked, err := svc.ListCampaignWorkflows(person(userID), actor(userID), gtmsvc.ListCampaignWorkflowsInput{CampaignID: campaign.ID})
		require.NoError(t, err, userID)
		require.Len(t, linked.Workflows, 2, userID)
		for _, w := range linked.Workflows {
			assert.False(t, w.WorkflowMissing, "%s: %s", userID, w.WorkflowID)
			assert.Equal(t, w.WorkflowID, w.WorkflowName, userID)
			assert.True(t, w.Complete, userID)
		}

		listed, err := svc.ListWorkflows(person(userID), actor(userID))
		require.NoError(t, err, userID)
		require.Len(t, listed.Workflows, 2, userID)
		for _, w := range listed.Workflows {
			assert.Equal(t, owner, w.OwnerID, userID)
			if userID == owner {
				assert.Equal(t, "Drafts the Monday outreach", w.Description, w.ID)
			} else {
				assert.Empty(t, w.Description, "%s is named by its link, never read", w.ID)
			}
		}
	}

	var shared int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM workflow_drafts WHERE visibility = 'org'`).Scan(&shared))
	assert.Zero(t, shared, "linking shares nothing")
}
