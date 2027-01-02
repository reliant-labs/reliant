// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// Reliant Engine's answers (dev-docs/design/reliant-engine.md §4.4): only an
// end user's session token answers through Engine, only its own end user's
// questions, through ResolveQuestion's own resolution, idempotently.

type answerFixture struct {
	svc       *Service
	authority *tokenauthority.Memory
	key       tokenauthority.Minted

	mu        sync.Mutex
	questions map[string]*db.Question
	chats     map[string]*db.Chat
	signals   []string
}

func newAnswerFixture(t *testing.T) *answerFixture {
	t.Helper()
	f := &answerFixture{authority: tokenauthority.NewMemory(), questions: map[string]*db.Question{}, chats: map[string]*db.Chat{}}
	var err error
	f.key, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, "acme", "svc-acme", fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	f.svc = NewTestQuestion(t, WithQuestionDeps(Deps{
		Attendance: &MockChatAttendance{},
		Logger:     slog.Default(), Config: &config.Config{},
		Writer: &MockMessageWriter{}, Refetch: &MockUserRefetch{}, ChatRows: &MockChatRows{},
		Questions: &MockQuestions{}, Mailbox: &MockMailbox{}, Messages: &MockMessenger{},
		Repo: &MockRepository{RunTxFunc: func(ctx context.Context, _ orm.TxPolicy, f func(context.Context) error) error { return f(ctx) }, GetThreadFunc: func(_ context.Context, id string) (*db.Thread, error) { return &db.Thread{ID: id}, nil }, GetQuestionByIDFunc: func(_ context.Context, id string) (*db.Question, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if q, ok := f.questions[id]; ok {
				c := *q
				return &c, nil
			}
			return nil, nil
		}},
		ChatViews: &MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.chats[id], nil
		}},
		Resolver: &MockResolver{OwedAnswerFunc: func(context.Context, string) (*store.DueAnswer, error) { return nil, nil }, AnswerQuestionOwingDeliveryFunc: func(_ context.Context, id string, data *string, _ string, _ bool, _ time.Duration) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			q := f.questions[id]
			if q.Status != db.QuestionStatusPending {
				return false, nil
			}
			q.Status, q.ResponseData = db.QuestionStatusResolved, data
			now := time.Now()
			q.ResolvedAt = &now
			return true, nil
		}},
		Signals: &MockSignaler{RefuseWhileHeldFunc: func(context.Context, string) error { return nil }, SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }, SignalWithRecoveryFunc: func(_ context.Context, wf, name string, _ interface{}, _ map[string]interface{}) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.signals = append(f.signals, wf+" "+name)
			return nil
		}},
	}))
	return f
}

// question is a pending question in a run of acme's app for endUserID.
func (f *answerFixture) question(id, endUserID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	org := "acme"
	chat := &db.Chat{ID: "chat-" + id, UserID: "svc-acme", OrgID: &org}
	if endUserID != "" {
		chat.EndUserID = &endUserID
	}
	f.chats[chat.ID] = chat
	f.questions[id] = &db.Question{ID: id, ChatID: chat.ID, WorkflowID: "run-" + id, TemporalWorkflowID: "run-" + id, Status: db.QuestionStatusPending}
}

func (f *answerFixture) as(t *testing.T, endUserID string) context.Context {
	t.Helper()
	plaintext := f.key.Plaintext
	if endUserID != "" {
		s, err := f.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
			SubjectTokenID: f.key.TokenID, OrgID: "acme", EndUserID: endUserID, Scopes: []fat.Scope{fat.ScopeQuestionsAnswer},
		})
		require.NoError(t, err)
		plaintext = s.Plaintext
	}
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), f.authority, plaintext)
	require.NoError(t, err)
	ctx := auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())
	return authz.WithMembership(ctx, memberOf{"acme": true})
}

// endUserSession is a request with endUserID's session token of the app that
// runs as serviceAccount.
func endUserSession(t *testing.T, serviceAccount, endUserID string) context.Context {
	t.Helper()
	f := &answerFixture{authority: tokenauthority.NewMemory()}
	var err error
	f.key, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, "acme", serviceAccount, fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	return f.as(t, endUserID)
}

func TestConcurrentEndUserAnswers(t *testing.T) {
	for _, identical := range []bool{false, true} {
		t.Run(map[bool]string{false: "conflicting", true: "identical"}[identical], func(t *testing.T) {
			f := newAnswerFixture(t)
			f.question("q", "eu")
			ctx := f.as(t, "eu")
			// Hold both initial reads until both requests have read pending.
			repo := f.svc.deps.Repo.(*MockRepository)
			read := repo.GetQuestionByIDFunc
			var mu sync.Mutex
			reads := 0
			ready := make(chan struct{})
			repo.GetQuestionByIDFunc = func(ctx context.Context, id string) (*db.Question, error) {
				q, err := read(ctx, id)
				mu.Lock()
				reads++
				n := reads
				if n == 2 {
					close(ready)
				}
				mu.Unlock()
				if n <= 2 {
					<-ready
				}
				return q, err
			}
			answers := []string{`{"reply":"yes"}`, `{"reply":"no"}`}
			if identical {
				answers[1] = answers[0]
			}
			type result struct {
				replay bool
				err    error
			}
			results := make(chan result, 2)
			for _, answer := range answers {
				go func() { _, replay, err := f.svc.AnswerAsEndUser(ctx, "q", answer); results <- result{replay, err} }()
			}
			a, b := <-results, <-results
			if identical {
				require.NoError(t, a.err)
				require.NoError(t, b.err)
				require.NotEqual(t, a.replay, b.replay)
			} else {
				require.NotEqual(t, a.err == nil, b.err == nil)
			}
			require.Len(t, f.signals, 1)
		})
	}
}

func TestEndUserAnswersOnlyTheirOwnQuestions(t *testing.T) {
	f := newAnswerFixture(t)
	f.question("q-a", "eu-a")
	f.question("q-b", "eu-b")

	// The app key never answers through Engine.
	_, _, err := f.svc.AnswerAsEndUser(f.as(t, ""), "q-a", `{"reply":"yes"}`)
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)
	reason, _ := svcerr.ReasonOf(err)
	require.Equal(t, auth.ReasonEndUserSessionRequired, reason)

	// End user A: NotFound on B's question, and on one that does not exist.
	a := f.as(t, "eu-a")
	gate := featuregate.NewEntitled(&featuregate.MockEntitledOrgs{ResolveEntitledOrgsFunc: func(context.Context, string) ([]string, error) {
		return []string{"acme"}, nil
	}}, memberOf{"acme": true})
	admitted, gateErr := gate.Allowed(a, featuregate.Engine, "svc-acme", "acme")
	require.NoError(t, gateErr)
	require.True(t, admitted, "a verified session must pass the real entitlement gate before answering")
	for _, id := range []string{"q-b", "q-none"} {
		_, _, err = f.svc.AnswerAsEndUser(a, id, `{"reply":"yes"}`)
		require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%s: %v", id, err)
	}
	require.Empty(t, f.signals)

	// A answers A's: resolved and signalled as an in-app answer is.
	_, replayed, err := f.svc.AnswerAsEndUser(a, "q-a", `{"reply":"yes"}`)
	require.NoError(t, err)
	require.False(t, replayed)
	require.Equal(t, []string{"run-q-a signal.question.q-a"}, f.signals)
	require.Equal(t, db.QuestionStatusResolved, f.questions["q-a"].Status)

	// The same answer again replays; a different one is refused.
	_, replayed, err = f.svc.AnswerAsEndUser(a, "q-a", `{ "reply": "yes" }`)
	require.NoError(t, err)
	require.True(t, replayed)
	_, _, err = f.svc.AnswerAsEndUser(a, "q-a", `{"reply":"no"}`)
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	reason, _ = svcerr.ReasonOf(err)
	require.Equal(t, ReasonQuestionNotPending, reason)
	require.Len(t, f.signals, 1, "a replay or a refusal signals nothing")
	require.Equal(t, `{"reply":"yes"}`, *f.questions["q-a"].ResponseData)
}
