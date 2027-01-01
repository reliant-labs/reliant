// Copyright (c) 2026 Reliant Labs

package viewertest

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// SeedStartedRun writes what start_run in the shared chat leaves behind, at
// SeededAt: a run of the owner's in the same project and org, in a chat of its
// own that nobody shared, and the launch event naming the shared chat as its
// parent. It returns the run's id, which is its chat's, its thread's and its
// workflow's.
func (f *Fixture) SeedStartedRun(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	id, org, workflow := "started-run-"+f.ChatID, OrgID, "builtin://agent"
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("viewertest: started run: %s: %v", what, err)
		}
	}
	must("chat", rowreads.Of(f.Repo).CreateChat(ctx, &db.Chat{
		ID: id, UserID: f.OwnerID, OrgID: &org, ProjectID: f.ProjectID, Title: "Started run",
		WorkflowName: &workflow, WorkflowID: &id, State: db.ChatStateIdle,
		CreatedAt: SeededAt, UpdatedAt: SeededAt, LastActive: SeededAt,
	}))
	_, err := rowreads.Of(f.Repo).CreateThread(ctx, &db.Thread{ID: id, ChatID: id, CreatedAt: SeededAt})
	must("thread", err)
	must("workflow", rowreads.WorkflowsOf(f.Repo).CreateWorkflow(ctx, &db.Workflow{
		ID: id, ChatID: id, WorkflowName: workflow, Thread: id, Status: db.Active(), CreatedAt: SeededAt,
	}))
	_, err = rowreads.Of(f.Repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: "event-" + id, UserID: f.OwnerID, Kind: core.TriggerEventKindAgentStartRun, DedupeKey: id,
		OccurredAt: SeededAt, CreatedAt: SeededAt, Payload: map[string]any{"parent_chat_id": f.ChatID},
		Outcome: core.TriggerEventLaunched, ChatID: &id,
	})
	must("launch event", err)
	return id
}

// GrantOnSharedChat gives the viewer a grant at role on the shared chat.
func (f *Fixture) GrantOnSharedChat(t *testing.T, role core.ChatMemberRole) {
	t.Helper()
	if err := store.UpsertChatMember(context.Background(), f.Repo.ORM(), &store.ChatMember{
		ChatID: f.ChatID, UserID: f.ViewerID, Role: string(role), GrantedBy: f.OwnerID,
	}); err != nil {
		t.Fatalf("viewertest: grant: %v", err)
	}
}
