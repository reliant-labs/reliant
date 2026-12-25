// Copyright (c) 2025 Reliant Labs
package questions

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// list_pending_questions and withdraw_question see an agent's own questions
// and those of every sub-agent below it, never a sibling's; only an async
// question can be withdrawn, and withdrawing takes it out of the inbox.

// questionTree is a chat whose root spawned A and B, and A spawned A1:
//
//	root ─┬─ A ── A1
//	      └─ B
type questionTree struct {
	t      *testing.T
	repo   *db.TestDB
	svc    *Service
	chatID string
	userID string
}

func newQuestionTree(t *testing.T) *questionTree {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID := "chat-question-tree"
	now := time.Now()
	// The root run's row id is the chat's workflow_id, as in production; the
	// inbox reads the root run's state through it.
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "question tree", ProjectID: "test-project", UserID: "test-user",
		State: 2, WorkflowID: &chatID, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	c := &questionTree{t: t, repo: repo, svc: NewFromRepo(repo), chatID: chatID, userID: "test-user"}
	c.thread(chatID, nil)
	c.thread("sa-a", &chatID)
	c.thread("sa-b", &chatID)
	parent := "sa-a"
	c.thread("sa-a1", &parent)

	c.ask("q-root", chatID, true)
	c.ask("q-a", "sa-a", true)
	c.ask("q-a1", "sa-a1", false) // blocking
	c.ask("q-b", "sa-b", true)
	return c
}

// thread creates a thread with one run whose row id is the thread id.
func (c *questionTree) thread(id string, parent *string) {
	c.t.Helper()
	ctx := context.Background()
	th := &db.Thread{ID: id, ChatID: c.chatID, ParentThreadID: parent, WorkflowID: &id, CreatedAt: time.Now()}
	if parent != nil {
		th.Origin, th.Status = db.ThreadOriginSpawn, db.ThreadStatusRunning
	}
	_, err := rowreads.Of(c.repo).CreateThread(ctx, th)
	require.NoError(c.t, err)
	var parentRun *string
	if parent != nil {
		parentRun = &c.chatID
	}
	require.NoError(c.t, rowreads.WorkflowsOf(c.repo).CreateWorkflow(ctx, &db.Workflow{
		ID: id, ParentID: parentRun, ChatID: c.chatID, WorkflowName: "builtin://agent",
		Thread: id, Status: core.Active(), CreatedAt: time.Now(),
	}))
}

// ask records a pending ask_user question from thread's run.
func (c *questionTree) ask(id, thread string, async bool) {
	c.t.Helper()
	metadata := `{"type":"ask_user","async":` + map[bool]string{true: "true", false: "false"}[async] + `,"questions":[{"question":"` + id + `?"}]}`
	toolCall := "call-" + id
	require.NoError(c.t, c.svc.CreateQuestion(context.Background(), &db.Question{
		ID: id, ChatID: c.chatID, WorkflowID: thread, TemporalWorkflowID: c.chatID,
		ThreadID: thread, StepID: "agent_loop", Status: db.QuestionStatusPending,
		Metadata: &metadata, ToolCallID: &toolCall, Async: async, CreatedAt: time.Now(),
	}))
}

func (c *questionTree) listFrom(thread string) []string {
	c.t.Helper()
	rows, err := c.svc.ListPendingQuestionsInThreadSubtree(context.Background(), c.chatID, thread)
	require.NoError(c.t, err)
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func (c *questionTree) status(id string) *db.Question {
	c.t.Helper()
	q, err := store.GetQuestion(context.Background(), c.repo.ORM(), id)
	require.NoError(c.t, err)
	require.NotNil(c.t, q)
	return q
}

func (c *questionTree) inboxQuestionKeys() map[string]int32 {
	c.t.Helper()
	items, err := store.ListInboxPending(context.Background(), c.repo.ORM(), c.userID)
	require.NoError(c.t, err)
	keys := map[string]int32{}
	for _, it := range items {
		if it.ChatID == c.chatID && it.Kind == 2 {
			keys[it.ItemKey] = it.Int1
		}
	}
	return keys
}

// inboxRefetches counts the inbox refetches on the user's update stream.
func (c *questionTree) inboxRefetches() int {
	c.t.Helper()
	updates, err := store.UserUpdatesSince(context.Background(), c.repo.ORM(), c.userID, 0, 1000)
	require.NoError(c.t, err)
	n := 0
	for _, u := range updates {
		var data core.RefetchData
		if u.UpdateType == reliantv1.UserUpdateType_USER_UPDATE_TYPE_REFETCH && json.Unmarshal(u.Data, &data) == nil && data.Type == core.RefetchInbox {
			n++
		}
	}
	return n
}

func TestPendingQuestionsInThreadSubtree_Scoping(t *testing.T) {
	t.Parallel()

	c := newQuestionTree(t)

	assert.ElementsMatch(t, []string{"q-root", "q-a", "q-a1", "q-b"}, c.listFrom(c.chatID), "the root sees the whole chat")
	assert.ElementsMatch(t, []string{"q-a", "q-a1"}, c.listFrom("sa-a"), "A sees its own and its sub-agent's, not B's")
	assert.Equal(t, []string{"q-b"}, c.listFrom("sa-b"), "B sees only its own")
	assert.Equal(t, []string{"q-a1"}, c.listFrom("sa-a1"))

	rows, err := c.svc.ListPendingQuestionsInThreadSubtree(context.Background(), c.chatID, "sa-a")
	require.NoError(t, err)
	byID := map[string]store.SubtreeQuestion{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	assert.True(t, byID["q-a"].Async)
	assert.False(t, byID["q-a1"].Async, "blocking questions are listed too")
	assert.Equal(t, "sa-a1", byID["q-a1"].ThreadID)

	// Answered questions are not pending.
	require.NoError(t, c.svc.ResolveQuestion(context.Background(), "q-b", nil))
	assert.Empty(t, c.listFrom("sa-b"))

	_, err = c.svc.ListPendingQuestionsInThreadSubtree(context.Background(), c.chatID, "")
	require.Error(t, err, "a thread is required")
}

func TestWithdrawAsyncQuestion(t *testing.T) {
	t.Parallel()

	c := newQuestionTree(t)
	ctx := context.Background()

	// A sibling's question: not found, and untouched.
	outcome, err := c.svc.WithdrawAsyncQuestion(ctx, c.chatID, "sa-a", "q-b", "moot")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawNotFound, outcome)
	assert.Equal(t, db.QuestionStatusPending, c.status("q-b").Status)

	// A blocking one in the subtree: refused, untouched.
	outcome, err = c.svc.WithdrawAsyncQuestion(ctx, c.chatID, "sa-a", "q-a1", "moot")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawBlocking, outcome)
	assert.Equal(t, db.QuestionStatusPending, c.status("q-a1").Status)

	require.Contains(t, c.inboxQuestionKeys(), "q-a")
	refetchesBefore := c.inboxRefetches()

	// Its own sub-agent's async question, from the root: withdrawn.
	outcome, err = c.svc.WithdrawAsyncQuestion(ctx, c.chatID, c.chatID, "q-a", "Went with Postgres")
	require.NoError(t, err)
	assert.Equal(t, store.Withdrawn, outcome)
	q := c.status("q-a")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	require.NotNil(t, q.WithdrawnReason)
	assert.Equal(t, "Went with Postgres", *q.WithdrawnReason)
	assert.Nil(t, q.ResponseData, "withdrawn, not answered")

	assert.NotContains(t, c.inboxQuestionKeys(), "q-a", "a withdrawn question leaves the inbox")
	assert.NotContains(t, c.listFrom(c.chatID), "q-a")

	// The chat's feed tells the timeline card why.
	updates, _, err := store.SnapshotUpdateHeads(ctx, c.repo.ORM(), c.chatID)
	require.NoError(t, err)
	var withdrawn map[string]interface{}
	for _, u := range updates {
		if u.UpdateType != reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_QUESTION {
			continue
		}
		var payload map[string]interface{}
		require.NoError(t, json.Unmarshal(u.Data, &payload))
		if payload["question_id"] == "q-a" {
			withdrawn = payload
		}
	}
	require.NotNil(t, withdrawn)
	assert.Equal(t, "resolved", withdrawn["status"])
	assert.Equal(t, true, withdrawn["async"])
	assert.Equal(t, "Went with Postgres", withdrawn["withdrawn_reason"])

	assert.Equal(t, refetchesBefore+1, c.inboxRefetches(), "the withdrawal tells the user's inbox to re-read")

	// Twice: nothing pending to withdraw.
	outcome, err = c.svc.WithdrawAsyncQuestion(ctx, c.chatID, c.chatID, "q-a", "again")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawNotFound, outcome)
}

// foreignChat adds a second chat, owned by another user, to the tree's
// database: a root thread with one async question, q-foreign.
func (c *questionTree) foreignChat() *questionTree {
	c.t.Helper()
	chatID := "chat-foreign"
	now := time.Now()
	require.NoError(c.t, rowreads.Of(c.repo).CreateChat(context.Background(), &db.Chat{
		ID: chatID, Title: "foreign", ProjectID: "test-project", UserID: "other-user",
		State: 2, WorkflowID: &chatID, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	f := &questionTree{t: c.t, repo: c.repo, svc: c.svc, chatID: chatID, userID: "other-user"}
	f.thread(chatID, nil)
	f.ask("q-foreign", chatID, true)
	return f
}

// A chat's agents never see or withdraw another chat's questions, whichever
// half of the (chat, thread, question) triple names the other chat.
func TestQuestionSubtreeIsolatesChats(t *testing.T) {
	t.Parallel()

	c := newQuestionTree(t)
	f := c.foreignChat()
	ctx := context.Background()

	// Listing: the other chat's thread under this chat, and this chat's
	// thread under the other chat, both see nothing.
	rows, err := c.svc.ListPendingQuestionsInThreadSubtree(ctx, c.chatID, f.chatID)
	require.NoError(t, err)
	assert.Empty(t, rows, "a foreign thread under this chat lists nothing")
	rows, err = c.svc.ListPendingQuestionsInThreadSubtree(ctx, f.chatID, "sa-a")
	require.NoError(t, err)
	assert.Empty(t, rows, "this chat's thread under the foreign chat lists nothing")
	assert.NotContains(t, c.listFrom(c.chatID), "q-foreign", "the root sees only its own chat")
	assert.Equal(t, []string{"q-foreign"}, f.listFrom(f.chatID))

	ownRefetches, foreignRefetches := c.inboxRefetches(), f.inboxRefetches()

	// Withdrawing: a foreign question from this chat's root, and this chat's
	// question from the foreign root, are both not found and untouched.
	outcome, err := c.svc.WithdrawAsyncQuestion(ctx, c.chatID, c.chatID, "q-foreign", "moot")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawNotFound, outcome)
	assert.Equal(t, db.QuestionStatusPending, f.status("q-foreign").Status)
	assert.Nil(t, f.status("q-foreign").WithdrawnReason)

	outcome, err = c.svc.WithdrawAsyncQuestion(ctx, f.chatID, f.chatID, "q-a", "moot")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawNotFound, outcome)
	assert.Equal(t, db.QuestionStatusPending, c.status("q-a").Status)

	// A mismatched pair (the foreign chat with this chat's thread) is no key either.
	outcome, err = c.svc.WithdrawAsyncQuestion(ctx, f.chatID, "sa-a", "q-a", "moot")
	require.NoError(t, err)
	assert.Equal(t, store.WithdrawNotFound, outcome)
	assert.Equal(t, db.QuestionStatusPending, c.status("q-a").Status)

	// Nothing was announced to either user, and this user's inbox keeps q-a.
	assert.Equal(t, ownRefetches, c.inboxRefetches())
	assert.Equal(t, foreignRefetches, f.inboxRefetches())
	assert.Contains(t, c.inboxQuestionKeys(), "q-a")
}
