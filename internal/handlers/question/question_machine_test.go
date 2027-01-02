// Copyright (c) 2025 Reliant Labs
package question_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	question "github.com/reliant-labs/reliant/internal/handlers/question"
	"github.com/reliant-labs/reliant/internal/store"
)

// pendingQuestionFixture is a question service holding one pending,
// blocking question in a chat the test user owns, recording what it reads
// and resolves.
type pendingQuestionFixture struct {
	svc *question.Service
	// attendance says whether nobody attends the chat; a person does.
	attendance *question.MockChatAttendance
	repo       *question.MockRepository
	resolver   *question.MockResolver
	signals    *question.MockSignaler
}

func newPendingQuestionFixture(t *testing.T) *pendingQuestionFixture {
	t.Helper()
	f := &pendingQuestionFixture{
		attendance: &question.MockChatAttendance{ChatUnattendedFunc: func(context.Context, *db.Chat) bool { return false }},
		repo: &question.MockRepository{RunTxFunc: func(ctx context.Context, _ orm.TxPolicy, f func(context.Context) error) error { return f(ctx) }, GetQuestionByIDFunc: func(_ context.Context, id string) (*db.Question, error) {
			return &db.Question{ID: id, ChatID: "chat-1", ThreadID: "chat-1", WorkflowID: "chat-1",
				TemporalWorkflowID: "chat-1", Status: db.QuestionStatusPending}, nil
		}},
		resolver: &question.MockResolver{
			AnswerQuestionOwingDeliveryFunc: func(context.Context, string, *string, string, bool, time.Duration) (bool, error) { return true, nil },
			OwedAnswerFunc:                  func(context.Context, string) (*store.DueAnswer, error) { return nil, nil },
		},
		signals: &question.MockSignaler{RefuseWhileHeldFunc: func(context.Context, string) error { return nil }, SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }, SignalWithRecoveryFunc: func(context.Context, string, string, interface{}, map[string]interface{}) error {
			return nil
		}},
	}
	chats := &question.MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "test-user"}, nil
	}}
	f.svc = question.NewTestQuestion(t, question.WithQuestionDeps(question.Deps{
		Attendance: f.attendance,
		Logger:     slog.Default(), Config: &config.Config{},
		Writer: &question.MockMessageWriter{}, Mailbox: &question.MockMailbox{},
		Repo: f.repo, ChatViews: chats, Resolver: f.resolver, Signals: f.signals,
		Refetch: &question.MockUserRefetch{}, ChatRows: &question.MockChatRows{},
		Questions: &question.MockQuestions{}, Messages: &question.MockMessenger{},
	}))
	return f
}

func (f *pendingQuestionFixture) resolve(ctx context.Context) (*connect.Response[pb.ResolveQuestionResponse], error) {
	data := `{"answers":[{"question":"Which database?","selected":["Postgres"],"freetext":""}]}`
	return f.svc.ResolveQuestion(ctx, connect.NewRequest(&pb.ResolveQuestionRequest{
		QuestionId: "q-1", Action: "reply", ResponseData: &data,
	}))
}

// asAccessToken is a context authenticated by the access token p for the
// test user, as the auth interceptor leaves it.
func asAccessToken(p *fat.Principal) context.Context {
	ctx := auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), auth.CredentialAccessToken)
	return auth.WithMachineToken(ctx, p)
}

// A machine-bound credential is what an agent's run executes with (a
// daemon's wildcard credential, one exchanged from it and bound to the
// machine, a daemon's registration PAT), so it never answers a question,
// whatever scopes it holds: an agent must not answer what its own run asked
// a person. It is refused with the refusal approvals use, before anything is
// read or resolved, even on the chat owner's own question.
func TestResolveQuestion_RefusesAMachineBoundCredential(t *testing.T) {
	t.Parallel()
	daemon := &fat.Resource{Kind: fat.ResourceDaemon, ID: "d-1"}
	for name, p := range map[string]*fat.Principal{
		"daemon-bound questions:answer": {TokenID: "t", ActingUserID: "test-user", Resource: daemon, Scopes: fat.SetOf(fat.ScopeQuestionsAnswer)},
		"daemon-bound reliant:api":      {TokenID: "t", ActingUserID: "test-user", Resource: daemon, Scopes: fat.SetOf(fat.ScopeReliantAPI)},
		"wildcard daemon credential":    {TokenID: "t", ActingUserID: "test-user", AllScopes: true},
		"daemon PAT (daemon:connect)":   {TokenID: "t", ActingUserID: "test-user", Scopes: fat.SetOf(fat.ScopeDaemonConnect, fat.ScopeQuestionsAnswer)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPendingQuestionFixture(t)

			_, err := f.resolve(asAccessToken(p))

			require.Error(t, err)
			require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "err = %v", err)
			require.Equal(t, auth.ReasonMachineCredentialCannotDecide, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
			require.Contains(t, svcerr.ToConnect(err).Message(), "answer a question")
			require.Zero(t, f.repo.CallCount("GetQuestionByID"), "nothing is read for a refused caller")
			require.Zero(t, f.resolver.CallCount("AnswerQuestionOwingDelivery"), "nothing is resolved for a refused caller")
			require.Zero(t, f.signals.CallCount("SignalWithRecovery"), "the run is not signalled for a refused caller")
		})
	}
}

// A person's own access token still answers their question, as v1 clients
// do today: the CLI login behind `reliant workflow supervise answer`, and a
// token minted for the SDK's Gates.Answer with questions:answer or
// reliant:api. So do the app's sign-in and the self-host shared key.
func TestResolveQuestion_APersonsOwnCredentialStillAnswers(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]context.Context{
		"personal token, questions:answer (SDK)": asAccessToken(&fat.Principal{TokenID: "t", ActingUserID: "test-user", Scopes: fat.SetOf(fat.ScopeQuestionsAnswer)}),
		"personal token, reliant:api (CLI login)": asAccessToken(&fat.Principal{TokenID: "t", ActingUserID: "test-user",
			Scopes: fat.SetOf(fat.ScopeReliantAPI, fat.ScopeRunsRead, fat.ScopeQuestionsAnswer)}),
		"app sign-in":    auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), auth.CredentialSession),
		"self-host key":  auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), auth.CredentialSharedKey),
		"generated auth": question.AuthedContext(t),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPendingQuestionFixture(t)

			resp, err := f.resolve(ctx)

			require.NoError(t, err)
			require.True(t, resp.Msg.GetSuccess())
			require.Equal(t, 1, f.resolver.CallCount("AnswerQuestionOwingDelivery"))
			require.Equal(t, 1, f.signals.CallCount("SignalWithRecovery"))
		})
	}
}

// Answering a question hands the waiting run the owner's session. In a chat
// nobody attends the CLI login's answer still arrives, without one; the
// owner's own, in the app, brings theirs.
func TestResolveQuestion_WhichAnswerHandsTheRunASession(t *testing.T) {
	auth.SetUserJWT("test-user", "held")
	t.Cleanup(func() { auth.SetUserJWT("test-user", "") })
	app := auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), auth.CredentialSession)
	cli := asAccessToken(&fat.Principal{TokenID: "t", ActingUserID: "test-user", Scopes: fat.SetOf(fat.ScopeReliantAPI, fat.ScopeQuestionsAnswer)})
	for _, tc := range []struct {
		name       string
		ctx        context.Context
		unattended bool
		want       any
	}{
		{name: "the owner, in a chat nobody attends", ctx: app, unattended: true, want: "held"},
		{name: "the CLI login, in a chat nobody attends", ctx: cli, unattended: true},
		{name: "the CLI login, in a person's chat", ctx: cli, want: "held"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPendingQuestionFixture(t)
			f.attendance.ChatUnattendedFunc = func(context.Context, *db.Chat) bool { return tc.unattended }

			resp, err := f.resolve(tc.ctx)

			require.NoError(t, err)
			require.True(t, resp.Msg.GetSuccess())
			calls := f.signals.SignalWithRecoveryCalls()
			require.Len(t, calls, 1)
			signal, ok := calls[0].SignalData.(map[string]interface{})
			require.True(t, ok)
			require.Equal(t, "resolved", signal["status"])
			require.Equal(t, tc.want, signal[auth.SessionSignalKey])
		})
	}
}
