// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The message and content-block reads. Every area that resolves, shows or
// answers from a thread's transcript names these in its store role
// (threads.Repository and the handler roles beside it), so they ride with the
// by-id reads rather than in a role of their own. Each keeps the guard of the
// repository read it replaces: an empty id fails before any query.

// GetMessage reads one message; a missing row is svcerr.NotFound.
func (r Reads) GetMessage(ctx context.Context, id string) (*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("message ID cannot be empty")
	}
	msg, err := r.messages.FindMessage(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("message"), id)
	}
	return msg, nil
}

// ListMessages lists a chat's messages that opts select
// (store.ListMessages).
func (r Reads) ListMessages(ctx context.Context, chatID string, opts core.MessageListOptions) ([]*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return r.messages.ListMessages(ctx, chatID, opts)
}

// ListMessagesByIDs reads messages by id in one query; an id no row holds is
// left out.
func (r Reads) ListMessagesByIDs(ctx context.Context, ids []string) ([]*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	return r.messages.ListMessagesByIDs(ctx, ids)
}

// CountMessagesInChat returns the true message count for a chat, read from
// the trigger-maintained chat_thread_message_counts rather than counted.
func (r Reads) CountMessagesInChat(ctx context.Context, chatID string) (int, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	if chatID == "" {
		return 0, fmt.Errorf("chat ID cannot be empty")
	}
	return r.messages.CountMessagesInChat(ctx, chatID)
}

// CountMessagesInChatOutsideThread counts the chat's messages that sit on
// threads other than threadID.
func (r Reads) CountMessagesInChatOutsideThread(ctx context.Context, chatID, threadID string) (int, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	if chatID == "" {
		return 0, fmt.Errorf("chat ID cannot be empty")
	}
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	return r.messages.CountMessagesInChatOutsideThread(ctx, chatID, threadID)
}

// CountMessagesByContextWindow returns the row count of a single context
// window, for CW-chain-aware totals that don't require fetching rows.
func (r Reads) CountMessagesByContextWindow(ctx context.Context, contextWindowID string) (int, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	if contextWindowID == "" {
		return 0, fmt.Errorf("context window ID cannot be empty")
	}
	return r.messages.CountMessagesInContextWindow(ctx, contextWindowID)
}

// CountMessagesByContextWindowUpToSeq counts messages in a context window
// with seq <= maxSeq -- the count-only mirror of the fork filter used
// when resolving inherited messages.
func (r Reads) CountMessagesByContextWindowUpToSeq(ctx context.Context, contextWindowID string, maxSeq int64) (int, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	if contextWindowID == "" {
		return 0, fmt.Errorf("context window ID cannot be empty")
	}
	return r.messages.CountMessagesInContextWindowUpToSeq(ctx, contextWindowID, maxSeq)
}

// CountMessagesInThread counts a thread's messages.
func (r Reads) CountMessagesInThread(ctx context.Context, threadID string) (int, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	return r.messages.CountMessagesInThread(ctx, threadID)
}

// GetEffectiveMessageCount returns the message count for a chat thread.
// NOTE: Workflow fork context inheritance is separate - this counts local messages only.
func (r Reads) GetEffectiveMessageCount(ctx context.Context, chatID, thread string) (int, error) {
	if chatID == "" {
		return 0, fmt.Errorf("chat ID cannot be empty")
	}
	if thread == "" {
		return 0, fmt.Errorf("thread cannot be empty")
	}
	return r.CountMessagesInThread(ctx, thread)
}

// ListRecentTranscriptMessagesInContextWindowBeforeSeq returns the newest
// `limit` transcript messages (every row but the DISPLAY_STYLE_HIDDEN ones) in
// a single context window strictly before beforeSeq (0 means unbounded),
// ascending, bounded in SQL.
func (r Reads) ListRecentTranscriptMessagesInContextWindowBeforeSeq(ctx context.Context, contextWindowID string, beforeSeq int64, limit int) ([]*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if contextWindowID == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}
	return r.messages.ListRecentTranscriptMessagesInContextWindowBeforeSeq(ctx, contextWindowID, beforeSeq, limit)
}

// ListTranscriptSiblingMessagesInRange returns, ascending, every message of
// the chat on a thread other than mainThreadID that is not a spawn thread,
// with seq >= fromSeq and, when toSeq is set, seq < toSeq; with limit > 0, the
// newest limit of them. It is the sibling half of a ListMessages page, from the
// same filter the chat snapshot uses.
func (r Reads) ListTranscriptSiblingMessagesInRange(ctx context.Context, chatID, mainThreadID string, fromSeq int64, toSeq *int64, limit int) ([]*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	if mainThreadID == "" {
		return nil, fmt.Errorf("main thread ID cannot be empty")
	}
	return r.messages.ListTranscriptSiblingMessagesInRange(ctx, chatID, mainThreadID, fromSeq, toSeq, limit)
}

// GetLatestMessageInThread reads the thread's newest message, or (nil, nil)
// for a thread with none.
func (r Reads) GetLatestMessageInThread(ctx context.Context, threadID string) (*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.messages.LatestMessageInThread(ctx, threadID)
}

// ThreadAwaitsReply reports whether a thread's latest turn — its newest
// message that is not a system note — is a user message no reply has
// followed.
func (r Reads) ThreadAwaitsReply(ctx context.Context, threadID string) (bool, error) {
	if r.messages == nil {
		return false, ErrNoDatabase
	}
	if threadID == "" {
		return false, fmt.Errorf("thread ID cannot be empty")
	}
	turn, err := r.messages.LatestTurnInThread(ctx, threadID)
	if err != nil {
		return false, fmt.Errorf("failed to get latest turn: %w", err)
	}
	return turn != nil && turn.Role == reliantv1.MessageRole_MESSAGE_ROLE_USER, nil
}

// GetLatestMessageWithTokensInThread reads the thread's newest message that
// carries token data in its context window at contextSequence, or nil.
func (r Reads) GetLatestMessageWithTokensInThread(ctx context.Context, threadID string, contextSequence int) (*core.Message, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.messages.LatestMessageWithTokens(ctx, threadID, int64(contextSequence), nil)
}

// GetMessagesByContextWindow loads messages from a specific context window,
// at or below maxOrdinal when set. The threads package resolves a window
// chain with it.
func (r Reads) GetMessagesByContextWindow(ctx context.Context, contextWindowID string, maxOrdinal *int64) ([]*core.Message, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	// The window's thread and sequence select its messages.
	if contextWindowID == "" {
		return nil, fmt.Errorf("failed to get context window: context window ID cannot be empty")
	}
	cw, chatID, _, _, err := r.contextWindows.GetContextWindowWithThread(ctx, contextWindowID)
	if err != nil {
		return nil, fmt.Errorf("failed to get context window: %w", err)
	}

	msgs, err := r.ListMessages(ctx, chatID, core.MessageListOptions{
		Thread:          &cw.ThreadID,
		ContextSequence: &cw.Sequence,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}

	if maxOrdinal != nil {
		var filtered []*core.Message
		for _, msg := range msgs {
			if msg.Ordinal <= *maxOrdinal {
				filtered = append(filtered, msg)
			}
		}
		return filtered, nil
	}
	return msgs, nil
}

// GetContentBlockByToolCallID reads the TOOL_CALL block that carries
// toolCallID; a missing block is svcerr.NotFound.
func (r Reads) GetContentBlockByToolCallID(ctx context.Context, toolCallID string) (*core.MessageContentBlock, error) {
	if r.contentBlocks == nil {
		return nil, ErrNoDatabase
	}
	if toolCallID == "" {
		return nil, fmt.Errorf("tool call ID cannot be empty")
	}
	block, err := r.contentBlocks.FindToolBlock(ctx, toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL)
	if err != nil {
		return nil, fmt.Errorf("failed to get content block by tool_call_id: %w", err)
	}
	if block == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("tool call"), toolCallID)
	}
	return block, nil
}

// ListContentBlocks lists one message's content blocks.
func (r Reads) ListContentBlocks(ctx context.Context, messageID string) ([]*core.MessageContentBlock, error) {
	if r.contentBlocks == nil {
		return nil, ErrNoDatabase
	}
	if messageID == "" {
		return nil, fmt.Errorf("message ID cannot be empty")
	}
	return r.contentBlocks.ListContentBlocks(ctx, messageID)
}

// ListContentBlocksForMessages lists the content blocks of messageIDs in one
// query; none asked is none answered, without a query.
func (r Reads) ListContentBlocksForMessages(ctx context.Context, messageIDs []string) ([]*core.MessageContentBlock, error) {
	if len(messageIDs) == 0 {
		return []*core.MessageContentBlock{}, nil
	}
	if r.contentBlocks == nil {
		return nil, ErrNoDatabase
	}
	return r.contentBlocks.ListContentBlocksForMessages(ctx, messageIDs)
}

// ListContentBlocksByIDs reads content blocks by id in one query.
func (r Reads) ListContentBlocksByIDs(ctx context.Context, ids []string) ([]*core.MessageContentBlock, error) {
	if r.contentBlocks == nil {
		return nil, ErrNoDatabase
	}
	return r.contentBlocks.ListContentBlocksByIDs(ctx, ids)
}
