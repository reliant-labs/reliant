// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// CreateThread inserts the thread. Thread.Origin (main/spawn/fork/node) is a
// stored column, not re-derived at read time from a workflow row's
// spawned_by_node_id sentinel -- see core.ThreadOrigin and
// 20260729000000_add_origin_to_threads.sql.
func (r Reads) CreateThread(ctx context.Context, thread *core.Thread) (*core.Thread, error) {
	if r.threads == nil {
		return nil, ErrNoDatabase
	}
	if thread == nil {
		return nil, fmt.Errorf("thread cannot be nil")
	}
	if thread.ID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	if thread.ChatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return r.threads.InsertThread(ctx, thread)
}

// GetRootThread reads a chat's main thread.
func (r Reads) GetRootThread(ctx context.Context, chatID string) (*core.Thread, error) {
	if r.threads == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return r.threads.GetRootThread(ctx, chatID)
}

// GetThreadWithParent reads a thread and the chat of the thread it was
// forked from, if any.
func (r Reads) GetThreadWithParent(ctx context.Context, id string) (*core.Thread, *string, error) {
	if r.threads == nil {
		return nil, nil, ErrNoDatabase
	}
	if id == "" {
		return nil, nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.threads.GetThreadWithParent(ctx, id)
}

// ListThreadsByConversation lists every thread of a chat.
func (r Reads) ListThreadsByConversation(ctx context.Context, chatID string) ([]*core.Thread, error) {
	if r.threads == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return r.threads.ListThreadsByConversation(ctx, chatID)
}

// BranchSourceGone reports whether a thread is a branch whose source chat has
// been deleted (store.BranchSourceGone).
func (r Reads) BranchSourceGone(ctx context.Context, threadID string) (bool, error) {
	if r.db == nil {
		return false, ErrNoDatabase
	}
	return store.BranchSourceGone(ctx, r.db, threadID)
}

// ThreadExcludesAmbientMemory reports whether a chat's thread works without
// ambient memory. It records nothing (store.ThreadExcludesAmbientMemory).
func (r Reads) ThreadExcludesAmbientMemory(ctx context.Context, chatID, threadID string) (bool, error) {
	if r.db == nil {
		return false, ErrNoDatabase
	}
	return store.ThreadExcludesAmbientMemory(ctx, r.db, chatID, threadID)
}

// UpdateThreadWorkflow points a thread at the workflow that now runs it.
func (r Reads) UpdateThreadWorkflow(ctx context.Context, threadID, workflowID string) (*core.Thread, error) {
	if r.threads == nil {
		return nil, ErrNoDatabase
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.threads.UpdateThreadWorkflow(ctx, threadID, workflowID)
}

// LastThreadActivityByChat returns, for every thread of a chat, the timestamp
// of the newest message in that thread.
//
// It is the per-thread progress marker spawn_status and `reliant-dev workflow
// ps` use to tell a thread that is still working from one that has gone
// quiet. Messages are the only durable per-thread progress evidence the schema
// has: step executions and position checkpoints are written for the ROOT run
// only, so a spawned agent thread has neither, while every turn it takes
// lands a message. A workflow row's `thread` column IS the message's
// `thread_id`, so these map keys join straight onto workflow rows.
func (r Reads) LastThreadActivityByChat(ctx context.Context, chatID string) (map[string]time.Time, error) {
	if r.threadActivity == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return r.threadActivity.LastThreadActivityByChat(ctx, chatID)
}
