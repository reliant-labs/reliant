// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

func newQuestionAsyncActivity(h *IdempotencyTestHelper) *QuestionAsyncActivity {
	return NewQuestionAsyncActivity(QuestionAsyncDeps{
		Store:      rowreads.WithRepo(h.Repo()),
		Writer:     questions.NewFromRepo(h.Repo()),
		Questions:  store.NewQuestionExtStore(h.Repo().ORM()),
		Dismissals: store.NewInboxDismissalExtStore(h.Repo().ORM()),
	})
}

func runQuestionAsync(t *testing.T, f *runEventFixture, a *QuestionAsyncActivity, chatID string, in QuestionAsyncInput) QuestionAsyncOutput {
	t.Helper()
	in.ChatID, in.WorkflowID, in.TemporalWorkflowID, in.ThreadID = chatID, chatID, chatID, chatID
	if in.StepID == "" {
		in.StepID = "ask"
	}
	var out QuestionAsyncOutput
	require.NoError(t, f.h.ExecuteActivity(a.Execute, in, &out))
	return out
}

// A keyed ask is one question per owner across runs: a later run (another
// chat) asking with the key creates nothing and reads the same question, and
// get, an answer and a withdraw all go through the key.
func TestQuestionAsync_KeyDedupesAcrossChatsOfOneOwner(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, true)
	ctx := context.Background()
	laterChat := uuid.NewString()
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateChat(ctx, &db.Chat{ID: laterChat, ProjectID: f.project, UserID: f.userID}))
	a := newQuestionAsyncActivity(f.h)
	const key = "pr:reliant-labs/forge#123@abc:review"
	metadata := `{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve"},{"label":"Fix"},{"label":"Close"}]}]}`

	none := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeGet})
	assert.Equal(t, QuestionAsyncOutput{Status: AsyncQuestionStatusNone}, none)

	first := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Metadata: metadata})
	assert.Equal(t, AsyncQuestionStatusPending, first.Status)
	require.NotEmpty(t, first.QuestionID)

	again := runQuestionAsync(t, f, a, laterChat, QuestionAsyncInput{Key: key, Metadata: metadata, Mode: AsyncQuestionModeAsk})
	assert.Equal(t, first.QuestionID, again.QuestionID, "a later run's ask reads the question; it asks nothing new")
	all, err := store.NewQuestionExtStore(f.h.Repo().ORM()).ListQuestionsByChat(ctx, laterChat)
	require.NoError(t, err)
	assert.Empty(t, all)

	q, err := store.NewQuestionExtStore(f.h.Repo().ORM()).GetQuestion(ctx, first.QuestionID)
	require.NoError(t, err)
	assert.True(t, q.Async)
	assert.True(t, q.RecordAnswerOnly)
	assert.Equal(t, f.userID, *q.OwnerID)
	assert.Empty(t, f.events(t), "an async question blocks no run")

	answer := `{"answers":[{"question":"Merge it?","selected":["Approve"],"freetext":""}]}`
	ok, err := questions.NewFromRepo(f.h.Repo()).AnswerQuestion(ctx, first.QuestionID, &answer, "reviewer-1")
	require.NoError(t, err)
	require.True(t, ok)

	got := runQuestionAsync(t, f, a, laterChat, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeGet})
	assert.Equal(t, AsyncQuestionStatusAnswered, got.Status)
	assert.Equal(t, answer, got.ResponseData)
	assert.Equal(t, "reviewer-1", got.AnsweredBy)
	_, err = time.Parse(time.RFC3339, got.AnsweredAt)
	require.NoError(t, err)

	// Withdrawing an answered question keeps the answer.
	kept := runQuestionAsync(t, f, a, laterChat, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeWithdraw, WithdrawReason: "moot"})
	assert.Equal(t, AsyncQuestionStatusAnswered, kept.Status)
}

func TestQuestionAsync_WithdrawThePendingKeyedQuestion(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	const key = "pr:reliant-labs/forge#9@old:review"

	absent := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeWithdraw})
	assert.Equal(t, AsyncQuestionStatusNone, absent.Status)

	asked := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Metadata: `{"type":"ask_user","questions":[{"question":"?"}]}`})
	out := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeWithdraw, WithdrawReason: "The head moved."})
	assert.Equal(t, asked.QuestionID, out.QuestionID)
	assert.Equal(t, AsyncQuestionStatusWithdrawn, out.Status)
	assert.NotEmpty(t, out.AnsweredAt)

	q, err := store.NewQuestionExtStore(f.h.Repo().ORM()).GetQuestion(context.Background(), asked.QuestionID)
	require.NoError(t, err)
	assert.Equal(t, "The head moved.", *q.WithdrawnReason)

	// Re-asking under the key reports the withdrawn question; a new head is a new key.
	again := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key})
	assert.Equal(t, AsyncQuestionStatusWithdrawn, again.Status)
}

// The owner dismissing a pending question is reported beside its status, which
// stays pending: it can still be answered, and then reads as any answer does.
func TestQuestionAsync_ReportsTheOwnersDismissal(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	ctx := context.Background()
	orm := f.h.Repo().ORM()
	a := newQuestionAsyncActivity(f.h)
	const key = "pr:reliant-labs/forge#5@abc:decision"
	get := QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeGet}

	asked := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key})
	item := core.InboxQuestionItemPrefix + asked.QuestionID
	assert.False(t, runQuestionAsync(t, f, a, f.chatID, get).Dismissed)

	require.NoError(t, store.DismissInboxItems(ctx, orm, "someone-else", []string{item}, time.Now()))
	assert.False(t, runQuestionAsync(t, f, a, f.chatID, get).Dismissed, "only the owner's dismissal counts")

	require.NoError(t, store.DismissInboxItems(ctx, orm, f.userID, []string{item}, time.Now()))
	want := QuestionAsyncOutput{QuestionID: asked.QuestionID, Status: AsyncQuestionStatusPending, Dismissed: true}
	assert.Equal(t, want, runQuestionAsync(t, f, a, f.chatID, get))
	assert.Equal(t, want, runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key}), "an ask that finds it says so too")

	require.NoError(t, store.RestoreInboxItems(ctx, orm, f.userID, []string{item}))
	assert.False(t, runQuestionAsync(t, f, a, f.chatID, get).Dismissed, "put back in the Inbox")

	require.NoError(t, store.DismissInboxItems(ctx, orm, f.userID, []string{item}, time.Now()))
	answer := `{"answers":[{"question":"?","selected":["Yes"],"freetext":""}]}`
	ok, err := questions.NewFromRepo(f.h.Repo()).AnswerQuestion(ctx, asked.QuestionID, &answer, f.userID)
	require.NoError(t, err)
	require.True(t, ok)
	got := runQuestionAsync(t, f, a, f.chatID, get)
	assert.Equal(t, AsyncQuestionStatusAnswered, got.Status, "dismissed, then answered: answered")
	assert.Equal(t, answer, got.ResponseData)
	assert.False(t, got.Dismissed)
}

func TestQuestionAsync_AWithdrawnQuestionIsNotDismissed(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	const key = "pr:reliant-labs/forge#6@abc:decision"
	asked := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key})
	require.NoError(t, store.DismissInboxItems(context.Background(), f.h.Repo().ORM(), f.userID, []string{core.InboxQuestionItemPrefix + asked.QuestionID}, time.Now()))
	out := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, Mode: AsyncQuestionModeWithdraw})
	assert.Equal(t, AsyncQuestionStatusWithdrawn, out.Status)
	assert.False(t, out.Dismissed)
}

// An unkeyed async ask is idempotent per step: a retried activity reports
// the question the first attempt posted.
func TestQuestionAsync_UnkeyedAskIsIdempotentPerStep(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	first := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{StepID: "notify"})
	second := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{StepID: "notify"})
	assert.Equal(t, first.QuestionID, second.QuestionID)
	assert.Equal(t, AsyncQuestionStatusPending, second.Status)
}

func TestValidateAsyncQuestionArgs(t *testing.T) {
	t.Parallel()
	require.NoError(t, ValidateAsyncQuestionArgs("", ""))
	require.NoError(t, ValidateAsyncQuestionArgs("ask", ""))
	require.NoError(t, ValidateAsyncQuestionArgs("get", "k"))
	require.Error(t, ValidateAsyncQuestionArgs("get", ""))
	require.Error(t, ValidateAsyncQuestionArgs("withdraw", ""))
	require.Error(t, ValidateAsyncQuestionArgs("delete", "k"))
	long := make([]byte, MaxAsyncQuestionKeyLen+1)
	for i := range long {
		long[i] = 'k'
	}
	require.Error(t, ValidateAsyncQuestionArgs("ask", string(long)))
}

// An app answers for its end user under its own user, who owns the chat. That
// answer is the end user's: no mode may report it as the owner's.
func TestQuestionAsync_AnEndUsersAnswerIsNotTheOwners(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	ctx := context.Background()
	orm := f.h.Repo().ORM()
	a := newQuestionAsyncActivity(f.h)
	endUser := "eu-" + uuid.NewString()
	_, err := orm.Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?0, 'org-1', 'cust-1')`, endUser).Exec(ctx)
	require.NoError(t, err)
	endUserChat := uuid.NewString()
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateChat(ctx, &db.Chat{ID: endUserChat, ProjectID: f.project, UserID: f.userID, EndUserID: &endUser}))

	for name, tc := range map[string]struct {
		chatID string
		want   bool
	}{
		"end-user": {endUserChat, false},
		"own":      {f.chatID, true},
	} {
		asked := runQuestionAsync(t, f, a, tc.chatID, QuestionAsyncInput{Key: name})
		answer := `{"answers":[{"question":"?","selected":["Yes"],"freetext":""}]}`
		ok, err := questions.NewFromRepo(f.h.Repo()).AnswerQuestion(ctx, asked.QuestionID, &answer, f.userID)
		require.NoError(t, err)
		require.True(t, ok)
		// Read from the owner's own chat: whose answer it is depends on where it was asked.
		for _, mode := range []string{AsyncQuestionModeGet, AsyncQuestionModeAsk, AsyncQuestionModeWithdraw} {
			got := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: name, Mode: mode})
			assert.Equal(t, AsyncQuestionStatusAnswered, got.Status, "%s %s", name, mode)
			assert.Equal(t, tc.want, got.AnsweredByOwner, "%s %s", name, mode)
		}
	}
}

func TestAsyncQuestionState_AnsweredByFallsBackToTheOwner(t *testing.T) {
	t.Parallel()
	owner := "owner-1"
	at := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	out := AsyncQuestionState(&db.Question{ID: "q", Status: db.QuestionStatusResolved, OwnerID: &owner, ResolvedAt: &at})
	assert.Equal(t, QuestionAsyncOutput{QuestionID: "q", Status: AsyncQuestionStatusAnswered, AnsweredBy: owner, AnsweredByOwner: true, AnsweredAt: "2026-11-29T20:00:00Z"}, out)
}

func TestAsyncQuestionState_AnsweredByOwner(t *testing.T) {
	t.Parallel()
	owner, sameOwner, member := "owner-1", "owner-1", "member-1"
	for name, tc := range map[string]struct {
		q    db.Question
		want bool
	}{
		"the owner by fallback": {db.Question{Status: db.QuestionStatusResolved, OwnerID: &owner}, true},
		"the owner by id":       {db.Question{Status: db.QuestionStatusResolved, OwnerID: &owner, AnsweredBy: &sameOwner}, true},
		"a member":              {db.Question{Status: db.QuestionStatusResolved, OwnerID: &owner, AnsweredBy: &member}, false},
		"no owner on the row":   {db.Question{Status: db.QuestionStatusResolved, AnsweredBy: &member}, false},
		"nobody on the row":     {db.Question{Status: db.QuestionStatusResolved}, false},
		"pending":               {db.Question{Status: db.QuestionStatusPending, OwnerID: &owner}, false},
		"withdrawn":             {db.Question{Status: db.QuestionStatusResolved, OwnerID: &owner, WithdrawnReason: &member}, false},
	} {
		assert.Equal(t, tc.want, AsyncQuestionState(&tc.q).AnsweredByOwner, name)
	}
}

// blindFirstLookup misses on its first by-key lookup, as an ask does that
// read before a concurrent run's insert committed.
type blindFirstLookup struct {
	AsyncQuestionReader
	looked bool
}

func (b *blindFirstLookup) GetQuestionByOwnerKey(ctx context.Context, ownerID, key string) (*db.Question, error) {
	if !b.looked {
		b.looked = true
		return nil, nil
	}
	return b.AsyncQuestionReader.GetQuestionByOwnerKey(ctx, ownerID, key)
}

// Two asks with one key racing yield one question: the loser's insert fails
// on the (owner_id, dedupe_key) index and it reports the winner's question.
func TestQuestionAsync_ConcurrentAsksWithOneKeyYieldOneQuestion(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	const key = "pr:reliant-labs/forge#7@abc:review"
	winner := runQuestionAsync(t, f, newQuestionAsyncActivity(f.h), f.chatID, QuestionAsyncInput{Key: key})

	loser := NewQuestionAsyncActivity(QuestionAsyncDeps{
		Store:      rowreads.WithRepo(f.h.Repo()),
		Writer:     questions.NewFromRepo(f.h.Repo()),
		Questions:  &blindFirstLookup{AsyncQuestionReader: store.NewQuestionExtStore(f.h.Repo().ORM())},
		Dismissals: store.NewInboxDismissalExtStore(f.h.Repo().ORM()),
	})
	out := runQuestionAsync(t, f, loser, f.chatID, QuestionAsyncInput{Key: key, StepID: "ask-again"})
	assert.Equal(t, winner.QuestionID, out.QuestionID)
	assert.Equal(t, AsyncQuestionStatusPending, out.Status)

	all, err := store.NewQuestionExtStore(f.h.Repo().ORM()).ListQuestionsByChat(context.Background(), f.chatID)
	require.NoError(t, err)
	assert.Len(t, all, 1)
}

// on_answer: continue posts a question whose answer is delivered, not only
// recorded, and every state reports the card as posted, preview verbatim.
func TestQuestionAsync_ContinuePostsADeliveredQuestionAndReportsItsCard(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	const preview = "--- a/x\n+++ b/x\n\n  indented **not bold** <b>&amp;</b>"
	raw, err := json.Marshal(map[string]any{"type": "ask_user", "questions": []any{
		map[string]any{"question": "Apply it?", "allow_multiple": true, "options": []any{
			map[string]any{"label": "Apply", "description": "writes the file", "preview": preview},
			map[string]any{"label": "Skip"},
		}},
	}})
	require.NoError(t, err)
	cards := []AsyncQuestionCard{{Question: "Apply it?", AllowMultiple: true, Options: []AsyncQuestionOption{
		{Label: "Apply", Description: "writes the file", Preview: preview},
		{Label: "Skip"},
	}}}

	asked := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: "k", Metadata: string(raw), OnAnswer: AsyncQuestionOnAnswerContinue})
	assert.Equal(t, cards, asked.Questions)
	got := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: "k", Mode: AsyncQuestionModeGet})
	assert.Equal(t, cards, got.Questions)

	questionRows := store.NewQuestionExtStore(f.h.Repo().ORM())
	q, err := questionRows.GetQuestion(context.Background(), asked.QuestionID)
	require.NoError(t, err)
	assert.False(t, q.RecordAnswerOnly)

	// Unkeyed and continuing, a retried step still finds its own question.
	in := QuestionAsyncInput{StepID: "unkeyed", OnAnswer: AsyncQuestionOnAnswerContinue}
	first := runQuestionAsync(t, f, a, f.chatID, in)
	assert.Equal(t, first.QuestionID, runQuestionAsync(t, f, a, f.chatID, in).QuestionID)

	recorded := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: "r", OnAnswer: AsyncQuestionOnAnswerRecord})
	r, err := questionRows.GetQuestion(context.Background(), recorded.QuestionID)
	require.NoError(t, err)
	assert.True(t, r.RecordAnswerOnly)
}

// Who the asking run acted as is kept with the question. A worker that sends
// nothing leaves it unknown, which an empty one, the owner's, is not.
func TestQuestionAsync_KeepsWhoAsked(t *testing.T) {
	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	text := func(s string) *string { return &s }
	for key, want := range map[string]struct{ identity, automation *string }{
		"bot":   {text("app"), text("nightly")},
		"owner": {text(""), text("")},
		"older": {},
	} {
		asked := runQuestionAsync(t, f, a, f.chatID, QuestionAsyncInput{Key: key, OnAnswer: AsyncQuestionOnAnswerContinue,
			ActingIdentity: want.identity, Automation: want.automation})
		q, err := store.NewQuestionExtStore(f.h.Repo().ORM()).GetQuestion(context.Background(), asked.QuestionID)
		require.NoError(t, err)
		assert.Equal(t, want.identity, q.ActingIdentity, key)
		assert.Equal(t, want.automation, q.Automation, key)
	}
}
