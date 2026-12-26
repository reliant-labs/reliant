// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// A thread's context usage: the token count its current context window last
// reported and the compaction threshold of the model that reported it, both
// inherited from a fork's parent at the fork point when the thread has none
// of its own. They read messages, threads and context windows, and ride here
// because the stores that report a chat's usage name them beside the reads.

// GetContextUsage returns context usage info for the compaction indicator.
//
// CONTEXT SEQUENCE RULE:
// Token count is calculated for the current context_sequence only.
// When compaction occurs, context_sequence increments and the token count
// resets (only counting messages in the new context).
//
// FORK INHERITANCE:
// For forked threads, we include parent's token count at the SAME context_sequence.
// This works because forked threads inherit their starting context_sequence from
// the parent. When either compacts, the context_sequence increments and the
// inheritance chain breaks naturally.
func (r Reads) GetContextUsage(ctx context.Context, chatID, thread string) (*db.ContextUsage, error) {
	if r.messages == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	if thread == "" {
		return nil, fmt.Errorf("thread cannot be empty")
	}

	// The current context sequence is the same for all three reads below.
	contextSeq, err := r.maxContextSequenceInThread(ctx, thread)
	if err != nil {
		return nil, fmt.Errorf("failed to get max context sequence: %w", err)
	}

	// The common case: the thread's current window has a message carrying
	// token data. That one row is both the count (its token_count) and the
	// denominator (the threshold of the model that produced it), so read it
	// once. The general path below reads it twice, behind a thread lookup it
	// only needs for fork inheritance — four serial round trips on the chat
	// open path where this is two.
	if msg, err := r.messages.LatestMessageWithTokens(ctx, thread, int64(contextSeq), nil); err == nil &&
		msg != nil && msg.TokenCount != nil && *msg.TokenCount > 0 {
		threshold := models.UnknownModelCompactionFloor
		if msg.Model != nil {
			threshold = models.CompactionThresholdForModel(*msg.Model)
		}
		return &db.ContextUsage{
			ThreadTokenCount:    int64(*msg.TokenCount),
			CompactionThreshold: int64(threshold),
			CurrentContextSeq:   int64(contextSeq),
		}, nil
	}

	// No local token data: the count and the threshold are inherited from a
	// fork's parent, or are zero. Get token count using unified function
	// (handles fork inheritance)
	tokens, err := r.threadTokenCount(ctx, thread, nil, &contextSeq)
	if err != nil {
		return nil, fmt.Errorf("failed to get thread token count: %w", err)
	}

	return &db.ContextUsage{
		ThreadTokenCount:    tokens,
		CompactionThreshold: int64(r.compactionThreshold(ctx, thread, nil, &contextSeq)),
		CurrentContextSeq:   int64(contextSeq),
	}, nil
}

// GetThreadTokenCount returns the cumulative token count for a thread.
// This handles fork inheritance automatically by walking up the fork chain.
//
// Parameters:
// - thread: the thread ID
// - maxSeq: optional - if set, returns tokens at that chat-global seq (for fork points)
//
//	if nil, returns current tokens (most recent message with data)
//
// Returns 0 if no token data exists (caller should estimate if needed).
func (r Reads) GetThreadTokenCount(ctx context.Context, thread string, maxSeq *int64) (int64, error) {
	if r.messages == nil {
		return 0, ErrNoDatabase
	}
	return r.threadTokenCount(ctx, thread, maxSeq, nil)
}

// threadTokenCount is GetThreadTokenCount for a caller that has already
// resolved the thread's current context sequence (knownContextSeq), saving the
// repeat lookup. Inherited parents resolve their own.
func (r Reads) threadTokenCount(ctx context.Context, thread string, maxSeq *int64, knownContextSeq *int) (int64, error) {
	if thread == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}

	// Get the Thread record to find chat_id and fork metadata
	threadRecord, parentChatID, err := r.threads.GetThreadWithParent(ctx, thread)
	if err != nil {
		// Thread not found - try querying messages directly using thread as both chat_id and thread
		// This handles legacy data where Thread records may not exist
		logging.DebugContext(ctx, "[GetThreadTokenCount] Thread record not found, trying direct query",
			"thread", thread,
			"error", err)
		return r.threadTokenCountDirect(ctx, thread, maxSeq)
	}

	// Get current context sequence for the thread
	var contextSeq int
	if knownContextSeq != nil {
		contextSeq = *knownContextSeq
	} else if contextSeq, err = r.maxContextSequenceInThread(ctx, thread); err != nil {
		logging.WarnContext(ctx, "[GetThreadTokenCount] Error getting context sequence",
			"thread", thread,
			"error", err)
		contextSeq = 0
	}

	// Query for token count at or before maxSeq
	localTokens, err := r.threadTokenCountAt(ctx, thread, contextSeq, maxSeq)
	if err != nil {
		logging.WarnContext(ctx, "[GetThreadTokenCount] Error querying token count",
			"thread", thread,
			"contextSequence", contextSeq,
			"maxSeq", maxSeq,
			"error", err)
		localTokens = 0
	}

	// If we have local token data, return it
	if localTokens > 0 {
		logging.DebugContext(ctx, "[GetThreadTokenCount] Found local token data",
			"thread", thread,
			"tokens", localTokens)
		return localTokens, nil
	}

	// No local token data - check for fork inheritance
	if threadRecord.ParentThreadID == nil || threadRecord.ForkAtMessageID == nil {
		// No fork metadata, return 0
		logging.DebugContext(ctx, "[GetThreadTokenCount] No local tokens and no fork metadata",
			"thread", thread)
		return 0, nil
	}

	parentThreadID := *threadRecord.ParentThreadID

	// Guard against self-referential forks
	if parentThreadID == thread {
		logging.WarnContext(ctx, "[GetThreadTokenCount] Skipping self-referential fork",
			"thread", thread)
		return 0, nil
	}
	if parentChatID != nil {
		if err := store.RequireInheritable(ctx, r.db, threadRecord.ChatID, *parentChatID); err != nil {
			return 0, err
		}
	}

	forkMsg, err := r.GetMessage(ctx, *threadRecord.ForkAtMessageID)
	if err != nil {
		return 0, fmt.Errorf("failed to get fork message %s: %w", *threadRecord.ForkAtMessageID, err)
	}

	// Recursively get parent's token count at the fork point
	logging.DebugContext(ctx, "[GetThreadTokenCount] Inheriting tokens from parent",
		"thread", thread,
		"parentThread", parentThreadID,
		"forkAtMessageID", *threadRecord.ForkAtMessageID,
		"forkSeq", forkMsg.Seq)

	return r.GetThreadTokenCount(ctx, parentThreadID, &forkMsg.Seq)
}

// threadTokenCountDirect queries the thread's token count directly.
// Used as fallback when Thread record doesn't exist.
func (r Reads) threadTokenCountDirect(ctx context.Context, thread string, maxSeq *int64) (int64, error) {
	contextSeq, err := r.maxContextSequenceInThread(ctx, thread)
	if err != nil {
		contextSeq = 0
	}
	tokens, err := r.threadTokenCountAt(ctx, thread, contextSeq, maxSeq)
	if err != nil {
		return 0, nil
	}
	return tokens, nil
}

// threadTokenCountAt is the token count the thread's context window at
// contextSeq last reported — its newest message carrying token data, at or
// before maxSeq when set — or 0 when none has any.
func (r Reads) threadTokenCountAt(ctx context.Context, thread string, contextSeq int, maxSeq *int64) (int64, error) {
	msg, err := r.messages.LatestMessageWithTokens(ctx, thread, int64(contextSeq), maxSeq)
	if err != nil || msg == nil || msg.TokenCount == nil {
		return 0, err
	}
	return int64(*msg.TokenCount), nil
}

// compactionThreshold returns the compaction threshold for the model that
// produced the thread's current token count, mirroring the fork inheritance
// walk in GetThreadTokenCount so the indicator's denominator tracks the same
// model the trigger evaluates. Falls back to the global default when no
// model-bearing message is found. maxSeq bounds inheritance to a fork point,
// the same way maxOrdinal used to -- see GetThreadTokenCount.
func (r Reads) compactionThreshold(ctx context.Context, thread string, maxSeq *int64, knownContextSeq *int) int {
	if thread == "" {
		return models.UnknownModelCompactionFloor
	}

	var contextSeq int
	if knownContextSeq != nil {
		contextSeq = *knownContextSeq
	} else {
		var err error
		if contextSeq, err = r.maxContextSequenceInThread(ctx, thread); err != nil {
			contextSeq = 0
		}
	}

	msg, err := r.GetLatestMessageWithTokensInThread(ctx, thread, contextSeq)
	if err == nil && msg != nil && msg.TokenCount != nil && (maxSeq == nil || msg.Seq <= *maxSeq) {
		if msg.Model != nil {
			return models.CompactionThresholdForModel(*msg.Model)
		}
		return models.UnknownModelCompactionFloor
	}

	// No local token-bearing message — follow fork inheritance like GetThreadTokenCount.
	threadRecord, _, err := r.threads.GetThreadWithParent(ctx, thread)
	if err != nil || threadRecord.ParentThreadID == nil || threadRecord.ForkAtMessageID == nil {
		return models.UnknownModelCompactionFloor
	}
	parentThreadID := *threadRecord.ParentThreadID
	if parentThreadID == thread {
		return models.UnknownModelCompactionFloor
	}
	forkMsg, err := r.GetMessage(ctx, *threadRecord.ForkAtMessageID)
	if err != nil {
		return models.UnknownModelCompactionFloor
	}
	return r.compactionThreshold(ctx, parentThreadID, &forkMsg.Seq, nil)
}

// maxContextSequenceInThread is the sequence of the thread's newest context
// window; a thread with none yet that was forked inherits the sequence of the
// window its fork message sits in, and any other thread is at 0.
func (r Reads) maxContextSequenceInThread(ctx context.Context, threadID string) (int, error) {
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}

	maxSeq, err := r.contextWindows.GetMaxSequenceForThread(ctx, threadID)
	if err != nil {
		return 0, fmt.Errorf("failed to get max context sequence: %w", err)
	}

	// If we have local context_windows, use the max sequence
	if maxSeq > 0 {
		return maxSeq, nil
	}

	// No local context_windows yet - check if this is a forked thread via Thread record
	// If so, inherit the parent's context_sequence at the fork point
	threadRecord, _, err := r.threads.GetThreadWithParent(ctx, threadID)
	if err != nil {
		logging.DebugContext(ctx, "[GetMaxContextSequenceInThread] Error getting thread, defaulting to 0",
			"threadID", threadID,
			"error", err)
		return 0, nil
	}

	if threadRecord != nil && threadRecord.ParentThreadID != nil && threadRecord.ForkAtMessageID != nil {
		// Get the parent's context_window sequence at the fork point, via the
		// fork message's own context window.
		forkMsg, err := r.GetMessage(ctx, *threadRecord.ForkAtMessageID)
		if err == nil && forkMsg != nil {
			parentCW, err := r.contextWindowByID(ctx, forkMsg.ContextWindowID)
			if err == nil && parentCW != nil {
				logging.DebugContext(ctx, "[GetMaxContextSequenceInThread] Inheriting context_sequence from parent fork point",
					"threadID", threadID,
					"forkAtMessageID", *threadRecord.ForkAtMessageID,
					"parentContextWindowID", forkMsg.ContextWindowID,
					"inheritedContextSeq", parentCW.Sequence)
				return parentCW.Sequence, nil
			}
		}
		logging.DebugContext(ctx, "[GetMaxContextSequenceInThread] Failed to get parent context_window at fork point",
			"threadID", threadID,
			"parentThreadID", *threadRecord.ParentThreadID,
			"forkAtMessageID", *threadRecord.ForkAtMessageID,
			"error", err)
	}

	return 0, nil
}

// contextWindowByID reads one context window; a miss is a wrapped
// sql.ErrNoRows.
func (r Reads) contextWindowByID(ctx context.Context, id string) (*core.ContextWindow, error) {
	if id == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}
	return r.contextWindows.GetContextWindow(ctx, id)
}
