// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// A deleted end user's files stay theirs. Their chats that exist take them by
// id as before: the one that made the file, another one, and a branch made
// afterwards. No other chat does, not even one of a new end user the app gives
// the same external id.
func TestADeletedEndUsersFilesStayWithTheirChats(t *testing.T) {
	e := newStartDaemonEnv(t)
	endUsers := store.NewEngineEndUserExtStore(e.repo.ORM())
	insert := func(id string) {
		t.Helper()
		created, err := endUsers.InsertEngineEndUserIfAbsent(e.ctx, &core.EndUser{ID: id, OrgID: "org-1", ExternalID: "cust-1"})
		require.NoError(t, err)
		require.True(t, created)
	}
	owner := e.ctx
	startFor := func(endUser string) *db.Chat {
		t.Helper()
		e.ctx = owner
		if endUser != "" {
			e.ctx = runstart.WithEndUser(owner, endUser)
		}
		defer func() { e.ctx = owner }()
		return e.startNoMachine(t)
	}
	repo := rowreads.WithRepo(e.repo)
	save := func(chat *db.Chat) string {
		t.Helper()
		id, err := chatattach.ForChat(repo, chat.ID).Save(context.Background(),
			httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("notes")})
		require.NoError(t, err)
		return id
	}
	takes := func(chat *db.Chat, id string) bool {
		t.Helper()
		file, err := chatattach.ForChat(repo, chat.ID).Open(context.Background(), id, 1<<20)
		if err != nil {
			require.ErrorIs(t, err, httpaction.ErrAttachmentNotFound)
			return false
		}
		return string(file.Content) == "notes"
	}

	insert("eu-1")
	made, second, app := startFor("eu-1"), startFor("eu-1"), startFor("")
	file := save(made)
	require.True(t, takes(second, file))

	deleted, err := endUsers.DeleteEngineEndUserInOrg(e.ctx, "org-1", "eu-1")
	require.NoError(t, err)
	require.True(t, deleted)

	branched, err := e.branch(t, second.ID, nil)
	require.NoError(t, err)
	branch, err := store.GetChat(e.ctx, e.repo.ORM(), branched.Msg.GetChat().GetId())
	require.NoError(t, err)

	for name, chat := range map[string]*db.Chat{"the chat that made it": made, "another of theirs": second, "a branch made after": branch} {
		require.True(t, takes(chat, file), name)
	}

	insert("eu-2")
	other := startFor("eu-2")
	require.False(t, takes(other, file), "a new end user with the same external id")
	require.False(t, takes(app, file), "a chat with no end user")

	// A file stored after the deletion is still marked, in each of their chats:
	// a branch has no engine_runs row, and none of these chats has one here.
	for name, chat := range map[string]*db.Chat{"the chat": made, "the branch": branch} {
		var marks []string
		require.NoError(t, e.repo.ORM().Bun().NewRaw(`SELECT COALESCE(end_user_id, '') FROM attachments WHERE id = ?`, save(chat)).
			Scan(e.ctx, &marks), name)
		require.Equal(t, []string{"eu-1"}, marks, name)
	}
}
