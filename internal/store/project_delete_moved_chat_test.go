// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"testing"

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
