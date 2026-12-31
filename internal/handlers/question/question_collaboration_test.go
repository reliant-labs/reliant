// Copyright (c) 2025 Reliant Labs
package question

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A chat's reply and manage members answer its questions (control-plane
// docs/design/chat-collaboration.md §2.3, §6.1, §7): only with collaboration
// on, under the funding rule a member's send meets, recorded as theirs, and of
// two people answering one question exactly one wins.

const qOrg = "org-q"

// qGrants is the chat's grants: dana at reply, sam at manage, vic at view.
type qGrants struct{}

func (qGrants) ChatMemberRole(_ context.Context, _, userID string) (core.ChatMemberRole, error) {
	return map[string]core.ChatMemberRole{"dana": core.ChatMemberReply, "sam": core.ChatMemberManage, "vic": core.ChatMemberView}[userID], nil
}

// qGate is the chat service's reply gate: refuse is what a member is told.
type qGate struct{ refuse error }

func (g qGate) MemberReplyRefusal(_ context.Context, chat *db.Chat, sender string) error {
	if sender == chat.UserID {
		return nil
	}
	return g.refuse
}

func (qGate) ReplyAuthor(_ context.Context, chat *db.Chat, sender string) db.MessageAuthor {
	if sender == chat.UserID {
		return db.MessageAuthor{Name: "Alex"}
	}
	return db.MessageAuthor{UserID: sender, Name: "Dana"}
}

// qCalls is what one answer did.
type qCalls struct {
	// resolved holds the plain resolves (the owner's path with collaboration
	// off), answered the conditional answers with their answerer ("" is the
	// owner).
	resolved []string
	answered []string
	// authors are the authors the messages the answer saved or sent carry.
	authors []db.MessageAuthor
	// queued are the mailbox rows the answer queued.
	queued []*db.AgentMessage
	// signalled is, for each signal to the run, how many answers had been
	// recorded when it was sent.
	signalled []int
}

func qContext(userID string) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	ctx = authz.WithGrants(authz.WithMembership(ctx, memberOf{qOrg: true}), qGrants{})
	return auth.WithCredential(ctx, auth.CredentialSession)
}

// newQService answers question q in alex's chat of qOrg, recording what each
// answer does. wins is what a conditional answer reports.
func newQService(t *testing.T, on bool, gate ReplyGate, q *db.Question, wins bool) (*Service, *qCalls) {
	t.Helper()
	org := qOrg
	calls := &qCalls{}
	author := func(ctx context.Context) {
		a, _ := db.MessageAuthorFrom(ctx)
		calls.authors = append(calls.authors, a)
	}
	deps := Deps{
		Attendance: &MockChatAttendance{},
		Logger:     slog.Default(), Config: &config.Config{},
		Repo: &MockRepository{GetQuestionByIDFunc: func(context.Context, string) (*db.Question, error) {
			c := *q
			return &c, nil
		}},
		ChatViews: &MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
			return &db.Chat{ID: id, UserID: "alex", OrgID: &org, WorkflowID: &id}, nil
		}},
		ChatRows: &MockChatRows{},
		Resolver: &MockResolver{
			ResolveQuestionFunc: func(_ context.Context, id string, _ *string) error {
				calls.resolved = append(calls.resolved, id)
				return nil
			},
			AnswerQuestionFunc: func(_ context.Context, _ string, _ *string, answeredBy string) (bool, error) {
				calls.answered = append(calls.answered, answeredBy)
				return wins, nil
			},
			// An async answer's claim (async_answer.go): the lock is free,
			// the question unclaimed, and its resolve is recorded as an
			// answer.
			LockAsyncAnswerFunc:             func(context.Context, string) (func(), error) { return func() {}, nil },
			AsyncAnswerLandedIDsFunc:        func(context.Context, string, []string) ([]string, error) { return nil, nil },
			ClearUndeliveredAsyncAnswerFunc: func(context.Context, string, []string) (int, error) { return 0, nil },
			AsyncAnswerStateFunc: func(context.Context, string) (*store.AsyncAnswerState, error) {
				return &store.AsyncAnswerState{Status: int32(db.QuestionStatusPending)}, nil
			},
			ClaimAsyncAnswerFunc: func(context.Context, string, string, *string) (string, error) { return "claim", nil },
			ResolveAsyncAnswerClaimFunc: func(_ context.Context, _, _ string, _ *string, answeredBy string) (bool, error) {
				calls.answered = append(calls.answered, answeredBy)
				return wins, nil
			},
		},
		Writer: &MockMessageWriter{SaveMessageToThreadFunc: func(ctx context.Context, _, _ string, _ int32, _ string, _ *string, _ []string, _ *int32) (*db.Message, error) {
			author(ctx)
			return &db.Message{ID: "m"}, nil
		}},
		Messages: &MockMessenger{
			SendMessageFunc: func(ctx context.Context, _ *connect.Request[reliantv1.SendMessageRequest]) (*connect.Response[reliantv1.SendMessageResponse], error) {
				author(ctx)
				return connect.NewResponse(&reliantv1.SendMessageResponse{}), nil
			},
		},
		Mailbox: &MockMailbox{EnqueueAgentMessageOnceFunc: func(_ context.Context, msg *db.AgentMessage) (bool, error) {
			calls.queued = append(calls.queued, msg)
			return true, nil
		}},
		Questions: &MockQuestions{PendingQuestionsByThreadFunc: func(context.Context, string) (map[string]*db.Question, error) {
			return nil, nil
		}},
		Refetch: &MockUserRefetch{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }},
		Signals: &MockSignaler{SignalWithRecoveryFunc: func(context.Context, string, string, interface{}, map[string]interface{}) error {
			calls.signalled = append(calls.signalled, len(calls.answered))
			return nil
		}},
	}
	if on {
		deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	}
	if gate != nil {
		deps.Replies = gate
	}
	return NewTestQuestion(t, WithQuestionDeps(deps)), calls
}

// askUser is a pending blocking ask_user question on alex's chat c1.
func askUser() *db.Question {
	metadata := `{"type":"ask_user"}`
	return &db.Question{ID: "q1", ChatID: "c1", ThreadID: "c1", WorkflowID: "c1", TemporalWorkflowID: "c1", Status: db.QuestionStatusPending, Metadata: &metadata}
}

func answer(svc *Service, userID string) error {
	data, _ := json.Marshal(map[string]string{"reply": "yes, go on"})
	reply := string(data)
	_, err := svc.ResolveQuestion(qContext(userID), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: "q1", Action: "reply", ResponseData: &reply,
	}))
	return err
}

func TestResolveQuestion_AReplyMemberAnswersAsThemselves(t *testing.T) {
	svc, calls := newQService(t, true, qGate{}, askUser(), true)
	require.NoError(t, answer(svc, "dana"))
	assert.Equal(t, []string{"dana"}, calls.answered, "the question records who answered, only if still pending")
	assert.Empty(t, calls.resolved)
	require.Len(t, calls.authors, 1, "the ask_user reply is saved as a message")
	assert.Equal(t, db.MessageAuthor{UserID: "dana", Name: "Dana"}, calls.authors[0], "under the member's name")

	svc, calls = newQService(t, true, qGate{}, askUser(), true)
	require.NoError(t, answer(svc, "alex"))
	assert.Equal(t, []string{""}, calls.answered, "the owner's answer keeps answered_by NULL, which means the owner")
	assert.Equal(t, db.MessageAuthor{Name: "Alex"}, calls.authors[0])
}

// B5: a member's answer that saves no message — a bare Continue, an
// approval, a reply with nothing in it — still resumes the owner's run, so it
// is recorded as theirs (answered_by, which the worker's funding reads as the
// chat's latest human turn: store.LatestHumanTurnAuthor) before the run is
// signalled. Nothing is saved for it, and the run's span is theirs anyway.
func TestResolveQuestion_AMembersAnswerWithoutAMessageIsRecordedBeforeTheRunResumes(t *testing.T) {
	for _, tc := range []struct {
		name, action, response string
	}{
		{"a bare Continue", "continue", ""},
		{"an approval", "approve", ""},
		{"a reply with nothing in it", "reply", ""},
		{"a reply to a question that is not ask_user", "reply", `{"reply":"go"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := askUser()
			if tc.response != "" {
				q.Metadata = nil
			}
			svc, calls := newQService(t, true, qGate{}, q, true)
			ctx := qContext("dana")
			resp := tc.response
			_, err := svc.ResolveQuestion(ctx, connect.NewRequest(&reliantv1.ResolveQuestionRequest{
				QuestionId: "q1", Action: tc.action, ResponseData: &resp,
			}))
			require.NoError(t, err)
			assert.Empty(t, calls.authors, "no message is saved for it")
			assert.Equal(t, []string{"dana"}, calls.answered, "the answer is recorded as the member's")
			assert.Equal(t, []int{1}, calls.signalled, "and recorded before the run is signalled")
		})
	}
}

// With collaboration off the owner's answer resolves the question exactly as
// before: the plain resolve, never the conditional one.
func TestResolveQuestion_CollaborationOffResolvesAsBefore(t *testing.T) {
	svc, calls := newQService(t, false, qGate{}, askUser(), false)
	require.NoError(t, answer(svc, "alex"))
	assert.Equal(t, []string{"q1"}, calls.resolved)
	assert.Empty(t, calls.answered)
}

func TestResolveQuestion_WhoMayAnswer(t *testing.T) {
	for _, tc := range []struct {
		user string
		on   bool
		ok   bool
	}{
		{"alex", true, true},
		{"dana", true, true},
		{"sam", true, true},    // manage
		{"vic", true, false},   // view
		{"pat", true, false},   // in the org, no grant
		{"alex", false, true},  // collaboration off: the owner alone,
		{"dana", false, false}, // as before, and as an older release
		{"sam", false, false},
		{"vic", false, false},
	} {
		svc, calls := newQService(t, tc.on, qGate{}, askUser(), true)
		err := answer(svc, tc.user)
		if tc.ok {
			assert.NoError(t, err, "%s on=%v", tc.user, tc.on)
			continue
		}
		assert.True(t, svcerr.IsNotFound(err), "%s on=%v: a lower level is NotFound: %v", tc.user, tc.on, err)
		assert.Empty(t, calls.resolved, "nothing is resolved")
		assert.Empty(t, calls.answered, "nothing is answered")
		assert.Empty(t, calls.authors, "nothing is saved")
	}
}

// A member's answer drives the owner's run as a message does, so a chat on
// the owner's own account refuses it (§5.3), as it would their message.
func TestResolveQuestion_AMembersAnswerMeetsTheFundingRule(t *testing.T) {
	refused := errors.New("this chat runs on Alex's own AI account")
	svc, calls := newQService(t, true, qGate{refuse: refused}, askUser(), true)
	assert.ErrorIs(t, answer(svc, "dana"), refused)
	assert.Empty(t, calls.answered)

	svc, calls = newQService(t, true, nil, askUser(), true)
	assert.True(t, svcerr.IsNotFound(answer(svc, "dana")), "with no gate wired, a member's answer is refused")
	assert.Empty(t, calls.answered)
}

// Two people answering one question: the one whose answer lands first is the
// one recorded; the other is told it is already resolved, and nothing of
// theirs is saved or signalled.
func TestResolveQuestion_ALaterAnswerLoses(t *testing.T) {
	svc, calls := newQService(t, true, qGate{}, askUser(), false)
	err := answer(svc, "dana")
	assert.True(t, svcerr.IsFailedPrecondition(err), "%v", err)
	assert.Len(t, calls.answered, 1)
	assert.Empty(t, calls.authors, "the loser's reply is not saved")
}

// A member's answer to an async question is delivered as their message
// (the chat service records them as its author) and recorded as theirs.
func TestResolveQuestion_AMembersAsyncAnswerIsTheirs(t *testing.T) {
	q := askUser()
	q.Async = true
	svc, calls := newQService(t, true, qGate{}, q, true)
	require.NoError(t, answer(svc, "dana"))
	require.Len(t, calls.authors, 1, "the answer is sent to the thread that asked")
	assert.Equal(t, db.MessageAuthor{UserID: "dana", Name: "Dana"}, calls.authors[0])
	assert.Equal(t, []string{"dana"}, calls.answered)
}
