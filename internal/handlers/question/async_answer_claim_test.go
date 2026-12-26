// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// Exactly one answer to an async question is delivered: the one the question
// records (async_answer.go). These run two people's answers — the chat's
// owner, test-user, and dana, a reply member — against a real database, with
// a chat service whose sends land their message as the real one does: once
// per stored id, a member's id derived from theirs.

const (
	owner           = "test-user"
	postgresAnswer  = `{"answers":[{"question":"Which database?","selected":["Postgres"]}]}`
	continueAnswer  = `{"answers":[{"question":"Which database?","selected":["Continue"]}]}`
	wantPostgresAns = "Q: Which database?\nA: Postgres"
)

// The values the recorded answers are compared with.
var (
	dana     = "dana"
	sqlite   = sqliteAnswer
	postgres = postgresAnswer
)

// claimFixture is an asyncAnswerFixture with collaboration on, the chat's
// threads in place, and every delivery recorded and landed.
type claimFixture struct {
	*asyncAnswerFixture
	sends    *landingMessenger
	resolver *countingResolver
	inbox    *inboxCount
}

// delivery is one send attempt of an answer; n counts the attempts so far,
// this one included.
type delivery struct {
	kind, author, thread, body, id string
	n                              int
}

// landingMessenger is the chat service's send paths as far as an answer
// sees them: a send lands its message under its stored id (the member-derived
// one for a member), once, and then succeeds — unless programmed otherwise.
type landingMessenger struct {
	f       *asyncAnswerFixture
	mailbox Mailbox

	mu   sync.Mutex
	sent []delivery

	// gate runs at each attempt before anything lands; an error fails the
	// send with nothing delivered.
	gate func(delivery) error
	// startErr runs after the message landed; an error fails the send
	// then, as a resume or run start that failed after the save does.
	startErr func(delivery) error
	// refuseAgent refuses a message to a sub-agent, as for one that has
	// finished.
	refuseAgent bool
}

func (m *landingMessenger) attempt(ctx context.Context, kind, thread, body, clientID string) error {
	author, _ := auth.GetUserIDFromContext(ctx)
	id := clientID
	if author != owner {
		id = core.MemberMessageID(author, clientID)
	}
	m.mu.Lock()
	d := delivery{kind: kind, author: author, thread: thread, body: body, id: id, n: len(m.sent) + 1}
	m.sent = append(m.sent, d)
	gate, startErr := m.gate, m.startErr
	m.mu.Unlock()
	if gate != nil {
		if err := gate(d); err != nil {
			return err
		}
	}
	if kind == "agent" && m.refuseAgent {
		return errAgentRefused
	}
	if _, err := m.mailbox.EnqueueAgentMessageOnce(ctx, &db.AgentMessage{
		ID: id, FromThreadID: m.f.mainID, ChatID: m.f.chatID, ToThreadID: thread,
		Kind: core.AgentMessageKindHumanMessage, Body: body, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}); err != nil {
		return err
	}
	if startErr != nil {
		return startErr(d)
	}
	return nil
}

var errAgentRefused = errors.New("refused")

func (m *landingMessenger) SendAgentMessage(ctx context.Context, req *connect.Request[reliantv1.SendAgentMessageRequest]) (*connect.Response[reliantv1.SendAgentMessageResponse], error) {
	err := m.attempt(ctx, "agent", req.Msg.ThreadId, req.Msg.Message, req.Msg.GetClientMessageId())
	if errors.Is(err, errAgentRefused) {
		return connect.NewResponse(&reliantv1.SendAgentMessageResponse{Success: false, Message: "This agent has already finished (status: completed)"}), nil
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&reliantv1.SendAgentMessageResponse{Success: true, Message: "Queued for delivery."}), nil
}

func (m *landingMessenger) SendMessage(ctx context.Context, req *connect.Request[reliantv1.SendMessageRequest]) (*connect.Response[reliantv1.SendMessageResponse], error) {
	if err := m.attempt(ctx, "main", m.f.mainID, req.Msg.Messages[0].Content, req.Msg.GetClientMessageId()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&reliantv1.SendMessageResponse{ChatId: req.Msg.ChatId, Status: "processing"}), nil
}

// attempts is every send attempt so far.
func (m *landingMessenger) attempts() []delivery {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]delivery(nil), m.sent...)
}

// gatedMailbox is the mailbox an answer queued behind a blocking question
// goes to, with the messenger's gate in front of it.
type gatedMailbox struct {
	Mailbox
	sends *landingMessenger
}

func (g gatedMailbox) EnqueueAgentMessageOnce(ctx context.Context, msg *db.AgentMessage) (bool, error) {
	author, _ := auth.GetUserIDFromContext(ctx)
	g.sends.mu.Lock()
	d := delivery{kind: "queue", author: author, thread: msg.ToThreadID, body: msg.Body, id: msg.ID, n: len(g.sends.sent) + 1}
	g.sends.sent = append(g.sends.sent, d)
	gate := g.sends.gate
	g.sends.mu.Unlock()
	if gate != nil {
		if err := gate(d); err != nil {
			return false, err
		}
	}
	return g.Mailbox.EnqueueAgentMessageOnce(ctx, msg)
}

// countingResolver is the questions service, telling the test when an
// answer starts waiting for a question's answer lock.
type countingResolver struct {
	*questions.Service
	mu     sync.Mutex
	locks  int
	onLock func(n int)
}

// setOnLock sets what runs when an answer starts waiting for a lock.
func (r *countingResolver) setOnLock(onLock func(n int)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onLock = onLock
}

// setGate sets the gate in front of every delivery.
func (m *landingMessenger) setGate(gate func(delivery) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gate = gate
}

func (r *countingResolver) LockAsyncAnswer(ctx context.Context, id string) (func(), func(context.Context, string) (bool, error), error) {
	r.mu.Lock()
	r.locks++
	n, onLock := r.locks, r.onLock
	r.mu.Unlock()
	if onLock != nil {
		onLock(n)
	}
	return r.Service.LockAsyncAnswer(ctx, id)
}

// inboxCount counts the inbox refetches an answer announces.
type inboxCount struct {
	mu sync.Mutex
	n  int
}

func (c *inboxCount) EmitUserRefetch(context.Context, string, core.RefetchType, core.RefetchOpts) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return nil
}

func (c *inboxCount) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// orgChats puts the chat in qOrg, where dana is a reply member (qGrants).
type orgChats struct{ ChatViews }

func (c orgChats) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	chat, err := c.ChatViews.GetChat(ctx, id)
	if chat != nil {
		org := qOrg
		chat.OrgID = &org
	}
	return chat, err
}

// hookedQuestions runs before at the delivery's first read, after the claim
// and before anything is sent.
type hookedQuestions struct {
	Questions
	before func()
}

func (h hookedQuestions) PendingQuestionsByThread(ctx context.Context, chatID string) (map[string]*db.Question, error) {
	if h.before != nil {
		h.before()
	}
	return h.Questions.PendingQuestionsByThread(ctx, chatID)
}

func newClaimFixture(t *testing.T) *claimFixture {
	t.Helper()
	f := newAsyncAnswerFixture(t)
	ctx := context.Background()
	_, err := rowreads.Of(f.repo).CreateThread(ctx, &db.Thread{
		ID: f.mainID, ChatID: f.chatID, Status: db.ThreadStatusRunning, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	parent := f.mainID
	_, err = rowreads.Of(f.repo).CreateThread(ctx, &db.Thread{
		ID: f.spawnID, ChatID: f.chatID, ParentThreadID: &parent, Origin: db.ThreadOriginSpawn,
		Status: db.ThreadStatusRunning, CreatedAt: time.Now(),
	})
	require.NoError(t, err)

	sends := &landingMessenger{f: f, mailbox: f.svc.deps.Mailbox}
	resolver := &countingResolver{Service: questions.NewFromRepo(f.repo)}
	inbox := &inboxCount{}
	f.svc.deps.Messages = sends
	f.svc.deps.Mailbox = gatedMailbox{Mailbox: f.svc.deps.Mailbox, sends: sends}
	f.svc.deps.Resolver = resolver
	f.svc.deps.Refetch = inbox
	f.svc.deps.ChatViews = orgChats{f.svc.deps.ChatViews}
	f.svc.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	f.svc.deps.Replies = qGate{}
	return &claimFixture{asyncAnswerFixture: f, sends: sends, resolver: resolver, inbox: inbox}
}

// answerAs answers question id as userID.
func (f *claimFixture) answerAs(userID, id, response string) error {
	_, err := f.svc.ResolveQuestion(qContext(userID), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: id, Action: "reply", ResponseData: &response,
	}))
	return err
}

// landed is every answer message in the chat's mailboxes.
func (f *claimFixture) landed(t *testing.T) []string {
	t.Helper()
	var ids []string
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT id FROM agent_messages WHERE chat_id = ? ORDER BY created_at`, f.chatID).Scan(context.Background(), &ids))
	return ids
}

// claim reads question id's answer state.
func (f *claimFixture) claim(t *testing.T, id string) *store.AsyncAnswerState {
	t.Helper()
	state, err := f.resolver.AsyncAnswerState(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, state)
	return state
}

// ageClaim makes question id's claim older than the lease: its request is
// long gone.
func (f *claimFixture) ageClaim(t *testing.T, id string) {
	t.Helper()
	_, err := f.repo.ORM().Exec(context.Background(),
		`UPDATE questions SET answer_claimed_at = answer_claimed_at - interval '1 hour' WHERE id = $1`, id)
	require.NoError(t, err)
}

// overlap makes two answers genuinely overlap: the first delivery attempt
// holds until the other answer is waiting for the question's lock — or,
// without one, is delivering too.
func (f *claimFixture) overlap() {
	other := make(chan struct{})
	var once sync.Once
	f.resolver.setOnLock(func(n int) {
		if n == 2 {
			once.Do(func() { close(other) })
		}
	})
	f.sends.setGate(func(d delivery) error {
		if d.n >= 2 {
			once.Do(func() { close(other) })
		}
		select {
		case <-other:
		case <-time.After(3 * time.Second):
		}
		return nil
	})
}

// race answers question id as both people at once (overlap).
func (f *claimFixture) race(t *testing.T, id string, answers map[string]string) map[string]error {
	t.Helper()
	f.overlap()
	errs := map[string]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for who, response := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := f.answerAs(who, id, response)
			mu.Lock()
			errs[who] = err
			mu.Unlock()
		}()
	}
	wg.Wait()
	f.sends.setGate(nil)
	f.resolver.setOnLock(nil)
	return errs
}

// winner is the one answer of errs that succeeded; the other must have been
// told the question was already resolved.
func winner(t *testing.T, errs map[string]error) string {
	t.Helper()
	var won []string
	for who, err := range errs {
		if err == nil {
			won = append(won, who)
			continue
		}
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%s: %v", who, err)
	}
	require.Len(t, won, 1, "exactly one answer wins: %v", errs)
	return won[0]
}

// answeredByCol is what answered_by records for who.
func answeredByCol(who string) *string {
	if who == owner {
		return nil
	}
	return &who
}

// Two people answer at once on every async path: exactly one answer is
// delivered, it is the one the question records, and the other causes
// nothing — no message, no mailbox row, no inbox change.
func TestAsyncAnswer_TwoAuthorsAtOnceDeliverOne(t *testing.T) {
	taskMetadata := `{"type":"ask_user","async":true,"task":true,"questions":[{"question":"Run gcloud auth login"}]}`
	for name, tc := range map[string]struct {
		asker   func(*claimFixture) string
		task    bool
		parked  bool
		answers map[string]string
	}{
		"main thread": {asker: func(f *claimFixture) string { return f.mainID }, answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer}},
		"sub-agent":   {asker: func(f *claimFixture) string { return f.spawnID }, answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer}},
		"queued behind a blocking question": {
			asker: func(f *claimFixture) string { return f.spawnID }, parked: true,
			answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer},
		},
		"task": {
			asker: func(f *claimFixture) string { return f.mainID }, task: true,
			answers: map[string]string{
				owner:  `{"answers":[{"question":"Run gcloud auth login","selected":["Done"]}]}`,
				"dana": `{"answers":[{"question":"Run gcloud auth login","selected":["Not done"],"freetext":"no access"}]}`,
			},
		},
		"empty answer beside a real one": {asker: func(f *claimFixture) string { return f.mainID }, answers: map[string]string{owner: continueAnswer, "dana": sqliteAnswer}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			asker := tc.asker(f)
			if tc.task {
				toolCall := "call-q"
				require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
					ID: "q", ChatID: f.chatID, WorkflowID: asker, TemporalWorkflowID: f.chatID, ThreadID: asker,
					StepID: "agent_loop", Status: db.QuestionStatusPending, Metadata: &taskMetadata, ToolCallID: &toolCall,
					Async: true, CreatedAt: time.Now().UTC(),
				}))
			} else {
				f.askAsync(t, "q", asker)
			}
			if tc.parked {
				require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
					ID: "q-blocking", ChatID: f.chatID, WorkflowID: asker, ThreadID: asker,
					StepID: "agent_loop", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
				}))
			}

			won := winner(t, f.race(t, "q", tc.answers))

			q := f.status(t, "q")
			assert.Equal(t, db.QuestionStatusResolved, q.Status)
			require.NotNil(t, q.ResponseData)
			assert.Equal(t, tc.answers[won], *q.ResponseData, "the question records the winner's answer")
			assert.Equal(t, answeredByCol(won), q.AnsweredBy)

			landed := f.landed(t)
			if formatAsyncAnswer(q.Metadata, tc.answers[won]) == "" {
				assert.Empty(t, landed, "an empty answer won: nothing is delivered")
			} else {
				require.Len(t, landed, 1, "exactly one answer is delivered")
			}
			for _, d := range f.sends.attempts() {
				assert.Equal(t, won, d.author, "the loser sends nothing")
			}
			assert.Equal(t, 1, f.inbox.count(), "one inbox change, the winner's")
			assert.Nil(t, f.claim(t, "q").ClaimToken, "the claim ends with the question")
			assert.Nil(t, f.claim(t, "q").ClaimResponse, "the claimed copy of the answer is cleared")
		})
	}
}

// The same words from two people are two answers: one is delivered, and the
// other is told the question is already resolved.
func TestAsyncAnswer_SameTextFromTwoAuthors(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)

	won := winner(t, f.race(t, "q", map[string]string{owner: sqliteAnswer, "dana": sqliteAnswer}))

	require.Len(t, f.landed(t), 1, "one message, though both said the same")
	assert.Equal(t, answeredByCol(won), f.status(t, "q").AnsweredBy)
}

// The same person sending the same answer twice — a double click, two
// devices — is one answer: both calls succeed, it is delivered once.
func TestAsyncAnswer_DoubleClickIsOneAnswer(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)

	errs := make(chan error, 2)
	f.overlap()
	for range 2 {
		go func() { errs <- f.answerAs("dana", "q", sqliteAnswer) }()
	}
	require.NoError(t, <-errs)
	require.NoError(t, <-errs, "the second click finds the question answered with exactly its answer")
	assert.Len(t, f.landed(t), 1)

	f.sends.setGate(nil)
	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer), "and so does a third, after")
	assert.Len(t, f.sends.attempts(), 1, "delivered once")
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs("dana", "q", postgresAnswer)), "a different answer is not the same click")
}

// A delivery that fails with nothing delivered releases the claim: the
// question is answerable again at once, by anyone, and the failed answer
// sent again then finds it resolved by the other.
func TestAsyncAnswer_FailedDeliveryIsAnswerableAgainAtOnce(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.gate = func(d delivery) error {
		if d.author == "dana" {
			return connect.NewError(connect.CodeUnavailable, errors.New("the run cannot be resumed"))
		}
		return nil
	}

	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q").Status)
	assert.Nil(t, f.claim(t, "q").ClaimToken, "nothing landed: the claim is released")
	assert.Zero(t, f.inbox.count())

	require.NoError(t, f.answerAs(owner, "q", postgresAnswer), "someone else answers at once")
	f.sends.gate = nil
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs("dana", "q", sqliteAnswer)))
	assert.Len(t, f.landed(t), 1)
	q := f.status(t, "q")
	assert.Equal(t, &postgres, q.ResponseData)
	assert.Nil(t, q.AnsweredBy)
}

// A delivery whose message landed but whose resume or run start failed keeps
// the claim and leaves the question pending: no one else's answer is
// delivered beside it, and the same answer sent again finishes it and
// resolves, without a second message.
func TestAsyncAnswer_LandedButStartFailedThenRetry(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.startErr = func(delivery) error {
		return connect.NewError(connect.CodeUnavailable, errors.New("the run could not be started"))
	}

	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q").Status, "still the person's to send again")
	claim := f.claim(t, "q")
	require.NotNil(t, claim.ClaimToken, "landed: the claim is kept")
	assert.Equal(t, &dana, claim.ClaimedBy)

	err := f.answerAs(owner, "q", postgresAnswer)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)

	f.sends.startErr = nil
	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
	attempts := f.sends.attempts()
	require.Len(t, attempts, 2, "dana's send, and dana's again; nothing of the owner's")
	assert.Equal(t, attempts[0].id, attempts[1].id, "the retry names the message that landed")
	assert.Len(t, f.landed(t), 1, "one message")
	q := f.status(t, "q")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	assert.Equal(t, &sqlite, q.ResponseData)
	assert.Equal(t, &dana, q.AnsweredBy)
}

// The same, but the claimant never comes back: once its claim is older than
// the lease, someone else's answer finds the landed message and resolves the
// question with it, and is told it was already resolved.
func TestAsyncAnswer_LandedButStartFailedThenSomeoneElse(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.startErr = func(delivery) error {
		return connect.NewError(connect.CodeUnavailable, errors.New("the run could not be started"))
	}
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	f.sends.startErr = nil

	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(f.answerAs(owner, "q", postgresAnswer)),
		"a claim younger than the lease may be a live delivery")

	f.ageClaim(t, "q")
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs(owner, "q", postgresAnswer)))
	assert.Len(t, f.sends.attempts(), 1, "the owner sent nothing")
	assert.Len(t, f.landed(t), 1)
	q := f.status(t, "q")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	assert.Equal(t, &sqlite, q.ResponseData, "the question records the answer that reached the agent")
	assert.Equal(t, &dana, q.AnsweredBy)
	assert.Nil(t, f.claim(t, "q").ClaimToken)
	assert.Equal(t, 1, f.inbox.count(), "it leaves the inbox once")
}

// A request that died between claiming the question and delivering (gap 1),
// or between delivering and resolving (gap 2), leaves a claim no lock
// guards. The same person's same answer delivers it again; anyone else's,
// once the lease is out, finds out whether it landed.
func TestAsyncAnswer_CrashAtEachGap(t *testing.T) {
	danaID := func(f *claimFixture) string {
		return core.MemberMessageID("dana", asyncAnswerMessageID("q", f.mainID, asyncAnswerBody("q", wantSQLiteAnswer, false)))
	}
	crash := func(t *testing.T, f *claimFixture, delivered bool) {
		t.Helper()
		data := sqliteAnswer
		token, err := f.resolver.ClaimAsyncAnswer(context.Background(), "q", "dana", &data)
		require.NoError(t, err)
		require.NotEmpty(t, token)
		if delivered {
			_, err := f.sends.mailbox.EnqueueAgentMessageOnce(context.Background(), &db.AgentMessage{
				ID: danaID(f), FromThreadID: f.mainID, ChatID: f.chatID, ToThreadID: f.mainID,
				Kind: core.AgentMessageKindHumanMessage, Body: asyncAnswerBody("q", wantSQLiteAnswer, false),
				Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
			})
			require.NoError(t, err)
		}
	}

	t.Run("claimed, not delivered: someone else answers", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, false)
		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(f.answerAs(owner, "q", postgresAnswer)))
		f.ageClaim(t, "q")

		require.NoError(t, f.answerAs(owner, "q", postgresAnswer), "the claim is released and the owner's answer claims it")
		q := f.status(t, "q")
		assert.Equal(t, &postgres, q.ResponseData)
		assert.Nil(t, q.AnsweredBy)
		assert.Len(t, f.landed(t), 1)
	})
	t.Run("claimed, not delivered: the claimant sends again", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, false)

		require.NoError(t, f.answerAs("dana", "q", sqliteAnswer), "within the lease: it is the claimant's own retry")
		assert.Equal(t, []string{danaID(f)}, f.landed(t))
		assert.Equal(t, &dana, f.status(t, "q").AnsweredBy)
	})
	t.Run("delivered, not resolved: someone else answers", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, true)
		f.ageClaim(t, "q")

		assert.True(t, svcerr.IsFailedPrecondition(f.answerAs(owner, "q", postgresAnswer)))
		assert.Empty(t, f.sends.attempts(), "the owner sends nothing")
		q := f.status(t, "q")
		assert.Equal(t, db.QuestionStatusResolved, q.Status)
		assert.Equal(t, &sqlite, q.ResponseData)
		assert.Equal(t, &dana, q.AnsweredBy)
	})
	t.Run("delivered, not resolved: the claimant sends again", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, true)

		require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
		assert.Equal(t, []string{danaID(f)}, f.landed(t), "sent again under the id it landed under: still one message")
		assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q").Status)
	})
}

// An agent withdrawing its question while an answer to it is being
// delivered: the answer was first, it stands, and the withdrawal changes
// nothing. A withdrawal that was first refuses the answer, which sends
// nothing.
func TestAsyncAnswer_WithdrawAgainstAnswer(t *testing.T) {
	t.Run("answer first", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		var outcome store.WithdrawOutcome
		f.sends.gate = func(delivery) error {
			var err error
			outcome, err = f.resolver.WithdrawAsyncQuestion(context.Background(), f.chatID, f.mainID, "q", "moot")
			return err
		}

		require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
		assert.Equal(t, store.WithdrawNotFound, outcome, "the answer being delivered stands")
		q := f.status(t, "q")
		assert.Nil(t, q.WithdrawnReason)
		assert.Equal(t, &sqlite, q.ResponseData)
		assert.Len(t, f.landed(t), 1)
	})
	t.Run("withdrawal first", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		outcome, err := f.resolver.WithdrawAsyncQuestion(context.Background(), f.chatID, f.mainID, "q", "moot")
		require.NoError(t, err)
		require.Equal(t, store.Withdrawn, outcome)

		assert.True(t, svcerr.IsFailedPrecondition(f.answerAs("dana", "q", sqliteAnswer)))
		assert.Empty(t, f.sends.attempts())
	})
}

// A sub-agent that has finished refuses the answer, which is forwarded to the
// main thread. A forwarded answer that landed counts as delivered when
// someone else settles its claim, and the second answer never reaches the
// sub-agent or the main thread.
func TestAsyncAnswer_SubAgentFallback(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.spawnID)
	f.sends.refuseAgent = true
	f.sends.startErr = func(d delivery) error {
		return connect.NewError(connect.CodeUnavailable, errors.New("the run could not be started"))
	}
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	attempts := f.sends.attempts()
	require.Len(t, attempts, 2, "tried the sub-agent, then forwarded to the main thread")
	assert.Equal(t, "main", attempts[1].kind)
	assert.Equal(t, core.MemberMessageID("dana", asyncAnswerMessageID("q", f.mainID,
		asyncAnswerForwardedBody("q", f.spawnID, wantSQLiteAnswer, false))), attempts[1].id)
	require.NotNil(t, f.claim(t, "q").ClaimToken, "the forwarded message landed: the claim is kept")

	f.sends.startErr = nil
	f.ageClaim(t, "q")
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs(owner, "q", postgresAnswer)))
	assert.Len(t, f.sends.attempts(), 2, "the owner's answer is sent nowhere")
	assert.Equal(t, &sqlite, f.status(t, "q").ResponseData)
}

// The claimant's lock can be lost while its process lives (a failover, a
// pooler, a server timeout). Lost before the send, the claimant sends
// nothing and lets the claim go. Lost during the send, another answer still
// waits out the claim's lease rather than deliver beside it.
func TestAsyncAnswer_LockConnectionLost(t *testing.T) {
	terminateLock := func(t *testing.T, f *claimFixture) {
		t.Helper()
		var n int
		require.NoError(t, f.repo.ORM().QueryRow(context.Background(), `
			SELECT count(pg_terminate_backend(l.pid)) FROM pg_locks l
			WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
			  AND ((l.classid::bigint << 32) | l.objid::bigint) = hashtextextended($1, 0)`,
			"async-answer:q").Scan(&n))
		require.Equal(t, 1, n, "the answer lock's backend")
	}

	t.Run("before the send", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		f.svc.deps.Questions = hookedQuestions{Questions: f.svc.deps.Questions, before: func() { terminateLock(t, f) }}

		err := f.answerAs("dana", "q", sqliteAnswer)
		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
		assert.Empty(t, f.sends.attempts(), "no send without the lock")
		assert.Nil(t, f.claim(t, "q").ClaimToken, "nothing landed: released")
		assert.Equal(t, db.QuestionStatusPending, f.status(t, "q").Status)
	})
	t.Run("during the send", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		var otherErr error
		f.sends.gate = func(d delivery) error {
			if d.author == "dana" {
				terminateLock(t, f)
				otherErr = f.answerAs(owner, "q", postgresAnswer)
			}
			return nil
		}

		require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(otherErr), "%v", otherErr)
		for _, d := range f.sends.attempts() {
			assert.Equal(t, "dana", d.author)
		}
		assert.Len(t, f.landed(t), 1)
		assert.Equal(t, &dana, f.status(t, "q").AnsweredBy)
	})
}
