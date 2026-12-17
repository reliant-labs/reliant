// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A thread's context windows: the atomic unit of what is sent to the LLM.
// Every area that resolves, saves into or compacts a thread names these in
// its store role (threads.Repository and the roles that hand their store to
// it), so they ride with the by-id reads rather than in a role of their own,
// the writes included. Each runs on the ctx it is given, so a window opened
// inside the transaction that saves its first message joins it.

// CreateContextWindow stores a new context window and raises the thread's
// context_window counter to its sequence, in one transaction
// (store.InsertContextWindow).
func (r Reads) CreateContextWindow(ctx context.Context, cw *core.ContextWindow) (*core.ContextWindow, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	if cw == nil {
		return nil, fmt.Errorf("context window cannot be nil")
	}
	if cw.ID == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}
	if cw.ThreadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.contextWindows.InsertContextWindow(ctx, cw)
}

// AllocateContextWindowSequence takes the sequence of threadID's next context
// window from its counter (store.AllocateContextWindowSequence), never from
// the highest window already written.
func (r Reads) AllocateContextWindowSequence(ctx context.Context, threadID string) (int, error) {
	if r.counters == nil {
		return 0, ErrNoDatabase
	}
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	seq, err := r.counters.AllocateContextWindowSequence(ctx, threadID)
	return int(seq), err
}

// GetContextWindow reads a context window; a miss is a wrapped sql.ErrNoRows.
func (r Reads) GetContextWindow(ctx context.Context, id string) (*core.ContextWindow, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}
	return r.contextWindows.GetContextWindow(ctx, id)
}

// GetLatestContextWindow reads the thread's newest context window.
func (r Reads) GetLatestContextWindow(ctx context.Context, threadID string) (*core.ContextWindow, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.contextWindows.GetLatestContextWindow(ctx, threadID)
}

// GetContextWindowBySequence reads the thread's window at sequence.
func (r Reads) GetContextWindowBySequence(ctx context.Context, threadID string, sequence int) (*core.ContextWindow, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.contextWindows.GetContextWindowBySequence(ctx, threadID, sequence)
}

// ListForkedThreadIDs answers which of threadIDs are forks; none asked is
// none answered, without a query.
func (r Reads) ListForkedThreadIDs(ctx context.Context, threadIDs []string) ([]string, error) {
	if len(threadIDs) == 0 {
		return nil, nil
	}
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	return r.contextWindows.ListForkedThreadIDs(ctx, threadIDs)
}

// GetMaxSequenceForThread is the thread's highest window sequence, -1 when it
// has none.
func (r Reads) GetMaxSequenceForThread(ctx context.Context, threadID string) (int, error) {
	if r.contextWindows == nil {
		return 0, ErrNoDatabase
	}
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	return r.contextWindows.GetMaxSequenceForThread(ctx, threadID)
}

// SetCompactionSummaryMessage records the message that summarizes the window.
func (r Reads) SetCompactionSummaryMessage(ctx context.Context, cwID, messageID string) (*core.ContextWindow, error) {
	if r.contextWindows == nil {
		return nil, ErrNoDatabase
	}
	if cwID == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}
	return r.contextWindows.SetCompactionSummaryMessage(ctx, cwID, messageID)
}
