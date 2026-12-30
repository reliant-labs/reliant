package threads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ForkThread creates a forked thread from a parent thread.
// The new thread inherits the sequence from the parent's fork context window.
// Returns the created Thread and its initial ContextWindow.
func (s *Service) ForkThread(ctx context.Context, opts ForkThreadOpts) (*db.Thread, *db.ContextWindow, error) {
	return s.forkThreadInternal(ctx, opts, nil)
}

// forkThreadInternal is the internal implementation that accepts an optional workflowID.
// This is used by CreateWorkflowWithThread to set the workflow_id atomically.
func (s *Service) forkThreadInternal(ctx context.Context, opts ForkThreadOpts, workflowID *string) (*db.Thread, *db.ContextWindow, error) {
	if opts.ChatID == "" {
		return nil, nil, fmt.Errorf("chat ID is required")
	}
	if opts.ParentThreadID == "" {
		return nil, nil, fmt.Errorf("parent thread ID is required")
	}
	if opts.ForkAtContextWindowID == "" {
		return nil, nil, fmt.Errorf("fork at context window ID is required")
	}

	// Verify parent thread exists. "not found" only for a genuine missing
	// row — infrastructure errors (serialization conflict, aborted tx) keep
	// their own message so retry classification upstream sees them for what
	// they are instead of a terminal-looking not-found.
	parent, err := s.repo.GetThread(ctx, opts.ParentThreadID)
	if err != nil {
		return nil, nil, lookupFailed(err, "parent thread not found", "failed to load parent thread")
	}
	// A branch forks a thread of another chat of the same owner.
	if err := s.requireInheritable(ctx, opts.ChatID, parent.ChatID); err != nil {
		return nil, nil, err
	}

	// Get the parent's context window to inherit the sequence
	parentCW, err := s.repo.GetContextWindow(ctx, opts.ForkAtContextWindowID)
	if err != nil {
		return nil, nil, lookupFailed(err, "fork context window not found", "failed to load fork context window")
	}

	threadID := generateID(opts.ID)

	// Raise this chat's seq allocator to cover the history the fork INHERITS.
	//
	// The allocator only sees rows carrying this chat_id, and a branch's
	// inherited messages carry the PARENT's. Without this the branch restarts
	// at seq 0 and every reply the user sends sorts beneath the inherited
	// transcript above it — the message is saved and streamed correctly but
	// renders at the top, which reads as "my message never arrived".
	//
	// Best-effort by design: a fork whose counter could not be seeded is
	// recoverable (the next seed, or a save, raises it), whereas failing the
	// fork outright loses the branch the user just asked for.
	//
	// Before the thread is created: a message writer takes this counter first
	// and message rows after it (clearReplacedMessage), and the new thread's
	// foreign key locks the message it forks at. The other way round, a fork
	// and a message replaced in the same chat deadlock.
	if err := s.repo.SeedSeqCounterForFork(ctx, opts.ChatID, opts.ForkAtContextWindowID); err != nil {
		logging.WarnContext(ctx, "[ForkThread] Failed to seed seq counter for fork",
			"error", err,
			"chatID", opts.ChatID,
			"threadID", threadID,
			"forkAtContextWindowID", opts.ForkAtContextWindowID)
	}

	// Every thread this path creates is a fork; whether it is also what the UI
	// calls a BRANCH is the separate question "did it cross into another
	// chat", which ListBranches answers by comparing the parent's chat_id
	// against its own. Both halves are stored, checkable facts, so neither has
	// to be re-derived from a sentinel at read time.
	//
	// Create thread with fork metadata
	thread := &db.Thread{
		ID:              threadID,
		ChatID:          opts.ChatID,
		ParentThreadID:  &opts.ParentThreadID,
		ForkAtMessageID: opts.ForkAtMessageID,
		WorkflowID:      workflowID,
		Title:           opts.Title,
		CreatedAt:       now(),
		Origin:          db.ThreadOriginFork,
		Status:          db.ThreadStatusRunning,
	}

	createdThread, err := s.repo.CreateThread(ctx, thread)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create thread: %w", err)
	}

	// Create context window with CW chain linking:
	// - ParentContextWindowID: Links to the source CW we're forking from
	// - ForkAtMessageID: The last parent message this CW inherits
	// - Sequence: Inherited from parent (forked threads share the same context sequence)
	cw := &db.ContextWindow{
		ID:                    contextWindowID(opts.ChatID, threadID, parentCW.Sequence),
		ThreadID:              threadID,
		Sequence:              parentCW.Sequence,
		ParentContextWindowID: &opts.ForkAtContextWindowID,
		ForkAtMessageID:       opts.ForkAtMessageID,
		CreatedAt:             now(),
	}

	createdCW, err := s.repo.CreateContextWindow(ctx, cw)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create context window: %w", err)
	}

	// FORK-DEBUG: Log forked thread and context window creation
	logging.DebugContext(ctx, "[Fork] forkThreadInternal created forked thread and CW",
		"threadID", createdThread.ID,
		"parentThreadID", opts.ParentThreadID,
		"forkAtMessageID", opts.ForkAtMessageID,
		"contextWindowID", createdCW.ID,
		"parentContextWindowID", *cw.ParentContextWindowID,
		"cwForkAtMessageID", cw.ForkAtMessageID,
		"cwSequence", cw.Sequence)
	return createdThread, createdCW, nil
}

// forkChainVisitor is called for each thread in the fork chain.
// Returns true to continue traversal, false to stop.
type forkChainVisitor func(thread *db.Thread, cw *db.ContextWindow) (bool, error)

// walkForkChain traverses the fork chain from a thread up to its ancestors.
// It calls the visitor function for each thread in the chain.
// Traversal stops at compaction boundaries (when context window sequence changes).
//
// Parameters:
//   - threadID: Starting thread
//   - contextWindowID: Specific context window (nil = latest)
//   - visitor: Function called for each thread (current -> parent -> grandparent, etc.)
//
// The visitor receives:
//   - thread: The current thread in the chain
//   - cw: The context window being resolved for this thread
//
// Traversal stops when:
//   - visitor returns false
//   - thread has no parent
//   - compaction boundary is hit (sequence > 0 and different from starting sequence)
//   - self-referential fork is detected
func (s *Service) walkForkChain(ctx context.Context, threadID string, contextWindowID *string, visitor forkChainVisitor) error {
	if threadID == "" {
		return fmt.Errorf("thread ID cannot be empty")
	}

	// Track visited threads to prevent infinite loops
	visited := make(map[string]bool)
	startingSequence := -1 // Will be set from first context window

	currentThreadID := threadID
	currentCWID := contextWindowID

	for {
		// Guard against infinite loops
		if visited[currentThreadID] {
			return fmt.Errorf("circular fork chain detected at thread %s", currentThreadID)
		}
		visited[currentThreadID] = true

		// Load current thread
		thread, _, err := s.repo.GetThreadWithParent(ctx, currentThreadID)
		if err != nil {
			return fmt.Errorf("failed to get thread %s: %w", currentThreadID, err)
		}

		// Get context window
		var cw *db.ContextWindow
		if currentCWID != nil {
			cw, err = s.repo.GetContextWindow(ctx, *currentCWID)
			if err != nil {
				return fmt.Errorf("failed to get context window %s: %w", *currentCWID, err)
			}
		} else {
			cw, err = s.repo.GetLatestContextWindow(ctx, currentThreadID)
			if err != nil {
				if !isEmptyThread(err) {
					return fmt.Errorf("failed to get latest context window for thread %s: %w", currentThreadID, err)
				}
				// No context window yet - thread has no messages
				cw = nil
			}
		}

		// Set starting sequence from first context window
		if startingSequence < 0 && cw != nil {
			startingSequence = cw.Sequence
		}

		// Check compaction boundary: if we're past the first thread and
		// the context window sequence differs from starting sequence,
		// stop traversal because the compaction summary already contains
		// all inherited context
		if len(visited) > 1 && cw != nil && startingSequence >= 0 && cw.Sequence != startingSequence {
			// Compaction boundary - stop traversal
			return nil
		}

		// Call visitor
		shouldContinue, err := visitor(thread, cw)
		if err != nil {
			return err
		}
		if !shouldContinue {
			return nil
		}

		// Check if we should continue to parent
		if thread.ParentThreadID == nil {
			// No parent - end of chain
			return nil
		}

		// Guard against self-referential forks
		if *thread.ParentThreadID == currentThreadID {
			return fmt.Errorf("self-referential fork detected at thread %s", currentThreadID)
		}

		// Move to parent
		currentThreadID = *thread.ParentThreadID
		if thread.ForkAtMessageID != nil {
			forkMsg, err := s.repo.GetMessage(ctx, *thread.ForkAtMessageID)
			if err != nil {
				return fmt.Errorf("failed to get fork message %s: %w", *thread.ForkAtMessageID, err)
			}
			currentCWID = &forkMsg.ContextWindowID
		} else {
			currentCWID = nil
		}
	}
}
