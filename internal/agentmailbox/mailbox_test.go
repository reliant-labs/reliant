// Copyright (c) 2025 Reliant Labs
package agentmailbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

func seedThreads(t *testing.T, repo *db.TestDB, ctx context.Context) (chatID, parentThreadID, childThreadID string) {
	t.Helper()
	now := time.Now().UTC()
	chatID = uuid.New().String()
	parentThreadID = chatID
	childThreadID = uuid.New().String()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "mailbox", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: parentThreadID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: childThreadID, ChatID: chatID, ParentThreadID: &parentThreadID, CreatedAt: now})
	require.NoError(t, err)
	return chatID, parentThreadID, childThreadID
}

// refetches counts the chat-scoped "agent_mailbox" refetches the chat's update
// stream carries.
func refetches(t *testing.T, repo *db.TestDB, ctx context.Context, chatID string) int {
	t.Helper()
	updates, err := chatupdates.Over(repo).GetUpdatesSince(ctx, chatID, 0, 1000)
	require.NoError(t, err)
	n := 0
	for _, u := range updates {
		if u.UpdateType != db.UpdateTypeRefetch {
			continue
		}
		var data db.RefetchData
		require.NoError(t, json.Unmarshal(u.Data, &data))
		if data.Type == db.RefetchAgentMailbox {
			n++
		}
	}
	return n
}

// Every enqueue announces itself on the chat's update stream, so the pending-
// queue strip re-reads the mailbox on the event instead of polling it every
// few seconds. Enqueue paths that wrote nothing stay silent.
func TestMailbox_AnnouncesEveryEnqueueThatWrote(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID, parentThreadID, childThreadID := seedThreads(t, repo, ctx)
	now := time.Now().UTC()
	ams := store.NewAgentMessageExtStore(repo.ORM())
	mb := New(Deps{Store: ams, Announcer: chatupdates.Over(repo)})

	require.Equal(t, 0, refetches(t, repo, ctx, chatID))

	// A peer/human message.
	require.NoError(t, mb.EnqueueAgentMessage(ctx, &db.AgentMessage{
		ID: uuid.New().String(), ChatID: chatID, FromThreadID: childThreadID, ToThreadID: parentThreadID,
		Kind: core.AgentMessageKindMessage, Body: "hello", Status: core.AgentMessageStatusQueued, CreatedAt: now,
	}))
	assert.Equal(t, 1, refetches(t, repo, ctx, chatID))

	// A repeat of a human send that names its row announces nothing the second time.
	once := &db.AgentMessage{
		ID: uuid.New().String(), ChatID: chatID, FromThreadID: childThreadID, ToThreadID: parentThreadID,
		Kind: core.AgentMessageKindHumanMessage, Body: "again", Status: core.AgentMessageStatusQueued, CreatedAt: now,
	}
	inserted, err := mb.EnqueueAgentMessageOnce(ctx, once)
	require.NoError(t, err)
	require.True(t, inserted)
	assert.Equal(t, 2, refetches(t, repo, ctx, chatID))
	inserted, err = mb.EnqueueAgentMessageOnce(ctx, once)
	require.NoError(t, err)
	require.False(t, inserted)
	assert.Equal(t, 2, refetches(t, repo, ctx, chatID))

	// A spawn's terminal report.
	toolCallID := "call-" + uuid.New().String()
	report := &db.AgentMessage{
		ID: uuid.New().String(), ChatID: chatID, FromThreadID: childThreadID, ToThreadID: parentThreadID,
		Kind: core.AgentMessageKindCompletion, Body: "done", ToolCallID: &toolCallID,
		Status: core.AgentMessageStatusQueued, CreatedAt: now,
	}
	outcome, err := mb.EnqueueSpawnReport(ctx, report)
	require.NoError(t, err)
	require.Equal(t, core.SpawnReportInserted, outcome)
	assert.Equal(t, 3, refetches(t, repo, ctx, chatID))

	// The same report again changes nothing, so it announces nothing.
	report.ID = uuid.New().String()
	outcome, err = mb.EnqueueSpawnReport(ctx, report)
	require.NoError(t, err)
	require.Equal(t, core.SpawnReportAlreadyReported, outcome)
	assert.Equal(t, 3, refetches(t, repo, ctx, chatID))

	// Nor does a reconciler placeholder for a spawn that already reported.
	inserted, err = mb.EnqueueAgentMessageIfAbsent(ctx, &db.AgentMessage{
		ID: uuid.New().String(), ChatID: chatID, FromThreadID: childThreadID, ToThreadID: parentThreadID,
		Kind: core.AgentMessageKindFailed, Body: "synthesized", ToolCallID: &toolCallID, Synthesized: true,
		Status: core.AgentMessageStatusQueued, CreatedAt: now,
	})
	require.NoError(t, err)
	require.False(t, inserted)
	assert.Equal(t, 3, refetches(t, repo, ctx, chatID))
}

func TestMailbox_RefusesAnIncompleteMessage(t *testing.T) {
	t.Parallel()

	mb := New(Deps{Store: &MockStore{}, Announcer: &MockAnnouncer{}})
	ctx := context.Background()

	assert.Error(t, mb.EnqueueAgentMessage(ctx, nil))
	assert.Error(t, mb.EnqueueAgentMessage(ctx, &db.AgentMessage{ChatID: "c", FromThreadID: "a", ToThreadID: "b"}), "no id")
	assert.Error(t, mb.EnqueueAgentMessage(ctx, &db.AgentMessage{ID: "m", FromThreadID: "a", ToThreadID: "b"}), "no chat")
	_, err := mb.EnqueueAgentMessageIfAbsent(ctx, &db.AgentMessage{ID: "m", ChatID: "c", FromThreadID: "a", ToThreadID: "b", Kind: core.AgentMessageKindMessage})
	assert.Error(t, err, "a placeholder is a terminal kind with a tool call id")
	_, err = mb.EnqueueSpawnReport(ctx, &db.AgentMessage{ID: "m", ChatID: "c", FromThreadID: "a", ToThreadID: "b", Kind: core.AgentMessageKindCompletion})
	assert.Error(t, err, "a report names its tool call")
}

// statusOnAnnounce publishes chat updates by reading the row they are about,
// on a connection of its own: what a client told to re-read would find.
type statusOnAnnounce struct {
	t    *testing.T
	repo *db.TestDB
	id   string
	seen []string
}

func (p *statusOnAnnounce) PublishUser(*core.UserUpdate) {}

func (p *statusOnAnnounce) PublishChat(string, int64, core.ChatUpdate) {
	row, err := store.GetAgentMessage(context.Background(), p.repo.ORM(), p.id)
	require.NoError(p.t, err)
	switch {
	case row == nil:
		p.seen = append(p.seen, "gone")
	case row.Status == core.AgentMessageStatusQueued:
		p.seen = append(p.seen, "queued")
	case row.Status == core.AgentMessageStatusUndelivered:
		p.seen = append(p.seen, "undelivered")
	}
}

// A message nothing will read is announced once, after the change committed,
// so the read it causes finds it; a change rolled back is never announced.
func TestMailbox_AnnouncesUnreadMessagesAfterTheCommit(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID, parent, child := seedThreads(t, repo, ctx)
	member, hidden := "member-dana", int32(4)

	enqueue := func(t *testing.T, author *string, style *int32) (*Mailbox, *statusOnAnnounce) {
		t.Helper()
		id := uuid.NewString()
		require.NoError(t, store.EnqueueAgentMessage(ctx, repo.ORM(), &db.AgentMessage{
			ID: id, ChatID: chatID, FromThreadID: parent, ToThreadID: child, Kind: core.AgentMessageKindHumanMessage,
			Body: "hello", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(), AuthorUserID: author, DisplayStyle: style,
		}))
		p := &statusOnAnnounce{t: t, repo: repo, id: id}
		return New(Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.NewFromORM(repo.ORM(), repo, p)}), p
	}

	t.Run("a thread that ended", func(t *testing.T) {
		m, p := enqueue(t, &member, nil)
		n, err := m.MarkQueuedAgentMessagesUndeliveredForThread(ctx, child)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		assert.Equal(t, []string{"undelivered"}, p.seen)

		n, err = m.MarkQueuedAgentMessagesUndeliveredForThread(ctx, child)
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.Len(t, p.seen, 1, "nothing changed, so nothing is said")
	})
	t.Run("a thread that ended, inside a transaction", func(t *testing.T) {
		m, p := enqueue(t, &member, nil)
		require.NoError(t, repo.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
			_, err := m.MarkQueuedAgentMessagesUndeliveredForThread(tx, child)
			assert.Empty(t, p.seen, "not before the commit")
			return err
		}))
		assert.Equal(t, []string{"undelivered"}, p.seen)
	})
	t.Run("rolled back", func(t *testing.T) {
		m, p := enqueue(t, &member, nil)
		undo := errors.New("undo")
		require.ErrorIs(t, repo.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
			_, err := m.WithdrawQueuedAgentMessage(tx, p.id, chatID)
			require.NoError(t, err)
			return undo
		}), undo)
		assert.Empty(t, p.seen)
	})
	t.Run("the owner withdraws a member's", func(t *testing.T) {
		m, p := enqueue(t, &member, nil)
		withdrawn, err := m.WithdrawQueuedAgentMessage(ctx, p.id, chatID)
		require.NoError(t, err)
		assert.True(t, withdrawn)
		assert.Equal(t, []string{"undelivered"}, p.seen)
	})
	t.Run("the owner withdraws any other: deleted, and silent as before", func(t *testing.T) {
		for _, tc := range []struct {
			author *string
			style  *int32
		}{{nil, nil}, {&member, &hidden}} {
			m, p := enqueue(t, tc.author, tc.style)
			withdrawn, err := m.WithdrawQueuedAgentMessage(ctx, p.id, chatID)
			require.NoError(t, err)
			assert.True(t, withdrawn)
			assert.Empty(t, p.seen)
			row, err := store.GetAgentMessage(ctx, repo.ORM(), p.id)
			require.NoError(t, err)
			assert.Nil(t, row)
		}
	})
	t.Run("the member removes theirs", func(t *testing.T) {
		m, p := enqueue(t, &member, nil)
		_, err := m.WithdrawQueuedAgentMessage(ctx, p.id, chatID)
		require.NoError(t, err)
		removed, err := m.RemoveUndelivered(ctx, p.id, chatID, member)
		require.NoError(t, err)
		assert.True(t, removed)
		assert.Equal(t, []string{"undelivered", "gone"}, p.seen)
	})
}

// Marking tells the chat's clients, once: only the messages named, still queued
// for that thread, are marked.
func TestMailbox_MarkUndelivered(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID, parent, child := seedThreads(t, repo, ctx)
	rows := store.NewAgentMessageExtStore(repo.ORM())
	mb := New(Deps{Store: rows, Announcer: chatupdates.Over(repo)})
	for id, to := range map[string]string{"named": parent, "left-out": parent, "other-thread": child} {
		require.NoError(t, rows.EnqueueAgentMessage(ctx, &db.AgentMessage{ID: id, ChatID: chatID, FromThreadID: child, ToThreadID: to,
			Kind: core.AgentMessageKindRunMessage, Body: "b", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now()}))
	}

	for _, want := range []int64{1, 0} {
		marked, err := mb.MarkUndelivered(ctx, chatID, parent, []string{"named", "other-thread"})
		require.NoError(t, err)
		assert.Equal(t, want, marked)
		assert.Equal(t, 1, refetches(t, repo, ctx, chatID))
	}
	for id, want := range map[string]core.AgentMessageStatus{
		"named": core.AgentMessageStatusUndelivered, "left-out": core.AgentMessageStatusQueued, "other-thread": core.AgentMessageStatusQueued,
	} {
		row, err := rows.GetAgentMessage(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, row.Status, id)
	}
	marked, err := mb.MarkUndelivered(ctx, chatID, parent, nil)
	require.NoError(t, err)
	assert.Zero(t, marked)
}
