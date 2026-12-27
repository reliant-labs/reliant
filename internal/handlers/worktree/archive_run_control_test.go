// Copyright (c) 2025 Reliant Labs
package worktree

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Archiving a worktree archives its chats under each chat's run-control lock,
// as the chat service's archive does. A delivery that read the chat and holds
// the lock while it starts a run must finish starting it before the archive
// and the cancel happen, so the cancel stops that run instead of preceding it.
func TestArchiveWorktreeChat_WaitsForADeliveryHoldingTheRunControlLock(t *testing.T) {
	var (
		runControl sync.Mutex
		mu         sync.Mutex
		events     []string
		// atLock closes when the archive asks for the run-control lock.
		atLock     = make(chan struct{})
		atLockOnce sync.Once
	)
	record := func(e string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	}
	locks := &MockRunControlLocks{
		LockChatRunControlFunc: func(context.Context, string) (func(), error) {
			atLockOnce.Do(func() { close(atLock) })
			runControl.Lock()
			return runControl.Unlock, nil
		},
	}
	repo := &MockRepository{
		UpdateChatStateFunc: func(_ context.Context, _ string, state db.ChatState, _ string) error {
			record("archive:" + state.String())
			return nil
		},
	}
	temporal := &StubTemporal{CancelWorkflowFunc: func(_ context.Context, workflowID, _ string) error {
		record("cancel:" + workflowID)
		return nil
	}}
	svc := NewTestWorktree(t, WithWorktreeDeps(WithReadRoles(Deps{Repo: repo, Locks: locks, Temporal: temporal})))

	// The delivery has read the chat as live and holds the lock while it
	// starts the chat's run.
	runControl.Lock()
	workflowID := "wf-1"
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.archiveWorktreeChat(context.Background(), &db.Chat{ID: "chat-1", WorkflowID: &workflowID})
	}()

	select {
	case <-atLock:
	case <-time.After(30 * time.Second):
		t.Fatal("the archive never asked for the chat's run-control lock")
	}
	record("delivery started run")
	runControl.Unlock()
	<-done

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"delivery started run", "archive:" + db.ChatStateArchived.String(),
		"cancel:" + workflowID, "cancel:" + core.CompactionWorkflowID("chat-1")}, events,
		"the chat's run and the compaction beside it")
}
