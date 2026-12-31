package streaming

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/threads"
)

// The snapshot of a branch holds what it inherits while both chats have one
// owner, and is an error otherwise: never an empty transcript.
func TestChatSnapshot_InheritedHistoryIsWithinOneOwner(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	source := inheritedHistoryChat(t, ctx, repo, nil)
	said, err := messagewrite.Over(repo).SaveMessageToThread(ctx, source, source, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "inherited", nil, nil, nil)
	require.NoError(t, err)
	branch := inheritedHistoryChat(t, ctx, repo, &said.ID)

	svc := NewTestStreaming(t, WithStreamingDeps(spawnSiblingsDeps(t, repo)))
	snapshot, _, err := svc.buildChatSnapshotByID(ctx, branch)
	require.NoError(t, err)
	require.Contains(t, snapshot.String(), "inherited")

	_, err = repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, source)
	require.NoError(t, err)
	_, _, err = svc.buildChatSnapshotByID(ctx, branch)
	require.True(t, svcerr.IsPermissionDenied(err), "%v", err)
}

// The snapshot of a branch whose source chat was deleted holds the branch's own
// messages and offers no older ones.
func TestChatSnapshot_OfABranchWhoseSourceChatWasDeleted(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	source := inheritedHistoryChat(t, ctx, repo, nil)
	said, err := messagewrite.Over(repo).SaveMessageToThread(ctx, source, source, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "inherited", nil, nil, nil)
	require.NoError(t, err)
	branch := inheritedHistoryChat(t, ctx, repo, &said.ID)
	own, err := messagewrite.Over(repo).SaveMessageToThread(ctx, branch, branch, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "own", nil, nil, nil)
	require.NoError(t, err)
	require.NoError(t, rowreads.Of(repo).DeleteChat(ctx, source))

	snapshot, _, err := NewTestStreaming(t, WithStreamingDeps(spawnSiblingsDeps(t, repo))).buildChatSnapshotByID(ctx, branch)
	require.NoError(t, err)
	require.Len(t, snapshot.Messages, 1)
	require.Equal(t, own.ID, snapshot.Messages[0].Id)
	require.False(t, snapshot.HasMore)
}

// inheritedHistoryChat is a chat with its root thread, branched at forkFrom
// when that is set.
func inheritedHistoryChat(t *testing.T, ctx context.Context, repo *db.TestDB, forkFrom *string) string {
	t.Helper()
	now := time.Now().UTC()
	id := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: id, UserID: "test-user", Title: "chat", ProjectID: "test-project",
		State: db.ChatStateIdle, WorkflowID: &id, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, _, _, err := threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil}).
		CreateWorkflowWithThread(ctx, threads.CreateWorkflowWithThreadOpts{ThreadID: id, ChatID: id, ForkFromMessage: forkFrom,
			Workflow: &db.Workflow{ID: id, ChatID: id, WorkflowName: "builtin://agent", Thread: id, Status: db.Pending(), CreatedAt: now}})
	require.NoError(t, err)
	return id
}
