// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedFiring records a firing of trigger that launched chat, or, with no chat,
// one still waiting.
func seedFiring(t *testing.T, env *storetest.Env, id, trigger, chat string) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES ($1, $2, 'owner', 'schedule', $1, $3, CASE WHEN $4 = '' THEN 'pending' ELSE 'launched' END, NULLIF($4, ''), '{"note":"kept"}')`,
		id, trigger, projectDeleteWriterNow, chat)
}

func seedTrigger(t *testing.T, env *storetest.Env, id, project string) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow)
		VALUES ($1, 'owner', $2, $1, 'schedule', 'agent')`, id, project)
}

func countRows(t *testing.T, env *storetest.Env, query, arg string) int {
	t.Helper()
	var n int
	if err := env.SQL.QueryRowContext(context.Background(), query, arg).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// Deleting the project of the automation that started a chat keeps the launch
// event of a chat that has since moved to another project. The event goes when
// that project, and the chat with it, is deleted.
func TestDeleteUserProjectKeepsTheLaunchEventOfAMovedChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "old", "moved")
	seedProjectWithChat(t, env, "new", "other")
	seedTrigger(t, env, "old-trigger", "old")
	seedFiring(t, env, "moved-launch", "old-trigger", "moved")
	seedFiring(t, env, "waiting", "old-trigger", "")
	execOrFatal(t, env, `UPDATE chats SET project_id = 'new' WHERE id = 'moved'`)

	if err := store.DeleteUserProject(ctx, env.ORM, "old", "owner"); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}

	if n := countRows(t, env, `SELECT count(*) FROM projects WHERE id = $1`, "old"); n != 0 {
		t.Fatalf("the old project survived")
	}
	if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1`, "waiting"); n != 0 {
		t.Errorf("a firing with no chat survived its project")
	}
	event, err := store.GetTriggerEventByChatID(ctx, env.ORM, "moved")
	if err != nil {
		t.Fatalf("the moved chat lost its launch event: %v", err)
	}
	if event.TriggerID != nil {
		t.Errorf("trigger id = %q, want none: the trigger went with its project", *event.TriggerID)
	}
	if event.Payload["note"] != "kept" {
		t.Errorf("payload = %v, want it unchanged", event.Payload)
	}

	if err := store.DeleteUserProject(ctx, env.ORM, "new", "owner"); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}
	if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1`, "moved-launch"); n != 0 {
		t.Errorf("the launch event outlived its chat")
	}
}

// A moved chat deleted on its own takes its launch event with it, unless a
// capacity slot or an unfinished GitHub check still reads the event, which then
// stays, emptied.
func TestRemoveChatOfAMovedChatWhoseProjectWasDeleted(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "new", "other")
	seedProjectWithChat(t, env, "old", "plain")
	seedStoreTrigger(t, env, "old-trigger", "old")
	for _, chat := range []string{"held", "checked"} {
		execOrFatal(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
			VALUES ($1, $1, 'old', 'owner', $2, $2, $2)`, chat, projectDeleteWriterNow)
	}
	seeds := []launchEventSeed{
		{id: "plain-launch", chat: "plain"},
		{id: "held-launch", chat: "held", slot: true},
		{id: "checked-launch", chat: "checked", check: "open"},
	}
	for _, seed := range seeds {
		seed.kind, seed.trigger = core.TriggerEventKindWebhook, "old-trigger"
		seedLaunchEvent(t, env, seed)
	}
	execOrFatal(t, env, `UPDATE chats SET project_id = 'new' WHERE project_id = 'old'`)
	if err := store.DeleteUserProject(ctx, env.ORM, "old", "owner"); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}

	for _, seed := range seeds {
		removeChat(t, env, seed.chat)
	}

	if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1`, "plain-launch"); n != 0 {
		t.Errorf("the launch event outlived its chat")
	}
	for _, id := range []string{"held-launch", "checked-launch"} {
		if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1 AND payload = '{}' AND sender IS NULL`, id); n != 1 {
			t.Errorf("%s: emptied events = %d, want 1", id, n)
		}
	}
	if n := countRows(t, env, `SELECT count(*) FROM workflow_check_runs WHERE trigger_event_id = $1`, "checked-launch"); n != 1 {
		t.Errorf("unfinished checks = %d, want 1", n)
	}
}

// launchEvent is how many launch events chat has with their payload.
func launchEvent(t *testing.T, env *storetest.Env, chat string) int {
	t.Helper()
	return countRows(t, env, `SELECT count(*) FROM trigger_events WHERE chat_id = $1 AND payload->>'note' = 'kept'`, chat)
}

// seedAutomatedProject is a project with a chat its automation launched and a
// firing still waiting.
func seedAutomatedProject(t *testing.T, env *storetest.Env, project string) (chat string) {
	t.Helper()
	chat = project + "-chat"
	seedProjectWithChat(t, env, project, chat)
	seedTrigger(t, env, project+"-trigger", project)
	seedFiring(t, env, project+"-launch", project+"-trigger", chat)
	seedFiring(t, env, project+"-waiting", project+"-trigger", "")
	return chat
}

// atFirstChatBatch runs f once, when the delete of project is about to delete
// its first batch of chats.
func atFirstChatBatch(project string, f func()) (restore func()) {
	ran := false
	return store.SetProjectDeleteAfterThin(func(_ context.Context, id string) {
		if id != project || ran {
			return
		}
		ran = true
		f()
	})
}

// A chat the delete has not reached yet still has its launch event.
//
// Not parallel: it installs DeleteUserProject's package-wide hook.
func TestDeleteUserProjectLeavesAChatItsLaunchEventUntilTheChatGoes(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	chat := seedAutomatedProject(t, env, "reached")

	events := -1
	defer atFirstChatBatch("reached", func() { events = launchEvent(t, env, chat) })()
	if err := store.DeleteUserProject(ctx, env.ORM, "reached", "owner"); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}

	if events != 1 {
		t.Errorf("launch events of the chat before its batch = %d, want 1", events)
	}
	if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1`, "reached-launch"); n != 0 {
		t.Errorf("the launch event outlived its chat")
	}
}

// A firing that waits can still start a chat, so it goes before the chats do.
//
// Not parallel: it installs DeleteUserProject's package-wide hook.
func TestDeleteUserProjectRemovesWaitingFiringsBeforeItsChats(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	seedAutomatedProject(t, env, "waiting")

	waiting := -1
	defer atFirstChatBatch("waiting", func() {
		waiting = countRows(t, env, `SELECT count(*) FROM trigger_events WHERE id = $1`, "waiting-waiting")
	})()
	if err := store.DeleteUserProject(ctx, env.ORM, "waiting", "owner"); err != nil {
		t.Errorf("DeleteUserProject: %v", err)
	}

	if waiting != 0 {
		t.Errorf("waiting firings at the first chat batch = %d, want 0", waiting)
	}
}

// A delete that stops partway leaves each chat it did not delete with its
// launch event, and deleting again finishes.
//
// Not parallel: it installs DeleteUserProject's package-wide hook.
func TestDeleteUserProjectThatStopsPartwayKeepsTheLaunchEvent(t *testing.T) {
	env := storetest.New(t)
	chat := seedAutomatedProject(t, env, "stopped")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer atFirstChatBatch("stopped", cancel)()
	if err := store.DeleteUserProject(ctx, env.ORM, "stopped", "owner"); err == nil {
		t.Fatal("DeleteUserProject finished, want it stopped at the chat batch")
	}

	if n := countRows(t, env, `SELECT count(*) FROM chats WHERE id = $1`, chat); n != 1 {
		t.Fatalf("chats left = %d, want 1", n)
	}
	if n := launchEvent(t, env, chat); n != 1 {
		t.Errorf("launch events of the chat that stayed = %d, want 1", n)
	}

	if err := store.DeleteUserProject(context.Background(), env.ORM, "stopped", "owner"); err != nil {
		t.Fatalf("DeleteUserProject again: %v", err)
	}
	if n := countRows(t, env, `SELECT count(*) FROM trigger_events WHERE trigger_id IS NULL OR trigger_id = $1`, "stopped-trigger"); n != 0 {
		t.Errorf("trigger events left = %d, want 0", n)
	}
}

// A firing that arrives after the batch loops with a chat of the project being
// deleted goes with that chat.
//
// Not parallel: it installs DeleteUserProject's package-wide hook.
func TestDeleteUserProjectRemovesALateLaunchOfItsOwnChat(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "launching", "early")
	seedTrigger(t, env, "launching-trigger", "launching")
	late := false
	defer store.SetProjectDeleteBeforeFinal(func(_ context.Context, id string) {
		if id != "launching" || late {
			return
		}
		late = true
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
			VALUES ('late', 'late', 'launching', 'owner', $1, $1, $1)`, projectDeleteWriterNow); err != nil {
			t.Errorf("insert the late chat: %v", err)
		}
		seedFiring(t, env, "late-launch", "launching-trigger", "late")
	})()

	if err := store.DeleteUserProject(ctx, env.ORM, "launching", "owner"); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}

	var left sql.NullString
	if err := env.SQL.QueryRowContext(ctx, `SELECT string_agg(id, ',') FROM trigger_events`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if !late || left.Valid {
		t.Errorf("late = %v, events left = %q, want none", late, left.String)
	}
}
