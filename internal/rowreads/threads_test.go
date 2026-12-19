// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// The thread rows the facade gave up: created, read by id and by chat, moved
// to a workflow, and the chat's per-thread activity, through the wrapped
// repository every store role is handed.
func TestWithRepoServesTheThreadRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, Of(repo).CreateChat(ctx, &db.Chat{
		ID: "c1", Title: "t", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	rows := WithRepo(repo)

	root, err := rows.CreateThread(ctx, &db.Thread{ID: "c1", ChatID: "c1", CreatedAt: now})
	require.NoError(t, err)
	require.Equal(t, "c1", root.ID)
	_, err = rows.CreateThread(ctx, &db.Thread{ID: "t2", ChatID: "c1", ParentThreadID: &root.ID, CreatedAt: now.Add(time.Second)})
	require.NoError(t, err)

	gotRoot, err := rows.GetRootThread(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, "c1", gotRoot.ID)

	child, parentChat, err := rows.GetThreadWithParent(ctx, "t2")
	require.NoError(t, err)
	require.Equal(t, "t2", child.ID)
	require.NotNil(t, parentChat)
	require.Equal(t, "c1", *parentChat)

	all, err := rows.ListThreadsByConversation(ctx, "c1")
	require.NoError(t, err)
	require.Len(t, all, 2)

	moved, err := rows.UpdateThreadWorkflow(ctx, "t2", "wf-1")
	require.NoError(t, err)
	require.NotNil(t, moved.WorkflowID)
	require.Equal(t, "wf-1", *moved.WorkflowID)

	activity, err := rows.LastThreadActivityByChat(ctx, "c1")
	require.NoError(t, err)
	require.Empty(t, activity, "no thread has a message yet")
}

// An empty id is refused before any query, as the facade's thread rows did,
// and a handle with no database fails every call.
func TestThreadRowsRefuseAnEmptyIDAndNoDatabase(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, err := r.CreateThread(ctx, nil)
	require.EqualError(t, err, "thread cannot be nil")
	_, err = r.CreateThread(ctx, &db.Thread{ChatID: "c"})
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = r.CreateThread(ctx, &db.Thread{ID: "t"})
	require.EqualError(t, err, "chat ID cannot be empty")
	_, err = r.GetRootThread(ctx, "")
	require.EqualError(t, err, "chat ID cannot be empty")
	_, _, err = r.GetThreadWithParent(ctx, "")
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = r.ListThreadsByConversation(ctx, "")
	require.EqualError(t, err, "chat ID cannot be empty")
	_, err = r.UpdateThreadWorkflow(ctx, "", "wf")
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = r.LastThreadActivityByChat(ctx, "")
	require.EqualError(t, err, "chat ID cannot be empty")

	_, err = Reads{}.CreateThread(ctx, &db.Thread{ID: "t", ChatID: "c"})
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.LastThreadActivityByChat(ctx, "c")
	require.ErrorIs(t, err, ErrNoDatabase)
}
