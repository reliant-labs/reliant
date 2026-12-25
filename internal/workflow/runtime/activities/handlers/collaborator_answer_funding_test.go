// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/orgfunding"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A chat member who answers the owner's run's blocking question with a bare
// Continue saves no message, yet resumes the run (control-plane
// docs/design/chat-collaboration.md §5.3 rule 2). Their answer is the run's
// latest human turn, read from the question's answered_by, so the run is in
// their span: with the org unable to serve the model and the owner's
// personal fallback configured (use_personal, and a live personal lease),
// the call waits for the org and builds no personal driver. The control: the
// same chat before the answer, its owner's message the latest turn, spends
// the owner's own account.
func TestCollaboratorSpan_AMembersBareContinueUsesNoPersonalAccount(t *testing.T) {
	testkit.Slow(t, "reads a member's answer from pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Now().UTC()
	org := fundOrg

	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "shared", ProjectID: "test-project", UserID: "u1", OrgID: &org,
		LaunchKind: string(core.TriggerEventKindChatStart), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, Origin: db.ThreadOriginMain, Status: db.ThreadStatusRunning, CreatedAt: now})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: uuid.NewString(), ThreadID: chatID, CreatedAt: now})
	require.NoError(t, err)
	owner := db.WithMessageAuthor(ctx, db.MessageAuthor{Name: "Alex"})
	_, err = messagewrite.Over(repo).SaveMessageToThread(owner, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "go ahead", nil, nil, nil)
	require.NoError(t, err)
	questionID := uuid.NewString()
	require.NoError(t, questions.NewFromRepo(repo).CreateQuestion(ctx, &db.Question{
		ID: questionID, ChatID: chatID, WorkflowID: chatID, ThreadID: chatID, StepID: "ask",
		Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
	}))

	reads := rowreads.WithRepo(repo)
	chat, err := reads.GetChat(ctx, chatID)
	require.NoError(t, err)

	// funding resolves a call of the chat's root thread in the span who
	// reports, with the org unable to serve and the owner's personal
	// fallback configured.
	funding := func(t *testing.T, who attendance) (*resolvedLLMCall, *fundingEnv, error) {
		t.Helper()
		withAvailableDrivers(t, tiered(myCodex("my-codex")))
		env := newFundingEnv(t, orgfunding.OnOrgLimitUsePersonal, "")
		until := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
		env.store.rows["chat-1"] = &core.PersonalFunding{ChatID: "chat-1", UserID: "u1", OrgID: fundOrg,
			State: core.PersonalFundingUsePersonal, Reason: core.PersonalFundingUnserved, Model: "gpt-5.6-sol", LeaseUntil: &until, Announced: true}
		res, err := env.resolve(t, "root", "gpt-5.6-sol@codex", func(s *llmCallSpec) {
			s.Attended, s.UnattendedAnySource, s.Collaborator = who.attended, who.anySource, who.collaborator
		})
		return res, env, err
	}

	t.Run("control: the owner's own message is the latest turn", func(t *testing.T) {
		who := chatAttendance(ctx, reads, nil, chat)
		require.False(t, who.collaborator)
		res, _, err := funding(t, who)
		require.NoError(t, err)
		assert.Equal(t, "my-codex", res.Account.Config.AccountID, "the owner's turn spends the owner's account")
	})

	// What ResolveQuestion records for a member's bare Continue with
	// collaboration on (question.Service.resolve): the answer and its
	// answerer, no message.
	answered, err := questions.NewFromRepo(repo).AnswerQuestion(ctx, questionID, nil, "dana")
	require.NoError(t, err)
	require.True(t, answered)

	t.Run("a member's bare Continue puts the resumed run in their span", func(t *testing.T) {
		who := chatAttendance(ctx, reads, nil, chat)
		require.True(t, who.collaborator, "the member's answer is the latest human turn")
		_, env, err := funding(t, who)
		isWait(t, err)
		assert.Contains(t, err.Error(), "collaborators' messages never use a personal account")
		assert.Empty(t, env.built, "no personal driver is even built")
	})

	t.Run("the owner's own bare answer to another question does not end it", func(t *testing.T) {
		next := uuid.NewString()
		require.NoError(t, questions.NewFromRepo(repo).CreateQuestion(ctx, &db.Question{
			ID: next, ChatID: chatID, WorkflowID: chatID, ThreadID: chatID, StepID: "ask",
			Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
		}))
		ok, err := questions.NewFromRepo(repo).AnswerQuestion(ctx, next, nil, "")
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, chatAttendance(ctx, reads, nil, chat).collaborator)
	})

	t.Run("the owner's next message ends it", func(t *testing.T) {
		_, err := messagewrite.Over(repo).SaveMessageToThread(owner, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "thanks", nil, nil, nil)
		require.NoError(t, err)
		assert.False(t, chatAttendance(ctx, reads, nil, chat).collaborator)
	})
}
