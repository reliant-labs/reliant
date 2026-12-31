// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/reconciliation"
)

type publishedChats struct{ ids []string }

func (*publishedChats) PublishUser(*core.UserUpdate) {}
func (p *publishedChats) PublishChat(chatID string, _ int64, _ core.ChatUpdate) {
	p.ids = append(p.ids, chatID)
}

// The reconciler's sweep of mail nothing will read tells the chat's clients:
// the store alone satisfies the same role, and says nothing.
func TestTheReconcilersOrphanedMailIsAnnounced(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Now().UTC()
	chatID, member := uuid.NewString(), "member-dana"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "mail", ProjectID: "test-project", UserID: "test-user", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, Status: db.ThreadStatusCompleted, CreatedAt: now})
	require.NoError(t, err)
	id := uuid.NewString()
	require.NoError(t, store.EnqueueAgentMessage(ctx, repo.ORM(), &db.AgentMessage{
		ID: id, ChatID: chatID, FromThreadID: chatID, ToThreadID: chatID, Kind: core.AgentMessageKindHumanMessage,
		Body: "hello", Status: core.AgentMessageStatusQueued, CreatedAt: now, AuthorUserID: &member,
	}))

	published := &publishedChats{}
	var orphans reconciliation.Orphans = newOrphanedMail(repo.ORM(), published)
	threads, err := orphans.ListThreadsWithOrphanedAgentMessages(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{chatID}, threads)
	n, err := orphans.MarkQueuedAgentMessagesUndeliveredForThread(ctx, chatID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.Equal(t, []string{chatID}, published.ids)
	row, err := store.GetAgentMessage(ctx, repo.ORM(), id)
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusUndelivered, row.Status)
}
