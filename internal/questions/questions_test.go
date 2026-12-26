package questions

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

type fakeStore struct {
	// The async answer claim's queries, which these tests never reach
	// (the question handler's tests run them on a real database).
	store.QuestionExtStore

	inserted   []*db.Question
	resolved   []string
	byID       map[string]*db.Question
	insertErr  error
	resolveErr error
	getErr     error
	notPending bool
	answeredBy string
}

func (f *fakeStore) InsertQuestion(_ context.Context, q *db.Question) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, q)
	return nil
}

func (f *fakeStore) GetQuestion(_ context.Context, id string) (*db.Question, error) {
	return f.byID[id], f.getErr
}

func (f *fakeStore) ResolveQuestion(_ context.Context, id string, _ *string, _ time.Time) error {
	if f.resolveErr != nil {
		return f.resolveErr
	}
	f.resolved = append(f.resolved, id)
	return nil
}

func (f *fakeStore) AnswerPendingQuestion(_ context.Context, id string, _ *string, answeredBy string, _ time.Time) (bool, error) {
	if f.resolveErr != nil {
		return false, f.resolveErr
	}
	if f.notPending {
		return false, nil
	}
	f.resolved = append(f.resolved, id)
	f.answeredBy = answeredBy
	return true, nil
}

func (f *fakeStore) WithdrawPendingAsyncQuestion(_ context.Context, id string, _ string) (bool, error) {
	if f.resolveErr != nil {
		return false, f.resolveErr
	}
	if f.notPending {
		return false, nil
	}
	f.resolved = append(f.resolved, id)
	return true, nil
}

func (f *fakeStore) ListPendingQuestionsInThreadSubtree(context.Context, string, string) ([]store.SubtreeQuestion, error) {
	return nil, nil
}

func (f *fakeStore) WithdrawAsyncQuestion(context.Context, string, string, string, string) (store.WithdrawOutcome, *store.ClosedQuestion, error) {
	return store.WithdrawNotFound, nil, nil
}

// newService is New with no chat reads: only a subtree withdrawal reads one.
func newService(s Store, activity ChatActivity, updates Updates) *Service {
	return New(s, nil, activity, updates)
}

type fakeUpdates struct {
	updates []core.QuestionUpdate
	err     error
}

func (f *fakeUpdates) EmitQuestionUpdate(_ context.Context, _ string, u core.QuestionUpdate) error {
	f.updates = append(f.updates, u)
	return f.err
}

func (f *fakeUpdates) EmitUserRefetch(context.Context, string, core.RefetchType, core.RefetchOpts) error {
	return nil
}

type fakeActivity struct{ chats []string }

func (a *fakeActivity) EmitChatActivityIfChanged(_ context.Context, chatID string) error {
	a.chats = append(a.chats, chatID)
	return errors.New("announce failed") // never fails the write
}

// A created question announces its chat's activity exactly once, and an
// announcement that fails does not fail the write.
func TestCreateQuestion_AnnouncesTheChatOnce(t *testing.T) {
	t.Parallel()
	st, act := &fakeStore{}, &fakeActivity{}
	err := newService(st, act, &fakeUpdates{}).CreateQuestion(context.Background(), &db.Question{ID: "q1", ChatID: "chat-1"})
	require.NoError(t, err)
	assert.Len(t, st.inserted, 1)
	assert.Equal(t, []string{"chat-1"}, act.chats)
}

// A write that fails announces nothing: the activity has not changed.
func TestCreateQuestion_AFailedWriteAnnouncesNothing(t *testing.T) {
	t.Parallel()
	act := &fakeActivity{}
	err := newService(&fakeStore{insertErr: errors.New("boom")}, act, &fakeUpdates{}).CreateQuestion(context.Background(), &db.Question{ID: "q1", ChatID: "chat-1"})
	require.Error(t, err)
	assert.Empty(t, act.chats)
}

func TestCreateQuestion_RefusesAnEmptyOrNilQuestion(t *testing.T) {
	t.Parallel()
	svc := newService(&fakeStore{}, &fakeActivity{}, &fakeUpdates{})
	require.Error(t, svc.CreateQuestion(context.Background(), nil))
	require.Error(t, svc.CreateQuestion(context.Background(), &db.Question{ChatID: "c"}))
}

// A resolved question announces the chat it belongs to.
func TestResolveQuestion_AnnouncesTheQuestionsChat(t *testing.T) {
	t.Parallel()
	st := &fakeStore{byID: map[string]*db.Question{"q1": {ID: "q1", ChatID: "chat-1"}}}
	act := &fakeActivity{}
	require.NoError(t, newService(st, act, &fakeUpdates{}).ResolveQuestion(context.Background(), "q1", nil))
	assert.Equal(t, []string{"q1"}, st.resolved)
	assert.Equal(t, []string{"chat-1"}, act.chats)
}

// The resolve is the write; a failed read-back or announcement after it does
// not fail it, and a failed resolve announces nothing.
func TestResolveQuestion_OnlyTheResolveCanFail(t *testing.T) {
	t.Parallel()
	act := &fakeActivity{}
	require.NoError(t, newService(&fakeStore{getErr: errors.New("read failed")}, act, &fakeUpdates{}).ResolveQuestion(context.Background(), "q1", nil))
	assert.Empty(t, act.chats, "no chat known, nothing announced")

	act = &fakeActivity{}
	require.Error(t, newService(&fakeStore{resolveErr: errors.New("boom")}, act, &fakeUpdates{}).ResolveQuestion(context.Background(), "q1", nil))
	assert.Empty(t, act.chats)

	require.Error(t, newService(&fakeStore{}, &fakeActivity{}, &fakeUpdates{}).ResolveQuestion(context.Background(), "", nil))
}

// A created question is on its chat's feed as pending, with what the card
// renders; a feed that cannot take it fails the create, since the run would
// then block on a question nobody was shown.
func TestCreateQuestion_PutsThePendingQuestionOnTheFeed(t *testing.T) {
	t.Parallel()
	meta, call := `{"q":1}`, "toolu_1"
	feed := &fakeUpdates{}
	q := &db.Question{ID: "q1", ChatID: "chat-1", WorkflowID: "wf", ThreadID: "th", StepID: "st", Metadata: &meta, ToolCallID: &call, Async: true}
	require.NoError(t, newService(&fakeStore{}, &fakeActivity{}, feed).CreateQuestion(context.Background(), q))
	require.Equal(t, []core.QuestionUpdate{{QuestionID: "q1", ChatID: "chat-1", WorkflowID: "wf", ThreadID: "th", StepID: "st", Status: "pending", Metadata: meta, Async: true, ToolCallID: call}}, feed.updates)

	err := newService(&fakeStore{}, &fakeActivity{}, &fakeUpdates{err: errors.New("feed down")}).CreateQuestion(context.Background(), q)
	require.ErrorContains(t, err, "feed down")
}

// A resolved question is on the feed as resolved, async and tool call id kept
// so the timeline card settles; a feed that cannot take it does not fail the
// resolve the row already committed.
func TestResolveQuestion_PutsTheResolvedQuestionOnTheFeed(t *testing.T) {
	t.Parallel()
	call := "toolu_1"
	st := &fakeStore{byID: map[string]*db.Question{"q1": {ID: "q1", ChatID: "chat-1", ThreadID: "th", Async: true, ToolCallID: &call}}}
	feed := &fakeUpdates{}
	require.NoError(t, newService(st, &fakeActivity{}, feed).ResolveQuestion(context.Background(), "q1", nil))
	require.Equal(t, []core.QuestionUpdate{{QuestionID: "q1", ChatID: "chat-1", ThreadID: "th", Status: "resolved", Async: true, ToolCallID: call}}, feed.updates)

	require.NoError(t, newService(st, &fakeActivity{}, &fakeUpdates{err: errors.New("feed down")}).ResolveQuestion(context.Background(), "q1", nil))
}

// An answer to a pending question is recorded with who gave it and goes on
// the chat's feed; one to a question no longer pending changes nothing and
// announces nothing.
func TestAnswerQuestion_RecordsOnlyAPendingQuestion(t *testing.T) {
	st := &fakeStore{byID: map[string]*db.Question{"q1": {ID: "q1", ChatID: "chat-1"}}}
	up := &fakeUpdates{}
	ok, err := newService(st, &fakeActivity{}, up).AnswerQuestion(context.Background(), "q1", nil, "user-1")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "user-1", st.answeredBy)
	require.Len(t, up.updates, 1)
	assert.Equal(t, "resolved", up.updates[0].Status)

	st, up = &fakeStore{notPending: true}, &fakeUpdates{}
	ok, err = newService(st, &fakeActivity{}, up).AnswerQuestion(context.Background(), "q1", nil, "user-1")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, up.updates)
}

// A withdrawn question goes on the feed with its reason.
func TestWithdrawQuestion_AnnouncesTheReason(t *testing.T) {
	st := &fakeStore{byID: map[string]*db.Question{"q1": {ID: "q1", ChatID: "chat-1", Async: true}}}
	up := &fakeUpdates{}
	ok, err := newService(st, &fakeActivity{}, up).WithdrawQuestion(context.Background(), "q1", "moot")
	require.NoError(t, err)
	assert.True(t, ok)
	require.Len(t, up.updates, 1)
	assert.Equal(t, "moot", up.updates[0].WithdrawnReason)
}
