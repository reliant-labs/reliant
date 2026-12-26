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

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// Exactly one answer to an async question is delivered: the one the question
// records (async_answer.go). These run two people's answers — the chat's
// owner, test-user, and dana, a reply member — against a real database, with
// a chat service whose sends write their message as the real one does: once
// per stored id, a member's id derived from theirs, through the same store
// writes (the mailbox, or the transcript through messagewrite).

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
// threads in place, and every delivery recorded and written.
type claimFixture struct {
	*asyncAnswerFixture
	sends    *landingMessenger
	resolver *countingResolver
	reads    *countingRepo
	inbox    *inboxCount
}

// delivery is one send attempt of an answer; n counts the attempts so far,
// this one included.
type delivery struct {
	kind, author, thread, body, id string
	n                              int
}

// landing is how the stub chat service writes a send's message.
type landing int

const (
	// toMailbox queues it in the thread's mailbox (agent_messages), as a
	// send to a working thread, a sub-agent or a member's send does.
	toMailbox landing = iota
	// toTranscript saves it to the thread's transcript (messages) through
	// messagewrite, as a send that starts or resumes a run does.
	toTranscript
)

// landingMessenger is the chat service's send paths as far as an answer
// sees them: a send writes its message under its stored id (the
// member-derived one for a member), once, and then succeeds — unless
// programmed otherwise.
type landingMessenger struct {
	f       *asyncAnswerFixture
	mailbox Mailbox

	mu   sync.Mutex
	sent []delivery

	// lands is where a send's message is written.
	lands landing
	// gate runs at each attempt before anything is written; an error fails
	// the send with nothing written.
	gate func(delivery) error
	// inTx, when set, runs the write inside a transaction the test holds
	// open: write is the write, and the transaction commits when inTx
	// returns.
	inTx func(ctx context.Context, d delivery, write func(context.Context) error) error
	// startErr runs after the message was written; an error fails the send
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
	gate, inTx, startErr, lands, refuse := m.gate, m.inTx, m.startErr, m.lands, m.refuseAgent
	m.mu.Unlock()
	if gate != nil {
		if err := gate(d); err != nil {
			return err
		}
	}
	if kind == "agent" && (refuse || m.ended(ctx, thread)) {
		return errAgentRefused
	}
	write := func(ctx context.Context) error {
		if lands == toTranscript {
			_, _, err := messagewrite.Over(m.f.repo).SaveMessageToThreadOnce(ctx, m.f.chatID, thread,
				int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), body, nil, nil, nil, id)
			return err
		}
		_, err := m.mailbox.EnqueueAgentMessageOnce(ctx, &db.AgentMessage{
			ID: id, FromThreadID: m.f.mainID, ChatID: m.f.chatID, ToThreadID: thread,
			Kind: core.AgentMessageKindHumanMessage, Body: body, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
		})
		return err
	}
	var err error
	if inTx != nil {
		err = inTx(ctx, d, write)
	} else {
		err = write(ctx)
	}
	if err != nil {
		return err
	}
	if startErr != nil {
		return startErr(d)
	}
	return nil
}

var errAgentRefused = errors.New("refused")

// ended reports whether thread has ended, which the chat service refuses a
// message to (a terminal thread).
func (m *landingMessenger) ended(ctx context.Context, thread string) bool {
	var status int32
	if err := m.f.repo.ORM().QueryRow(ctx, `SELECT status FROM threads WHERE id = $1`, thread).Scan(&status); err != nil {
		return false
	}
	return core.ThreadStatusIsTerminal(core.ThreadStatus(status))
}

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

// setGate sets the gate in front of every delivery.
func (m *landingMessenger) setGate(gate func(delivery) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gate = gate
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

// countingResolver is the questions service, with a resolve the test can
// fail and a settlement it can hold.
type countingResolver struct {
	*questions.Service
	mu sync.Mutex
	// failResolves fails that many claimed resolves, after the delivery.
	failResolves int
	// beforeSettle, when set, runs once, before the first settlement of a
	// claim: what it does happens between an answer's read of the claim and
	// its settlement of it.
	beforeSettle func()
}

func (r *countingResolver) SettleAsyncAnswerClaim(ctx context.Context, id, token, chatID string, ids []string, resolveIfLanded bool, responseData *string, answeredBy string) (store.AsyncAnswerSettlement, error) {
	r.mu.Lock()
	before := r.beforeSettle
	r.beforeSettle = nil
	r.mu.Unlock()
	if before != nil {
		before()
	}
	return r.Service.SettleAsyncAnswerClaim(ctx, id, token, chatID, ids, resolveIfLanded, responseData, answeredBy)
}

func (r *countingResolver) ResolveAsyncAnswerClaim(ctx context.Context, id, token string, responseData *string, answeredBy string) (bool, error) {
	r.mu.Lock()
	fail := r.failResolves > 0
	if fail {
		r.failResolves--
	}
	r.mu.Unlock()
	if fail {
		return false, errors.New("the database went away")
	}
	return r.Service.ResolveAsyncAnswerClaim(ctx, id, token, responseData, answeredBy)
}

// countingRepo tells the test when an answer has started: its first read of
// the question.
type countingRepo struct {
	Repository
	mu     sync.Mutex
	reads  int
	onRead func(n int)
}

func (r *countingRepo) GetQuestionByID(ctx context.Context, id string) (*db.Question, error) {
	r.mu.Lock()
	r.reads++
	n, onRead := r.reads, r.onRead
	r.mu.Unlock()
	if onRead != nil {
		onRead(n)
	}
	return r.Repository.GetQuestionByID(ctx, id)
}

func (r *countingRepo) setOnRead(onRead func(n int)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = 0
	r.onRead = onRead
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
	reads := &countingRepo{Repository: f.svc.deps.Repo}
	inbox := &inboxCount{}
	f.svc.deps.Messages = sends
	f.svc.deps.Mailbox = gatedMailbox{Mailbox: f.svc.deps.Mailbox, sends: sends}
	f.svc.deps.Resolver = resolver
	f.svc.deps.Repo = reads
	f.svc.deps.Refetch = inbox
	f.svc.deps.ChatViews = orgChats{f.svc.deps.ChatViews}
	f.svc.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	f.svc.deps.Replies = qGate{}
	return &claimFixture{asyncAnswerFixture: f, sends: sends, resolver: resolver, reads: reads, inbox: inbox}
}

// answerAs answers question id as userID.
func (f *claimFixture) answerAs(userID, id, response string) error {
	_, err := f.svc.ResolveQuestion(qContext(userID), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: id, Action: "reply", ResponseData: &response,
	}))
	return err
}

// written is every message in the chat's mailboxes and transcript.
func (f *claimFixture) written(t *testing.T) []string {
	t.Helper()
	var ids []string
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`
		SELECT id FROM agent_messages WHERE chat_id = ?0
		UNION ALL
		SELECT id FROM messages WHERE chat_id = ?0`, f.chatID).Scan(context.Background(), &ids))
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

// ageClaim makes question id's claim an hour old. The answer rule must not
// rest on a claim's age: a request can stall any length of time.
func (f *claimFixture) ageClaim(t *testing.T, id string) {
	t.Helper()
	_, err := f.repo.ORM().Exec(context.Background(),
		`UPDATE questions SET answer_claimed_at = answer_claimed_at - interval '1 hour' WHERE id = $1`, id)
	require.NoError(t, err)
}

// loseLock ends the backend holding question id's answer lock, as a failover
// or a pooler would: the lock is gone while the request that took it lives on.
// pg_locks spans the cluster and other tests name their question "q" too, so
// only this test's database is searched.
func (f *claimFixture) loseLock(t *testing.T, id string) {
	t.Helper()
	var n int
	require.NoError(t, f.repo.ORM().QueryRow(context.Background(), `
		SELECT count(pg_terminate_backend(l.pid)) FROM pg_locks l
		WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
		  AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND ((l.classid::bigint << 32) | l.objid::bigint) = hashtextextended($1, 0)`,
		"async-answer:"+id).Scan(&n))
	require.Equal(t, 1, n, "the answer lock's backend")
}

// overlap makes two answers genuinely overlap: the first delivery attempt
// holds until the other answer has started — so it is waiting for the
// question's lock, or, without one, delivering too.
func (f *claimFixture) overlap() {
	other := make(chan struct{})
	var once sync.Once
	f.reads.setOnRead(func(n int) {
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
	f.reads.setOnRead(nil)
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

// startFails fails every send after its message is written, as a resume or
// a run start that fails after the save does.
func startFails(delivery) error {
	return connect.NewError(connect.CodeUnavailable, errors.New("the run could not be started"))
}

// parkSpawn parks the sub-agent on a blocking question.
func (f *claimFixture) parkSpawn(t *testing.T) {
	t.Helper()
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
		ID: "q-blocking", ChatID: f.chatID, WorkflowID: f.spawnID, ThreadID: f.spawnID,
		StepID: "agent_loop", Status: db.QuestionStatusPending, CreatedAt: time.Now().UTC(),
	}))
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
		lands   landing
		answers map[string]string
	}{
		"main thread":             {asker: func(f *claimFixture) string { return f.mainID }, answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer}},
		"main thread, transcript": {asker: func(f *claimFixture) string { return f.mainID }, lands: toTranscript, answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer}},
		"sub-agent":               {asker: func(f *claimFixture) string { return f.spawnID }, answers: map[string]string{owner: postgresAnswer, "dana": sqliteAnswer}},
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
			f.sends.lands = tc.lands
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
				f.parkSpawn(t)
			}

			won := winner(t, f.race(t, "q", tc.answers))

			q := f.status(t, "q")
			assert.Equal(t, db.QuestionStatusResolved, q.Status)
			require.NotNil(t, q.ResponseData)
			assert.Equal(t, tc.answers[won], *q.ResponseData, "the question records the winner's answer")
			assert.Equal(t, answeredByCol(won), q.AnsweredBy)

			written := f.written(t)
			if formatAsyncAnswer(q.Metadata, tc.answers[won]) == "" {
				assert.Empty(t, written, "an empty answer won: nothing is delivered")
			} else {
				require.Len(t, written, 1, "exactly one answer is delivered")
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

	require.Len(t, f.written(t), 1, "one message, though both said the same")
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
	assert.Len(t, f.written(t), 1)

	f.sends.setGate(nil)
	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer), "and so does a third, after")
	assert.Len(t, f.sends.attempts(), 1, "delivered once")
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs("dana", "q", postgresAnswer)), "a different answer is not the same click")
}

// A delivery that fails with nothing written releases the claim: the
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
	assert.Nil(t, f.claim(t, "q").ClaimToken, "nothing written: the claim is released")
	assert.Zero(t, f.inbox.count())

	require.NoError(t, f.answerAs(owner, "q", postgresAnswer), "someone else answers at once")
	f.sends.gate = nil
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs("dana", "q", sqliteAnswer)))
	assert.Len(t, f.written(t), 1)
	q := f.status(t, "q")
	assert.Equal(t, &postgres, q.ResponseData)
	assert.Nil(t, q.AnsweredBy)
}

// A delivery whose message was written but whose resume or run start failed
// keeps the claim and leaves the question pending; the same answer sent
// again finishes it and resolves, without a second message.
func TestAsyncAnswer_LandedButStartFailedThenRetry(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.startErr = startFails

	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q").Status, "still the person's to send again")
	claim := f.claim(t, "q")
	require.NotNil(t, claim.ClaimToken, "written: the claim is kept")
	assert.Equal(t, &dana, claim.ClaimedBy)

	f.sends.startErr = nil
	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
	attempts := f.sends.attempts()
	require.Len(t, attempts, 2, "dana's send, and dana's again")
	assert.Equal(t, attempts[0].id, attempts[1].id, "the retry names the message that was written")
	assert.Len(t, f.written(t), 1, "one message")
	q := f.status(t, "q")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	assert.Equal(t, &sqlite, q.ResponseData)
	assert.Equal(t, &dana, q.AnsweredBy)
}

// The same, but someone else answers before the claimant sends again: they
// find the written message, the question is resolved with it, and they are
// told it was already resolved. Nothing of theirs is sent.
func TestAsyncAnswer_LandedButStartFailedThenSomeoneElse(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.startErr = startFails
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	f.sends.startErr = nil
	f.ageClaim(t, "q")

	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs(owner, "q", postgresAnswer)))
	assert.Len(t, f.sends.attempts(), 1, "the owner sent nothing")
	assert.Len(t, f.written(t), 1)
	q := f.status(t, "q")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	assert.Equal(t, &sqlite, q.ResponseData, "the question records the answer that reached the agent")
	assert.Equal(t, &dana, q.AnsweredBy)
	assert.Nil(t, f.claim(t, "q").ClaimToken)
	assert.Equal(t, 1, f.inbox.count(), "it leaves the inbox once")
}

// A request that died between claiming the question and delivering (gap 1),
// or between delivering and resolving (gap 2), leaves a claim no lock
// guards. The same person's same answer delivers it again; anyone else's
// finds out whether it was written, and settles it at once.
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
		f.ageClaim(t, "q")
	}

	t.Run("claimed, not delivered: someone else answers", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, false)

		require.NoError(t, f.answerAs(owner, "q", postgresAnswer), "the claim is released and the owner's answer claims it")
		q := f.status(t, "q")
		assert.Equal(t, &postgres, q.ResponseData)
		assert.Nil(t, q.AnsweredBy)
		assert.Len(t, f.written(t), 1)
	})
	t.Run("claimed, not delivered: the claimant sends again", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, false)

		require.NoError(t, f.answerAs("dana", "q", sqliteAnswer), "it is the claimant's own retry")
		assert.Equal(t, []string{danaID(f)}, f.written(t))
		assert.Equal(t, &dana, f.status(t, "q").AnsweredBy)
	})
	t.Run("delivered, not resolved: someone else answers", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		crash(t, f, true)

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
		assert.Equal(t, []string{danaID(f)}, f.written(t), "sent again under the id it was written under: still one message")
		assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q").Status)
	})
}

// The claimant loses its lock while its send is stalled (a failover, a
// pooler, a slow lock); however long it stalls, another person is let in,
// takes the claim over and delivers; then the stalled send goes on. Its
// message must never be written beside the other: on every path a message
// is written by, its write finds the claim gone and writes nothing.
func TestAsyncAnswer_StalledSendAfterTakeover(t *testing.T) {
	for name, tc := range map[string]struct {
		asker  func(*claimFixture) string
		parked bool
		lands  landing
	}{
		"mailbox":                           {asker: func(f *claimFixture) string { return f.mainID }, lands: toMailbox},
		"transcript":                        {asker: func(f *claimFixture) string { return f.mainID }, lands: toTranscript},
		"sub-agent's mailbox":               {asker: func(f *claimFixture) string { return f.spawnID }},
		"queued behind a blocking question": {asker: func(f *claimFixture) string { return f.spawnID }, parked: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			f.sends.lands = tc.lands
			f.askAsync(t, "q", tc.asker(f))
			if tc.parked {
				f.parkSpawn(t)
			}
			var ownerErr error
			var once sync.Once
			f.sends.setGate(func(d delivery) error {
				if d.author == "dana" {
					once.Do(func() {
						f.loseLock(t, "q")
						f.ageClaim(t, "q")
						ownerErr = f.answerAs(owner, "q", postgresAnswer)
					})
				}
				return nil
			})

			danaErr := f.answerAs("dana", "q", sqliteAnswer)

			require.NoError(t, ownerErr, "the owner takes the claim over and delivers")
			assert.True(t, svcerr.IsFailedPrecondition(danaErr), "the stalled answer finds the question answered: %v", danaErr)
			written := f.written(t)
			require.Len(t, written, 1, "exactly one message: the owner's")
			q := f.status(t, "q")
			assert.Equal(t, &postgres, q.ResponseData)
			assert.Nil(t, q.AnsweredBy)
		})
	}
}

// The reverse order: the claimant's message is written, and before its
// transaction commits, another person — let in after the claimant lost its
// lock — takes the claim over. The takeover waits for the write, finds the
// message, and resolves the question with it; it delivers nothing.
func TestAsyncAnswer_WriteCommitsWhileTakeoverWaits(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	written, commit := make(chan struct{}), make(chan struct{})
	var commitOnce sync.Once
	release := func() { commitOnce.Do(func() { close(commit) }) }
	t.Cleanup(release)
	f.sends.inTx = func(ctx context.Context, d delivery, write func(context.Context) error) error {
		if d.author != "dana" {
			return write(ctx)
		}
		return f.repo.ORM().RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
			if err := write(txCtx); err != nil {
				return err
			}
			close(written)
			<-commit
			return nil
		})
	}

	danaErr := make(chan error, 1)
	go func() { danaErr <- f.answerAs("dana", "q", sqliteAnswer) }()
	<-written
	// No ageClaim here: it would update the question row the open write
	// holds FOR SHARE, and wait on it.
	f.loseLock(t, "q")
	ownerErr := make(chan error, 1)
	go func() { ownerErr <- f.answerAs(owner, "q", postgresAnswer) }()
	testkit.Eventually(t, "the takeover waits on the question row the write holds", func() bool {
		var waiting int
		_ = f.repo.ORM().QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND query LIKE '%answer_claim_token FROM questions%FOR UPDATE%'`).Scan(&waiting)
		return waiting > 0
	}, testkit.Within(10*time.Second))
	release()

	assert.True(t, svcerr.IsFailedPrecondition(<-ownerErr), "the takeover found the message: the question is answered")
	require.NoError(t, <-danaErr, "the claimant's answer is the one recorded")
	assert.Len(t, f.written(t), 1, "one message, the claimant's")
	for _, d := range f.sends.attempts() {
		assert.Equal(t, "dana", d.author, "the owner sends nothing")
	}
	q := f.status(t, "q")
	assert.Equal(t, &sqlite, q.ResponseData)
	assert.Equal(t, &dana, q.AnsweredBy)
}

// The claimant can also settle its claim itself after another answer has read
// it and before that answer settles it: its request lost its lock but lives
// on. The other answer is then told what became of the question.
func TestAsyncAnswer_ClaimSettledBeforeTheTakeover(t *testing.T) {
	t.Run("resolved by its claimant", func(t *testing.T) {
		f := newClaimFixture(t)
		f.askAsync(t, "q", f.mainID)
		written, resolve := make(chan struct{}), make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(resolve) }) }
		t.Cleanup(release)
		f.sends.startErr = func(d delivery) error {
			if d.author == "dana" {
				close(written)
				<-resolve
			}
			return nil
		}
		danaErr := make(chan error, 1)
		go func() { danaErr <- f.answerAs("dana", "q", sqliteAnswer) }()
		<-written
		f.loseLock(t, "q")
		var claimant error
		f.resolver.beforeSettle = func() {
			release()
			claimant = <-danaErr
		}

		err := f.answerAs(owner, "q", postgresAnswer)

		require.NoError(t, claimant, "the claimant's answer is the one recorded")
		assert.True(t, svcerr.IsFailedPrecondition(err), "the question is answered: %v", err)
		assert.Len(t, f.written(t), 1, "one message, the claimant's")
		assert.Len(t, f.sends.attempts(), 1, "the owner sends nothing")
		q := f.status(t, "q")
		assert.Equal(t, &sqlite, q.ResponseData)
		assert.Equal(t, &dana, q.AnsweredBy)
	})

	// In the rest the claimant delivered nothing and released its claim.
	for _, tc := range []struct {
		name string
		then func(t *testing.T, f *claimFixture)
		want func(error) bool
	}{
		{"released, then withdrawn", func(t *testing.T, f *claimFixture) {
			outcome, err := f.resolver.WithdrawAsyncQuestion(context.Background(), f.chatID, f.mainID, "q", "moot")
			require.NoError(t, err)
			require.Equal(t, store.Withdrawn, outcome)
		}, svcerr.IsFailedPrecondition},
		{"released, then answered the same by the same person", func(t *testing.T, f *claimFixture) {
			token, err := f.resolver.ClaimAsyncAnswer(context.Background(), "q", owner, &postgres)
			require.NoError(t, err)
			resolved, err := f.resolver.ResolveAsyncAnswerClaim(context.Background(), "q", token, &postgres, "")
			require.NoError(t, err)
			require.True(t, resolved)
		}, func(err error) bool { return err == nil }},
		{"released, and still pending", func(*testing.T, *claimFixture) {}, svcerr.IsUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaimFixture(t)
			f.askAsync(t, "q", f.mainID)
			token, err := f.resolver.ClaimAsyncAnswer(context.Background(), "q", "dana", &sqlite)
			require.NoError(t, err)
			f.resolver.beforeSettle = func() {
				settled, err := f.resolver.Service.SettleAsyncAnswerClaim(context.Background(), "q", token, f.chatID, nil, false, nil, "")
				require.NoError(t, err)
				require.True(t, settled.Released)
				tc.then(t, f)
			}

			err = f.answerAs(owner, "q", postgresAnswer)

			assert.True(t, tc.want(err), "got %v", err)
			assert.Empty(t, f.written(t), "this answer sends nothing")
		})
	}
}

// A retry delivers the answer as it was claimed, not as the retry spells it.
// Two spellings of one JSON document are the same answer, but rendered as
// the person's own words (no answers array) they are different messages:
// the retry must write none, and finish the first.
func TestAsyncAnswer_EquivalentJSONRetryWritesNoSecondMessage(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.mainID)
	f.sends.startErr = startFails
	first, second := `{"note": "use sqlite"}`, `{"note":"use sqlite"}`
	require.Error(t, f.answerAs("dana", "q", first))
	f.sends.startErr = nil

	require.NoError(t, f.answerAs("dana", "q", second), "the same answer, spelled differently")

	assert.Len(t, f.written(t), 1, "one message")
	attempts := f.sends.attempts()
	require.Len(t, attempts, 2)
	assert.Equal(t, attempts[0].id, attempts[1].id, "the retry sends the claimed answer, under its id")
	assert.Equal(t, &first, f.status(t, "q").ResponseData, "the question records the answer as claimed")
}

// A member's answer queued behind the blocking question its thread is parked
// on, whose resolve then fails; the blocking question is answered, and the
// member sends the answer again. The thread is no longer parked, so a fresh
// delivery would send it — but it is already in the thread's mailbox, under
// the id the send would use: the retry finishes that delivery and writes
// nothing.
func TestAsyncAnswer_MemberQueuedThenRetriedAfterTheQuestionCleared(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.spawnID)
	f.parkSpawn(t)
	f.resolver.failResolves = 1

	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	require.Len(t, f.written(t), 1, "queued behind the blocking question")
	require.NotNil(t, f.claim(t, "q").ClaimToken, "not resolved: the claim stays")

	_, err := questions.NewFromRepo(f.repo).AnswerQuestion(context.Background(), "q-blocking", nil, "")
	require.NoError(t, err)

	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))
	assert.Len(t, f.written(t), 1, "one message")
	assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q").Status)
}

// An answer whose mailbox row its thread never read (undelivered: the
// thread ended first) did not reach the agent. Sent again, it is delivered
// under the same id — a fresh row, queued — never a silent no-op on the old
// one.
func TestAsyncAnswer_UndeliveredRowIsDeliveredAgain(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.spawnID)
	f.parkSpawn(t)
	f.resolver.failResolves = 1
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	written := f.written(t)
	require.Len(t, written, 1)
	_, err := f.repo.ORM().Exec(context.Background(),
		`UPDATE agent_messages SET status = $1 WHERE id = $2`, int32(core.AgentMessageStatusUndelivered), written[0])
	require.NoError(t, err)

	require.NoError(t, f.answerAs("dana", "q", sqliteAnswer))

	queued, err := store.ListQueuedAgentMessagesForThread(context.Background(), f.repo.ORM(), f.spawnID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "queued again, where the thread reads it")
	assert.Equal(t, written[0], queued[0].ID, "under the same id")
	assert.Len(t, f.written(t), 1)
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
		assert.Len(t, f.written(t), 1)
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
// main thread. A forwarded answer that was written counts as delivered when
// someone else settles its claim, and the second answer never reaches the
// sub-agent or the main thread.
func TestAsyncAnswer_SubAgentFallback(t *testing.T) {
	f := newClaimFixture(t)
	f.askAsync(t, "q", f.spawnID)
	f.sends.refuseAgent = true
	f.sends.startErr = startFails
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	attempts := f.sends.attempts()
	require.Len(t, attempts, 2, "tried the sub-agent, then forwarded to the main thread")
	assert.Equal(t, "main", attempts[1].kind)
	assert.Equal(t, core.MemberMessageID("dana", asyncAnswerMessageID("q", f.mainID,
		asyncAnswerForwardedBody("q", f.spawnID, wantSQLiteAnswer, false))), attempts[1].id)
	require.NotNil(t, f.claim(t, "q").ClaimToken, "the forwarded message was written: the claim is kept")

	f.sends.startErr = nil
	f.ageClaim(t, "q")
	assert.True(t, svcerr.IsFailedPrecondition(f.answerAs(owner, "q", postgresAnswer)))
	assert.Len(t, f.sends.attempts(), 2, "the owner's answer is sent nowhere")
	assert.Equal(t, &sqlite, f.status(t, "q").ResponseData)
}

// endAgent ends the sub-agent, as its run finishing does; with status, its
// answer row (the first message written) is left as the sweep or a drain
// leaves it: undelivered, or delivered.
func (f *claimFixture) endAgent(t *testing.T, row string, status *core.AgentMessageStatus) {
	t.Helper()
	ctx := context.Background()
	_, err := f.repo.ORM().Exec(ctx, `UPDATE threads SET status = $1 WHERE id = $2`, int32(db.ThreadStatusCompleted), f.spawnID)
	require.NoError(t, err)
	if status != nil {
		var at *time.Time
		if *status == core.AgentMessageStatusDelivered {
			now := time.Now()
			at = &now
		}
		_, err = f.repo.ORM().Exec(ctx, `UPDATE agent_messages SET status = $1, delivered_at = $3 WHERE id = $2`,
			int32(*status), row, at)
		require.NoError(t, err)
	}
}

// mailboxOf is every row in thread's mailbox.
func (f *claimFixture) mailboxOf(t *testing.T, thread string) []string {
	t.Helper()
	var ids []string
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT id FROM agent_messages WHERE chat_id = ? AND to_thread_id = ?`,
		f.chatID, thread).Scan(context.Background(), &ids))
	return ids
}

// queuedForAgentThenRetried has dana's answer to the sub-agent queued in its
// mailbox while its start failed, then retried; between the retry's landed
// lookup and its send, atRetry runs (the reviewer's barrier). It returns the
// first message's id.
func (f *claimFixture) queuedForAgentThenRetried(t *testing.T, atRetry func(row string), retryErr *error) string {
	t.Helper()
	f.askAsync(t, "q", f.spawnID)
	f.sends.startErr = startFails
	require.Error(t, f.answerAs("dana", "q", sqliteAnswer))
	f.sends.startErr = nil
	written := f.written(t)
	require.Len(t, written, 1, "queued in the sub-agent's mailbox")
	require.NotNil(t, f.claim(t, "q").ClaimToken, "landed: the claim stays")
	var once sync.Once
	f.sends.setGate(func(d delivery) error {
		if d.kind == "agent" {
			once.Do(func() { atRetry(written[0]) })
		}
		return nil
	})
	*retryErr = f.answerAs("dana", "q", sqliteAnswer)
	f.sends.setGate(nil)
	return written[0]
}

// A retry to a sub-agent that has ended since its answer was queued is
// refused. The refusal does not mean the agent read it: whether the sweep
// marked the row undelivered or it is still queued, the unread copy is taken
// back and the answer goes to the main thread, once.
func TestAsyncAnswer_RetryToAnEndedAgentIsForwardedOnce(t *testing.T) {
	undelivered := core.AgentMessageStatusUndelivered
	for name, status := range map[string]*core.AgentMessageStatus{"undelivered": &undelivered, "still queued": nil} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			var err error
			first := f.queuedForAgentThenRetried(t, func(row string) { f.endAgent(t, row, status) }, &err)

			require.NoError(t, err)
			assert.Empty(t, f.mailboxOf(t, f.spawnID), "nothing left in the ended agent's mailbox")
			main := f.mailboxOf(t, f.mainID)
			require.Len(t, main, 1, "one message, on the main thread")
			assert.NotEqual(t, first, main[0], "the forwarded answer")
			assert.Len(t, f.written(t), 1)
			q := f.status(t, "q")
			assert.Equal(t, db.QuestionStatusResolved, q.Status)
			assert.Equal(t, &sqlite, q.ResponseData)
		})
	}
}

// The agent read the queued answer before it ended (the drain won the row):
// the refused retry finds it read, succeeds, and forwards nothing.
func TestAsyncAnswer_RetryRefusedAfterTheAgentReadIt(t *testing.T) {
	f := newClaimFixture(t)
	delivered := core.AgentMessageStatusDelivered
	var err error
	first := f.queuedForAgentThenRetried(t, func(row string) { f.endAgent(t, row, &delivered) }, &err)

	require.NoError(t, err)
	assert.Equal(t, []string{first}, f.written(t), "the answer the agent read, and nothing more")
	for _, d := range f.sends.attempts() {
		assert.NotEqual(t, "main", d.kind, "nothing forwarded")
	}
	assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q").Status)
}

// The forward after the unread copy was taken back fails: nothing of the
// answer is written, so the claim is released and the question is
// answerable again.
func TestAsyncAnswer_RetryForwardFailsIsAnswerableAgain(t *testing.T) {
	f := newClaimFixture(t)
	var err error
	f.queuedForAgentThenRetried(t, func(row string) {
		f.endAgent(t, row, nil)
		f.sends.mu.Lock()
		f.sends.gate = func(d delivery) error {
			if d.kind == "main" {
				return connect.NewError(connect.CodeUnavailable, errors.New("the main thread could not be reached"))
			}
			return nil
		}
		f.sends.mu.Unlock()
	}, &err)

	require.Error(t, err)
	assert.Empty(t, f.written(t), "nothing of the answer is left")
	state := f.claim(t, "q")
	assert.Equal(t, int32(db.QuestionStatusPending), state.Status)
	assert.Nil(t, state.ClaimToken, "the claim is released")

	require.NoError(t, f.answerAs(owner, "q", postgresAnswer), "answerable again")
	assert.Len(t, f.written(t), 1)
}
