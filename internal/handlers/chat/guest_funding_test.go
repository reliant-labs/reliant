// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	config "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/question"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A chat member's message runs on the account the chat already uses
// (control-plane docs/design/chat-collaboration.md §5.3), so a chat its owner
// put on their own account — here by a live funding lease — takes their
// messages and answers like any other chat.
func personallyFundedCollabFixture(t *testing.T, status db.WorkflowStatus) *collabFixture {
	t.Helper()
	f := newCollabFixture(t, core.TriggerEventKindChatStart, status)
	until := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := f.repo.ORM().Exec(context.Background(),
		`INSERT INTO chat_personal_funding (chat_id, user_id, org_id, state, reason, model, personal_provider, lease_until, asked_at)
		 VALUES ($1, $2, $3, $4, $5, 'claude-5.5-opus', 'claude', $6, now())`,
		f.chatID, collabOwner, collabOrg, core.PersonalFundingUsePersonal, core.PersonalFundingLimited, until)
	require.NoError(t, err)
	return f
}

func TestGuestSend_IsAcceptedInAPersonallyFundedChat(t *testing.T) {
	for name, send := range map[string]func(*collabFixture) error{
		"SendMessage": func(f *collabFixture) error {
			_, err := f.service().SendMessage(f.as(collabReply), f.reply("hi", ""))
			return err
		},
		"SendAgentMessage": func(f *collabFixture) error {
			_, err := f.service().SendAgentMessage(f.as(collabReply), f.toRoot("hi"))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := personallyFundedCollabFixture(t, db.Active())
			require.NoError(t, send(f))
			rows := f.queued(t)
			require.Len(t, rows, 1, "the member's message is queued for the run")
			assert.Equal(t, collabReply, ptrValue(rows[0].AuthorUserID))
		})
	}
}

func TestGuestAnswer_IsAcceptedInAPersonallyFundedChat(t *testing.T) {
	f := personallyFundedCollabFixture(t, db.Active())
	ctx := context.Background()
	id, metadata := uuid.NewString(), `{"type":"ask_user"}`
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(ctx, &db.Question{
		ID: id, ChatID: f.chatID, WorkflowID: f.chatID, ThreadID: f.chatID, StepID: "ask",
		Metadata: &metadata, Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
	}))
	chats := f.service()
	svc, err := question.New(question.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Repo: rowreads.WithRepo(f.repo), Writer: messagewrite.Over(f.repo), Messages: chats,
		ChatRows: store.NewChatExtStore(f.repo.ORM()), ChatViews: store.NewChatsWithActivityExtStore(f.repo.ORM()),
		Resolver: questions.NewFromRepo(f.repo), Questions: store.NewQuestionExtStore(f.repo.ORM()),
		Attendance: &question.MockChatAttendance{}, Mailbox: &question.MockMailbox{},
		Refetch: &question.MockUserRefetch{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }},
		Signals: &question.MockSignaler{RefuseWhileHeldFunc: func(context.Context, string) error { return nil }, SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }, SignalWithRecoveryFunc: func(context.Context, string, string, interface{}, map[string]interface{}) error {
			return nil
		}},
		Collaboration: f.deps.Collaboration, Replies: chats,
	})
	require.NoError(t, err)

	response := `{"reply":"yes, go on"}`
	_, err = svc.ResolveQuestion(f.as(collabReply), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: id, Action: "reply", ResponseData: &response,
	}))
	require.NoError(t, err)
	author, stamped, err := store.LatestHumanTurnAuthor(ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.True(t, stamped)
	assert.Equal(t, collabReply, author, "the answer is recorded as the member's")
}
