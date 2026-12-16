// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func seedAttachableProject(t *testing.T, env *storetest.Env, id string) {
	t.Helper()
	if err := store.InsertProject(context.Background(), env.ORM, &core.Project{
		ID: id, UserID: storetest.SeedUserID, Name: id, Path: "/srv/" + id,
		CreatedAt: l2Base, UpdatedAt: l2Base, LastActive: l2Base,
	}); err != nil {
		t.Fatalf("InsertProject(%s): %v", id, err)
	}
}

func attachedIDs(t *testing.T, env *storetest.Env, chatID string) []string {
	t.Helper()
	rows, err := store.ListChatProjectsForChat(context.Background(), env.ORM, chatID)
	if err != nil {
		t.Fatalf("ListChatProjectsForChat: %v", err)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ProjectID)
	}
	return ids
}

func TestChatProjectsAttachListDetach(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-a")
	seedAttachableProject(t, env, "p-forge")
	seedAttachableProject(t, env, "p-cp")

	if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-a", ProjectID: "p-forge"}); err != nil {
		t.Fatalf("attach p-forge: %v", err)
	}
	if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-a", ProjectID: "p-cp"}); err != nil {
		t.Fatalf("attach p-cp: %v", err)
	}
	// A repeat changes nothing, and is not an error.
	if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-a", ProjectID: "p-forge"}); err != nil {
		t.Fatalf("re-attach p-forge: %v", err)
	}
	if got, want := attachedIDs(t, env, "chat-a"), []string{"p-forge", "p-cp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attached = %v, want %v (oldest first)", got, want)
	}

	if err := store.DeleteChatProject(ctx, env.ORM, "chat-a", "p-forge"); err != nil {
		t.Fatalf("detach: %v", err)
	}
	// Detaching what is not attached is not an error.
	if err := store.DeleteChatProject(ctx, env.ORM, "chat-a", "p-forge"); err != nil {
		t.Fatalf("detach again: %v", err)
	}
	if got, want := attachedIDs(t, env, "chat-a"), []string{"p-cp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attached after detach = %v, want %v", got, want)
	}

	// Deleting the attached project drops the attachment with it.
	if _, err := env.SQL.ExecContext(ctx, `DELETE FROM projects WHERE id = 'p-cp'`); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	if got := attachedIDs(t, env, "chat-a"); len(got) != 0 {
		t.Fatalf("attached after the project was deleted = %v, want none", got)
	}
}

func TestChatProjectsCap(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-cap")
	for i := 0; i <= core.MaxChatProjects; i++ {
		id := fmt.Sprintf("p-%02d", i)
		seedAttachableProject(t, env, id)
		err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-cap", ProjectID: id})
		switch {
		case i < core.MaxChatProjects && err != nil:
			t.Fatalf("attach %s: %v", id, err)
		case i == core.MaxChatProjects && !errors.Is(err, core.ErrTooManyChatProjects):
			t.Fatalf("attach past the cap = %v, want ErrTooManyChatProjects", err)
		}
	}
	// One already attached is still a no-op at the cap.
	if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-cap", ProjectID: "p-00"}); err != nil {
		t.Fatalf("re-attach at the cap: %v", err)
	}
	if got := attachedIDs(t, env, "chat-cap"); len(got) != core.MaxChatProjects {
		t.Fatalf("attached = %d, want %d", len(got), core.MaxChatProjects)
	}
}

func TestCopyChatProjectsKeepsMachines(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-src")
	seedChat(t, env, "chat-branch")
	seedAttachableProject(t, env, "p-forge")
	seedAttachableProject(t, env, "p-cp")
	mustExec(t, env, `INSERT INTO daemons (id, user_id, name) VALUES ('d-1', $1, 'box')`, storetest.SeedUserID)
	daemon := "d-1"
	for _, p := range []string{"p-forge", "p-cp"} {
		if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-src", ProjectID: p, DaemonID: &daemon}); err != nil {
			t.Fatalf("attach %s: %v", p, err)
		}
	}
	if err := store.CopyChatProjects(ctx, env.ORM, "chat-src", "chat-branch"); err != nil {
		t.Fatalf("CopyChatProjects: %v", err)
	}
	rows, err := store.ListChatProjectsForChat(ctx, env.ORM, "chat-branch")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("branch attachments = %d, want 2", len(rows))
	}
	for _, r := range rows {
		if r.DaemonID == nil || *r.DaemonID != daemon {
			t.Fatalf("branch attachment %s machine = %v, want %s", r.ProjectID, r.DaemonID, daemon)
		}
	}

	// Deleting the machine keeps the attachment and forgets the machine.
	if _, err := env.SQL.ExecContext(ctx, `DELETE FROM daemons WHERE id = 'd-1'`); err != nil {
		t.Fatalf("delete daemon: %v", err)
	}
	rows, err = store.ListChatProjectsForChat(ctx, env.ORM, "chat-src")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 2 || rows[0].DaemonID != nil {
		t.Fatalf("after the machine was deleted = %+v, want both attachments with no machine", rows)
	}
}

func seedBranchWorktree(t *testing.T, env *storetest.Env, id, projectID string) {
	t.Helper()
	mustExec(t, env, `INSERT INTO worktrees (id, name, path, branch, base_branch, project_id, created_at, updated_at, last_active)
VALUES ($1, $1, '/wt/' || $1, 'feat/' || $1, 'main', $2, NOW(), NOW(), NOW())`, id, projectID)
}

// A chat's branch workspace of a project is bound once: the first bind wins
// and a later one learns it, unless it replaces the stale (archived) one it
// found. The primary's binding is the chat's own worktree.
func TestListChatsForWorktreeScopesBothBindingsToUser(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedAttachableProject(t, env, "p-api")
	seedBranchWorktree(t, env, "wt-attached", "p-api")
	seedBranchWorktree(t, env, "wt-primary", storetest.SeedProjectID)
	for _, owner := range []string{storetest.SeedUserID, "other-user"} {
		for _, binding := range []string{"primary", "attached"} {
			id := owner + "-" + binding
			seedChat(t, env, id)
			mustExec(t, env, `UPDATE chats SET user_id = $1 WHERE id = $2`, owner, id)
			if binding == "primary" {
				mustExec(t, env, `UPDATE chats SET worktree_id = 'wt-primary' WHERE id = $1`, id)
			} else {
				mustExec(t, env, `INSERT INTO chat_projects (chat_id, project_id, worktree_id) VALUES ($1, 'p-api', 'wt-attached')`, id)
			}
		}
	}
	for _, owner := range []string{storetest.SeedUserID, "other-user", "foreign-user"} {
		for _, binding := range []string{"primary", "attached"} {
			chats, err := store.ListChatsForWorktree(ctx, env.ORM, owner, "wt-"+binding, 10)
			if err != nil {
				t.Fatal(err)
			}
			if owner == "foreign-user" {
				if len(chats) != 0 {
					t.Fatalf("foreign lookup returned %+v", chats)
				}
			} else if len(chats) != 1 || chats[0].ChatID != owner+"-"+binding {
				t.Fatalf("%s/%s returned %+v", owner, binding, chats)
			}
		}
	}
}

func TestBindChatBranch(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-b")
	seedAttachableProject(t, env, "p-api")
	if err := store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: "chat-b", ProjectID: "p-api"}); err != nil {
		t.Fatalf("attach: %v", err)
	}
	for _, id := range []string{"wt-a", "wt-b", "wt-c"} {
		seedBranchWorktree(t, env, id, "p-api")
	}
	seedBranchWorktree(t, env, "wt-primary", storetest.SeedProjectID)

	bind := func(projectID, worktreeID, stale string) string {
		t.Helper()
		got, err := store.BindChatBranch(ctx, env.ORM, "chat-b", projectID, worktreeID, stale)
		if err != nil {
			t.Fatalf("BindChatBranch(%s, %s): %v", projectID, worktreeID, err)
		}
		return got
	}
	if got := bind("p-api", "wt-a", ""); got != "wt-a" {
		t.Fatalf("first bind = %q, want wt-a", got)
	}
	if got := bind("p-api", "wt-b", ""); got != "wt-a" {
		t.Fatalf("second bind = %q, want the first one kept", got)
	}
	rows, err := store.ListChatProjectsForChat(ctx, env.ORM, "chat-b")
	if err != nil || len(rows) != 1 || rows[0].WorktreeID == nil || *rows[0].WorktreeID != "wt-a" {
		t.Fatalf("attached = %+v (%v), want wt-a bound", rows, err)
	}
	live, err := store.GetLiveChatIDForWorktree(ctx, env.ORM, "wt-a")
	if err != nil || live != "chat-b" {
		t.Fatalf("GetLiveChatIDForWorktree(wt-a) = %q, %v; want the chat bound to it", live, err)
	}
	chats, err := store.ListChatsForWorktree(ctx, env.ORM, storetest.SeedUserID, "wt-a", 10)
	if err != nil || len(chats) != 1 || chats[0].ChatID != "chat-b" {
		t.Fatalf("ListChatsForWorktree(wt-a) = %+v, %v", chats, err)
	}

	mustExec(t, env, `UPDATE worktrees SET deleted_at = NOW() WHERE id = 'wt-a'`)
	if got := bind("p-api", "wt-c", "wt-a"); got != "wt-c" {
		t.Fatalf("bind over the archived one = %q, want wt-c", got)
	}

	if got := bind(storetest.SeedProjectID, "wt-primary", ""); got != "wt-primary" {
		t.Fatalf("primary bind = %q", got)
	}
	var worktreeID string
	if err := env.SQL.QueryRowContext(ctx, `SELECT worktree_id FROM chats WHERE id = 'chat-b'`).Scan(&worktreeID); err != nil || worktreeID != "wt-primary" {
		t.Fatalf("chats.worktree_id = %q, %v; want wt-primary", worktreeID, err)
	}

	seedAttachableProject(t, env, "p-other")
	if _, err := store.BindChatBranch(ctx, env.ORM, "chat-b", "p-other", "wt-b", ""); !errors.Is(err, core.ErrChatProjectNotFound) {
		t.Fatalf("bind for a project not in the chat = %v, want ErrChatProjectNotFound", err)
	}
}
