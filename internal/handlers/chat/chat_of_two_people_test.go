// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A chat of one person's in a project of another's has no machine there
// (authz.ChatMayUseMachine).

func otherOwnsProjectOf(t *testing.T, client orm.Context, chatID string) {
	t.Helper()
	_, err := client.Bun().NewRaw(`UPDATE projects SET user_id = 'u-other' WHERE id = (SELECT project_id FROM chats WHERE id = ?)`, chatID).Exec(context.Background())
	require.NoError(t, err)
}

// Its message is accepted, and no machine is woken for it. The run it starts
// says why it has none.
func TestSendMessage_ChatOfTwoPeopleWakesNoMachine(t *testing.T) {
	svc, router, ctx, chatID := newAttendedSendFixture(t, nil)
	otherOwnsProjectOf(t, ormOf(svc.deps.Repo), chatID)

	_, err := svc.SendMessage(ctx, sendMessageRequest(t, chatID, "are you there"))

	require.NoError(t, err)
	assert.Empty(t, router.selectors)
}

// A branch would be one more chat with no machine there.
func TestBranchChat_ChatOfTwoPeople(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := setupBranchProject(t, repo, ctx)
	sourceChatID, msgID := setupBranchAtomicitySource(t, repo, ctx, projectID)
	otherOwnsProjectOf(t, repo.ORM(), sourceChatID)
	service := newBranchTestService(repo, catalogpintest.Repo(t, repo))

	_, err := service.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{MessageId: msgID}))

	require.ErrorContains(t, err, "this chat's owner doesn't own its project")
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
}
