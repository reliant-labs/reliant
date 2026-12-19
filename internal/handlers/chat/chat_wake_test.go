// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// wakeRecordingRouter is a daemon router that can also wake, recording each
// EnsureAwake with the JWT the user held at that moment.
type wakeRecordingRouter struct {
	*toolexectest.Recorder
	mu        sync.Mutex
	selectors []*toolexec.DaemonSelector
	jwts      []string
	userIDs   []string
	err       error
}

func (r *wakeRecordingRouter) EnsureAwake(_ context.Context, userID string, selector *toolexec.DaemonSelector) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	jwt, _ := auth.GetUserJWT(userID)
	r.selectors = append(r.selectors, selector)
	r.jwts = append(r.jwts, jwt)
	r.userIDs = append(r.userIDs, userID)
	return "daemon-pinned", r.err
}

func newAttendedSendFixture(t *testing.T, wakeErr error) (*Service, *wakeRecordingRouter, context.Context, string) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	pinned := "daemon-pinned"
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, repo.ORM(), fx.chatID, &pinned))

	auth.SetUserJWT("test-user", "user-jwt")
	t.Cleanup(func() { auth.SetUserJWT("test-user", "") })

	temporal := &wakeTestTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{
		exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}}
	router := &wakeRecordingRouter{Recorder: &toolexectest.Recorder{}, err: wakeErr}
	svc := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Router: router,
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}
	return svc, router, ctx, fx.chatID
}

func TestSendMessageWakesTheChatsPinnedDaemonOnceWithTheUsersJWT(t *testing.T) {
	svc, router, ctx, chatID := newAttendedSendFixture(t, nil)

	_, err := svc.SendMessage(ctx, sendMessageRequest(t, chatID, "are you there"))
	require.NoError(t, err)

	require.Len(t, router.selectors, 1, "exactly one wake per attended send")
	require.NotNil(t, router.selectors[0])
	assert.Equal(t, "daemon-pinned", router.selectors[0].ID)
	assert.Equal(t, "user-jwt", router.jwts[0])
	assert.Equal(t, "test-user", router.userIDs[0])
}

func TestSendMessageStillAcceptsTheMessageWhenTheWakeFails(t *testing.T) {
	svc, router, ctx, chatID := newAttendedSendFixture(t, errors.New("control plane down"))

	_, err := svc.SendMessage(ctx, sendMessageRequest(t, chatID, "are you there"))
	require.NoError(t, err, "a failed wake must not fail the send")
	assert.Len(t, router.selectors, 1)
}
