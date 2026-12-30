// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// A thread's messages and their blocks read back through the reads the
// facade gave up: by id, by thread, by window and in batches, counted the
// same ways, with the latest turn deciding whether the thread awaits a reply.
func TestMessageRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	now := time.Now().UTC()

	chatID, thread, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	cwID := chatID + ":" + thread + ":0"
	require.NoError(t, store.InsertChat(ctx, repo.ORM(), &db.Chat{ID: chatID, Title: "t", ProjectID: "test-project", UserID: "test-user", CreatedAt: now, UpdatedAt: now}))
	for _, id := range []string{thread, other} {
		_, err := store.InsertThread(ctx, repo.ORM(), &db.Thread{ID: id, ChatID: chatID, CreatedAt: now})
		require.NoError(t, err)
	}
	_, err := store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: cwID, ThreadID: thread, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: chatID + ":" + other + ":0", ThreadID: other, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)

	tokens := 1200
	write := func(threadID, cw string, role reliantv1.MessageRole, tokenCount *int) *db.Message {
		msg := &db.Message{ID: uuid.NewString(), ChatID: chatID, ThreadID: threadID, ContextWindowID: cw, Role: role, TokenCount: tokenCount, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, messagewrite.Over(repo).CreateNumberedMessage(ctx, msg))
		return msg
	}
	user := write(thread, cwID, reliantv1.MessageRole_MESSAGE_ROLE_USER, nil)
	reply := write(thread, cwID, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, &tokens)
	write(other, chatID+":"+other+":0", reliantv1.MessageRole_MESSAGE_ROLE_USER, nil)
	block := &db.MessageContentBlock{ID: uuid.NewString(), MessageID: reply.ID, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL, ToolCallID: ptr("call-1"), CreatedAt: now, UpdatedAt: now}
	require.NoError(t, messagewrite.Over(repo).CreateContentBlock(ctx, block))

	got, err := r.GetMessage(ctx, reply.ID)
	require.NoError(t, err)
	require.Equal(t, thread, got.ThreadID)
	latest, err := r.GetLatestMessageInThread(ctx, thread)
	require.NoError(t, err)
	require.Equal(t, reply.ID, latest.ID)
	withTokens, err := r.GetLatestMessageWithTokensInThread(ctx, thread, 0)
	require.NoError(t, err)
	require.Equal(t, reply.ID, withTokens.ID)

	listed, err := r.ListMessages(ctx, chatID, db.MessageListOptions{Thread: &thread})
	require.NoError(t, err)
	require.Len(t, listed, 2)
	byIDs, err := r.ListMessagesByIDs(ctx, []string{user.ID, reply.ID})
	require.NoError(t, err)
	require.Len(t, byIDs, 2)
	inWindow, err := r.GetMessagesByContextWindow(ctx, cwID, &user.Ordinal)
	require.NoError(t, err)
	require.Len(t, inWindow, 1, "maxOrdinal bounds the window's messages")
	require.Equal(t, user.ID, inWindow[0].ID)

	for name, count := range map[string]func() (int, error){
		"chat":           func() (int, error) { return r.CountMessagesInChat(ctx, chatID) },
		"outside thread": func() (int, error) { return r.CountMessagesInChatOutsideThread(ctx, chatID, other) },
		"thread":         func() (int, error) { return r.CountMessagesInThread(ctx, thread) },
		"effective":      func() (int, error) { return r.GetEffectiveMessageCount(ctx, chatID, thread) },
		"window":         func() (int, error) { return r.CountMessagesByContextWindow(ctx, cwID) },
	} {
		n, err := count()
		require.NoError(t, err, name)
		want := 2
		if name == "chat" {
			want = 3
		}
		require.Equal(t, want, n, name)
	}
	n, err := r.CountMessagesByContextWindowUpToSeq(ctx, cwID, user.Seq)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	for except, want := range map[string]int64{"": reply.Seq, reply.ID: user.Seq, user.ID: reply.Seq} {
		seq, err := r.HighestMessageSeqInThread(ctx, thread, except)
		require.NoError(t, err)
		require.Equal(t, want, seq, "without %q", except)
	}
	seq, err := r.HighestMessageSeqInThread(ctx, "no-such-thread", "")
	require.NoError(t, err)
	require.EqualValues(t, -1, seq)

	found, err := r.GetContentBlockByToolCallID(ctx, "call-1")
	require.NoError(t, err)
	require.Equal(t, block.ID, found.ID)
	blocks, err := r.ListContentBlocks(ctx, reply.ID)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	blocks, err = r.ListContentBlocksForMessages(ctx, []string{user.ID, reply.ID})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	blocks, err = r.ListContentBlocksByIDs(ctx, []string{block.ID})
	require.NoError(t, err)
	require.Len(t, blocks, 1)

	usage, err := r.GetContextUsage(ctx, chatID, thread)
	require.NoError(t, err)
	require.EqualValues(t, tokens, usage.ThreadTokenCount)
	count, err := r.GetThreadTokenCount(ctx, thread, nil)
	require.NoError(t, err)
	require.EqualValues(t, tokens, count)
}

// A missing message or tool-call block is NotFound, an empty id is refused
// before any query as the facade refused it, none asked is none answered, and
// a handle with no database fails every read.
func TestMessageReadGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, err := r.GetMessage(ctx, "no-such-message")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)
	_, err = r.GetContentBlockByToolCallID(ctx, "no-such-call")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)

	_, err = r.GetMessage(ctx, "")
	require.EqualError(t, err, "message ID cannot be empty")
	_, err = r.ListMessages(ctx, "", db.MessageListOptions{})
	require.EqualError(t, err, "chat ID cannot be empty")
	_, err = r.CountMessagesInChatOutsideThread(ctx, "c", "")
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = r.CountMessagesByContextWindow(ctx, "")
	require.EqualError(t, err, "context window ID cannot be empty")
	_, err = r.GetEffectiveMessageCount(ctx, "c", "")
	require.EqualError(t, err, "thread cannot be empty")
	_, err = r.ListTranscriptSiblingMessagesInRange(ctx, "c", "", 0, nil, 0)
	require.EqualError(t, err, "main thread ID cannot be empty")
	_, err = r.GetContentBlockByToolCallID(ctx, "")
	require.EqualError(t, err, "tool call ID cannot be empty")
	_, err = r.GetContextUsage(ctx, "c", "")
	require.EqualError(t, err, "thread cannot be empty")
	_, err = r.GetMessagesByContextWindow(ctx, "", nil)
	require.EqualError(t, err, "failed to get context window: context window ID cannot be empty")

	blocks, err := Reads{}.ListContentBlocksForMessages(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, blocks)

	_, err = Reads{}.GetMessage(ctx, "m")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.CountMessagesInThread(ctx, "t")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetContextUsage(ctx, "c", "t")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetThreadTokenCount(ctx, "t", nil)
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetMessagesByContextWindow(ctx, "cw", nil)
	require.ErrorIs(t, err, ErrNoDatabase)
}

func ptr[T any](v T) *T { return &v }
