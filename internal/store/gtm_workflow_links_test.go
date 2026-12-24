package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// GTM's linked-workflow reads and the org assignment, over a migrated
// Postgres.
func TestGtmWorkflowLinkQueries(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	const orgA, orgB = "org-gtm-a", "org-gtm-b"

	draft := func(id, slug string, org *string) {
		t.Helper()
		if err := store.InsertWorkflowDraft(ctx, env.ORM, &core.WorkflowDraft{
			ID: id, UserID: storetest.SeedUserID, OrgID: org, Name: slug, Slug: slug, Definition: "name: " + slug,
			Status: core.WorkflowDraftStatusComplete, CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatalf("InsertWorkflowDraft(%s): %v", id, err)
		}
	}
	a, b := orgA, orgB
	draft("wf-orgless", "orgless", nil)
	draft("wf-a", "prospects", &a)
	draft("wf-b", "elsewhere", &b)

	t.Run("an org is assigned once, never replaced, and only by the owner", func(t *testing.T) {
		if _, err := store.SetWorkflowDraftOrg(ctx, env.ORM, "wf-orgless", "someone-else", orgA); !svcerr.IsNotFound(err) {
			t.Fatalf("SetWorkflowDraftOrg(not the owner) = %v; want NotFound", err)
		}
		if d, err := store.LoadWorkflowDraft(ctx, env.ORM, "wf-orgless"); err != nil || d.OrgID != nil {
			t.Fatalf("after a non-owner's assign: %+v, %v; want no org", d, err)
		}
		org, err := store.SetWorkflowDraftOrg(ctx, env.ORM, "wf-orgless", storetest.SeedUserID, orgA)
		if err != nil || org != orgA {
			t.Fatalf("SetWorkflowDraftOrg = %q, %v; want %q", org, err, orgA)
		}
		org, err = store.SetWorkflowDraftOrg(ctx, env.ORM, "wf-b", storetest.SeedUserID, orgA)
		if err != nil || org != orgB {
			t.Fatalf("SetWorkflowDraftOrg(other org) = %q, %v; want %q kept", org, err, orgB)
		}
		d, err := store.LoadWorkflowDraft(ctx, env.ORM, "wf-orgless")
		if err != nil || d.OrgID == nil || *d.OrgID != orgA || d.Version != 1 {
			t.Fatalf("after assign: %+v, %v; want org %s at version 1", d, err, orgA)
		}
		if _, err := store.SetWorkflowDraftOrg(ctx, env.ORM, "wf-missing", storetest.SeedUserID, orgA); !svcerr.IsNotFound(err) {
			t.Fatalf("SetWorkflowDraftOrg(missing) = %v; want NotFound", err)
		}
	})

	t.Run("drafts by id are the org's only", func(t *testing.T) {
		got, err := store.ListOrgWorkflowDraftsByID(ctx, env.ORM, orgA, []string{"wf-a", "wf-b", "wf-orgless", "wf-missing"})
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, d := range got {
			ids[d.ID] = true
		}
		sameValue(t, "org A's drafts", ids, map[string]bool{"wf-a": true, "wf-orgless": true})
	})

	t.Run("activations with their latest firing, org-scoped", func(t *testing.T) {
		trg := func(id, workflow string, org string, enabled bool) {
			t.Helper()
			tr := newStoreTrigger(id, id, base)
			tr.Workflow, tr.Enabled, tr.OrgID = workflow, enabled, &org
			if err := store.InsertTrigger(ctx, env.ORM, tr); err != nil {
				t.Fatalf("InsertTrigger(%s): %v", id, err)
			}
		}
		trg("trg-a1", "prospects", orgA, true)
		trg("trg-a2", "project://Prospects", orgA, false)
		trg("trg-b", "prospects", orgB, true)
		for i, at := range []time.Time{base, base.Add(time.Minute)} {
			ev := newStoreTriggerEvent("ev-a1-"+string(rune('0'+i)), "trg-a1", core.TriggerEventLaunched, at)
			chat := "chat-gtm-" + string(rune('0'+i))
			if err := rowreads.Of(env.Repo).CreateChat(ctx, &db.Chat{ID: chat, Title: "run", ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
				CreatedAt: at, UpdatedAt: at, LastActive: at}); err != nil {
				t.Fatalf("CreateChat: %v", err)
			}
			ev.ChatID = &chat
			if _, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, ev); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := store.ListWorkflowActivationFirings(ctx, env.ORM, orgA, []string{storetest.SeedUserID})
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]store.WorkflowActivationFiring{}
		for _, r := range rows {
			byID[r.TriggerID] = r
		}
		if _, ok := byID["trg-b"]; ok || len(byID) != 2 {
			t.Fatalf("rows = %+v; want trg-a1 and trg-a2 only", rows)
		}
		a1 := byID["trg-a1"]
		if a1.FiredAt == nil || !a1.FiredAt.Equal(base.Add(time.Minute)) || a1.ChatID == nil || *a1.ChatID != "chat-gtm-1" || !a1.Enabled {
			t.Fatalf("trg-a1 = %+v; want the latest firing", a1)
		}
		if a2 := byID["trg-a2"]; a2.FiredAt != nil || a2.Enabled {
			t.Fatalf("trg-a2 = %+v; want never fired, paused", a2)
		}
	})
}
