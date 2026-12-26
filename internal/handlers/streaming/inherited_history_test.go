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
	now := time.Now().UTC()
	svcThreads := threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
	chat := func(forkFrom *string) string {
		id := uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: id, UserID: "test-user", Title: "chat", ProjectID: "test-project",
			State: db.ChatStateIdle, WorkflowID: &id, CreatedAt: now, UpdatedAt: now, LastActive: now}))
		_, _, _, err := svcThreads.CreateWorkflowWithThread(ctx, threads.CreateWorkflowWithThreadOpts{ThreadID: id, ChatID: id, ForkFromMessage: forkFrom,
			Workflow: &db.Workflow{ID: id, ChatID: id, WorkflowName: "builtin://agent", Thread: id, Status: db.Pending(), CreatedAt: now}})
		require.NoError(t, err)
		return id
	}
	source := chat(nil)
	said, err := messagewrite.Over(repo).SaveMessageToThread(ctx, source, source, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "inherited", nil, nil, nil)
	require.NoError(t, err)
	branch := chat(&said.ID)

	svc := NewTestStreaming(t, WithStreamingDeps(spawnSiblingsDeps(t, repo)))
	snapshot, _, err := svc.buildChatSnapshotByID(ctx, branch)
	require.NoError(t, err)
	require.Contains(t, snapshot.String(), "inherited")

	_, err = repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, source)
	require.NoError(t, err)
	_, _, err = svc.buildChatSnapshotByID(ctx, branch)
	require.True(t, svcerr.IsPermissionDenied(err), "%v", err)
}
