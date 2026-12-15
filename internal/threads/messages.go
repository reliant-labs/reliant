package threads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ResolveMessages resolves all messages visible from a context window, including
// inherited messages from parent context windows in the CW chain.
//
// The resolution walks the context window chain via ParentContextWindowID,
// collecting messages from each CW. When a context window has a compaction
// summary, that summary message acts as the boundary - it already contains
// all prior context, so we don't need to traverse further.
//
// Algorithm:
//  1. Get messages from the current context window
//  2. If CW has CompactionSummaryMessageID, return just its messages (compaction boundary)
//  3. If CW has ParentContextWindowID, recursively resolve parent CW
//  4. If CW has ForkAtMessageID (it's a branch), filter parent messages at that message
//  5. Return parent messages + current messages
func (s *Service) ResolveMessages(ctx context.Context, opts ResolveMessagesOpts) ([]*db.Message, error) {
	if opts.ThreadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	// Determine the context window we're resolving from
	var startingCW *db.ContextWindow
	var err error
	if opts.ContextWindowID != nil {
		startingCW, err = s.repo.GetContextWindow(ctx, *opts.ContextWindowID)
		if err != nil {
			return nil, lookupFailed(err, "context window not found", "failed to load context window")
		}
	} else {
		startingCW, err = s.repo.GetLatestContextWindow(ctx, opts.ThreadID)
		if err != nil {
			if !isEmptyThread(err) {
				return nil, fmt.Errorf("failed to load latest context window for thread %s: %w", opts.ThreadID, err)
			}
			// No context window yet - thread has no messages
			return []*db.Message{}, nil
		}
	}

	// Use the recursive CW chain resolution with cycle detection
	visited := make(map[string]bool)
	return s.resolveMessagesFromCW(ctx, startingCW, opts.MaxOrdinal, visited)
}

// resolveMessagesFromCW recursively resolves messages by following the context window chain.
// This is the core resolution algorithm that uses ParentContextWindowID to traverse.
// resolveOpts controls how far back the CW chain walk goes.
type resolveOpts struct {
	// crossCompaction continues past a compaction boundary instead of stopping
	// at it.
	//
	// The two consumers of this walk want different things from a compaction.
	// The LLM wants to STOP: the summary message replaces everything before it,
	// and replaying the summarized turns as well would both duplicate the
	// content and blow the context budget the compaction existed to reclaim.
	// The transcript wants to CONTINUE: those turns are the user's history, they
	// are still on disk, and hiding them makes a compacted chat look like it
	// begins mid-sentence.
	//
	// Conflating the two truncated the UI. A branched chat that was later
	// compacted showed 19 messages instead of ~1,755, because the compaction
	// boundary sat between the branch's own context window and the one carrying
	// the fork link to its parent -- so the walk stopped before it ever reached
	// the inherited history.
	crossCompaction bool
}

func (s *Service) resolveMessagesFromCW(ctx context.Context, cw *db.ContextWindow, maxOrdinal *int64, visited map[string]bool) ([]*db.Message, error) {
	return s.resolveMessagesFromCWOpts(ctx, cw, maxOrdinal, visited, resolveOpts{})
}

func (s *Service) resolveMessagesFromCWOpts(ctx context.Context, cw *db.ContextWindow, maxOrdinal *int64, visited map[string]bool, opts resolveOpts) ([]*db.Message, error) {
	if cw == nil {
		return []*db.Message{}, nil
	}

	// Guard against circular references in CW chain
	if visited[cw.ID] {
		return nil, fmt.Errorf("circular reference detected in CW chain at %s", cw.ID)
	}
	visited[cw.ID] = true

	// FORK-DEBUG: Log CW chain traversal
	var parentCWID string
	var forkMessageID string
	if cw.ParentContextWindowID != nil {
		parentCWID = *cw.ParentContextWindowID
	}
	if cw.ForkAtMessageID != nil {
		forkMessageID = *cw.ForkAtMessageID
	}
	logging.DebugContext(ctx, "[Fork] resolveMessagesFromCW visiting CW",
		"cwID", cw.ID,
		"threadID", cw.ThreadID,
		"parentContextWindowID", parentCWID,
		"forkAtMessageID", forkMessageID,
		"sequence", cw.Sequence)

	// Get messages in this context window
	messages, err := s.repo.GetMessagesByContextWindow(ctx, cw.ID, maxOrdinal)
	if err != nil {
		return nil, fmt.Errorf("failed to get messages for CW %s: %w", cw.ID, err)
	}

	// A compaction summary stands in for everything before it. For LLM context
	// that is the whole point, so stop. For the transcript the summarized turns
	// are still real history the user expects to scroll to, so continue.
	if cw.CompactionSummaryMessageID != nil && !opts.crossCompaction {
		return messages, nil
	}

	// If this CW has a parent, inherit from it
	if cw.ParentContextWindowID != nil {
		parentCW, err := s.repo.GetContextWindow(ctx, *cw.ParentContextWindowID)
		if err != nil {
			return nil, fmt.Errorf("failed to get parent CW %s: %w", *cw.ParentContextWindowID, err)
		}

		// Recursively resolve parent (no maxOrdinal filter for parent - we'll filter below if branching)
		parentMsgs, err := s.resolveMessagesFromCWOpts(ctx, parentCW, nil, visited, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve parent CW: %w", err)
		}

		// A compaction CW is not a fork: Compact always sets
		// ForkAtMessageID = nil. We only reach this point on one when
		// crossCompaction sent the walk past the boundary, and the parent it
		// is crossing into is the window the summary summarizes -- so the
		// whole of it is history to inherit, with no cut to apply.
		//
		// Running the fork cut here anyway resolved forkSeq to -1, and since
		// no real seq is negative that dropped every message belonging to the
		// direct parent window. Down a chain of compactions the loss
		// compounded: each boundary discarded what the one below it had just
		// resolved, leaving only the newest window's messages, and a branch
		// taken off such a chat inherited just that remainder. The reported
		// symptom was a transcript that bottomed out at the newest compaction
		// summary with thousands of older messages unreachable.
		isCompactionBoundary := cw.CompactionSummaryMessageID != nil

		// Otherwise this is a fork -- reaching here with ParentContextWindowID
		// set and no compaction summary means ForkThread built this CW. Cut
		// the parent's history at the fork message. The cut only applies to
		// messages from the DIRECT parent CW; messages the parent inherited
		// from its own ancestors were already filtered when the parent
		// resolved them, so they pass through.
		//
		// ForkAtMessageID is nil when the fork's parent had no messages at
		// fork time (forking an empty thread) -- there is no message to
		// reference, and the correct result is the same as if there were one
		// at negative ordinal: nothing from the direct parent CW is included.
		//
		// The comparison is on Seq (the chat-global order every read path
		// uses) rather than the fork message's position within its thread.
		// Inside a single context window the two orders are identical, and
		// the ContextWindowID gate below is what confines the comparison to
		// that window -- without the gate a chat-global seq would also sweep
		// in messages from sibling threads of the same chat.
		var forkSeq int64 = -1
		if cw.ForkAtMessageID != nil {
			forkMsg, err := s.repo.GetMessage(ctx, *cw.ForkAtMessageID)
			if err != nil {
				return nil, fmt.Errorf("failed to get fork message %s for CW %s: %w", *cw.ForkAtMessageID, cw.ID, err)
			}
			forkSeq = forkMsg.Seq
		}
		parentCWID := *cw.ParentContextWindowID
		var filtered []*db.Message
		for _, msg := range parentMsgs {
			if !isCompactionBoundary && msg.ContextWindowID == parentCWID {
				// Message is from direct parent's context window - apply fork filter
				if msg.Seq <= forkSeq {
					filtered = append(filtered, msg)
				}
			} else {
				// Inherited from grandparent+ (already filtered), or crossing a
				// compaction boundary, which inherits its parent whole.
				filtered = append(filtered, msg)
			}
		}
		// FORK-DEBUG: Log filtered parent messages
		logging.DebugContext(ctx, "[Fork] resolveMessagesFromCW filtered parent messages",
			"cwID", cw.ID,
			"forkAtMessageID", cw.ForkAtMessageID,
			"forkSeq", forkSeq,
			"parentMsgsBefore", len(parentMsgs),
			"parentMsgsAfter", len(filtered),
			"localMessages", len(messages))
		parentMsgs = filtered

		return append(parentMsgs, messages...), nil
	}

	return messages, nil
}

// ResolveMessagesFromCW resolves all messages from a specific context window by ID,
// following the context window chain via ParentContextWindowID.
//
// This is a public wrapper around resolveMessagesFromCW that:
//   - Takes a context window ID string instead of a *db.ContextWindow
//   - Is the primary method for testing the CW chain resolution algorithm
//
// See resolveMessagesFromCW for the resolution algorithm details.
func (s *Service) ResolveMessagesFromCW(ctx context.Context, contextWindowID string) ([]*db.Message, error) {
	if contextWindowID == "" {
		return nil, fmt.Errorf("context window ID cannot be empty")
	}

	// Get the context window
	cw, err := s.repo.GetContextWindow(ctx, contextWindowID)
	if err != nil {
		return nil, lookupFailed(err, "context window not found", "failed to load context window")
	}

	// Use the recursive CW chain resolution with cycle detection
	visited := make(map[string]bool)
	return s.resolveMessagesFromCW(ctx, cw, nil, visited)
}

// LoadCurrentMessages loads all messages that should be visible in the current
// context for the given thread. This is the primary API for loading conversation
// history for LLM context.
//
// This method handles all complexity internally:
//   - Automatically finds the latest context window for the thread
//   - Walks the CW chain via ParentContextWindowID to collect inherited messages
//   - Respects compaction boundaries (stops at context windows with a compaction summary)
//   - Returns messages in chronological order (inherited first, then local)
//
// Compaction boundary detection:
// Uses CompactionSummaryMessageID != nil to detect compaction boundaries, NOT Sequence > 0.
// This is critical because forked threads inherit the parent's sequence number but don't
// have their own compaction summary. Using Sequence > 0 would incorrectly skip parent
// traversal for forked threads.
//
// CW chain resolution:
// For a CW chain A → B → C, calling LoadCurrentMessages(ctx, "thread-with-CW-C") returns:
//   - Messages from A up to B's fork point
//   - Messages from B up to C's fork point
//   - All messages from C's current context window
//
// Empty threads return an empty slice (not an error).
//
// Visual Thread Normalization:
// All returned messages have their ThreadID and WorkflowID set to the requesting thread's values.
// This implements the "visual thread" concept - inherited messages from parent
// context windows appear as part of the current thread for display purposes.
// The underlying CW chain (logical thread) handles resolution, but callers
// see a unified visual thread without false "agent handoff" indicators.
// LoadRecentMessages returns the most recent `limit` messages of the thread's
// visual thread, for display paths that only need a window (the initial chat
// snapshot). It is the tail of LoadCurrentMessages' result, so fork, compaction
// and visual-thread normalization semantics are identical by construction — a
// suffix of the correct resolution is still correctly resolved.
//
// Do NOT use this for LLM context assembly: a truncated context window is not
// the same conversation. That path must keep calling LoadCurrentMessages.
func (s *Service) LoadRecentMessages(ctx context.Context, threadID string, limit int) ([]*db.Message, error) {
	messages, err := s.LoadCurrentMessages(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	return messages, nil
}

func (s *Service) LoadCurrentMessages(ctx context.Context, threadID string) ([]*db.Message, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	// Get the latest context window for this thread.
	//
	// Only NO ROWS means "empty thread". A failed read — cancellation above
	// all — must propagate: reporting it as an empty history is what turned a
	// user interrupt into "cannot call LLM with empty message history" on a
	// thread holding 344 messages. See isEmptyThread.
	latestCW, err := s.repo.GetLatestContextWindow(ctx, threadID)
	if err != nil {
		if !isEmptyThread(err) {
			return nil, fmt.Errorf("failed to load latest context window for thread %s: %w", threadID, err)
		}
		return []*db.Message{}, nil
	}

	// FORK-DEBUG: Log LoadCurrentMessages start
	var parentCWID string
	var forkAtMessageID string
	if latestCW.ParentContextWindowID != nil {
		parentCWID = *latestCW.ParentContextWindowID
	}
	if latestCW.ForkAtMessageID != nil {
		forkAtMessageID = *latestCW.ForkAtMessageID
	}
	logging.DebugContext(ctx, "[Fork] LoadCurrentMessages called",
		"threadID", threadID,
		"latestCWID", latestCW.ID,
		"parentContextWindowID", parentCWID,
		"forkAtMessageID", forkAtMessageID,
		"sequence", latestCW.Sequence)

	// Use the recursive CW chain resolution with cycle detection
	visited := make(map[string]bool)
	messages, err := s.resolveMessagesFromCW(ctx, latestCW, nil, visited)
	if err != nil {
		return nil, err
	}

	// FORK-DEBUG: Log LoadCurrentMessages result
	logging.DebugContext(ctx, "[Fork] LoadCurrentMessages resolved messages",
		"threadID", threadID,
		"totalMessages", len(messages),
		"cwsVisited", len(visited))

	return s.normalizeVisualThread(ctx, threadID, messages), nil
}

// LoadDisplayMessages resolves a thread's full visible history for the
// TRANSCRIPT, continuing past compaction boundaries.
//
// This is deliberately not LoadCurrentMessages. That function stops at a
// compaction summary because the summary replaces the turns before it, which is
// correct for LLM context and wrong for the UI: those turns are still on disk
// and the user expects to scroll to them.
//
// The distinction is load-bearing for branched chats. A branch's fork link to
// its parent lives on its FIRST context window, so once the branch compacts,
// the compaction boundary sits between the newest window and the one carrying
// that link. Stopping at the boundary therefore hides not just the summarized
// turns but the entire inherited parent history: one real chat showed 19
// messages instead of ~1,755.
//
// Do NOT use this to build LLM context — replaying summarized turns alongside
// their summary duplicates content and defeats the compaction.
func (s *Service) LoadDisplayMessages(ctx context.Context, threadID string) ([]*db.Message, error) {
	messages, err := s.LoadDisplayMessagesWithProvenance(ctx, threadID)
	if err != nil || len(messages) == 0 {
		return messages, err
	}
	return s.normalizeVisualThread(ctx, threadID, messages), nil
}

// LoadDisplayMessagesWithProvenance resolves the complete display history but
// preserves each message's original chat and thread. Use it when authorization
// or copying depends on where inherited messages were actually written.
func (s *Service) LoadDisplayMessagesWithProvenance(ctx context.Context, threadID string) ([]*db.Message, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	latestCW, err := s.repo.GetLatestContextWindow(ctx, threadID)
	if err != nil {
		if !isEmptyThread(err) {
			return nil, fmt.Errorf("failed to load latest context window for thread %s: %w", threadID, err)
		}
		// No context window yet - thread has no messages.
		return []*db.Message{}, nil
	}

	visited := make(map[string]bool)
	return s.resolveMessagesFromCWOpts(ctx, latestCW, nil, visited, resolveOpts{
		crossCompaction: true,
	})
}

// LoadRecentDisplayMessages is the bounded form of LoadDisplayMessages: the
// newest `limit` messages of the thread's visible history, equal to the tail
// of LoadDisplayMessages' result with its DISPLAY_STYLE_HIDDEN rows left out
// (see recentDisplayMessagesBeforeFromCW).
//
// It does not compute that tail by resolving everything and slicing. On a
// long chat the transcript chain is thousands of messages across several
// forks and compactions (chat 8bb0a875: seven windows, ~5.9k messages) while
// the snapshot keeps 200, all of which usually sit in the newest window. See
// recentDisplayMessagesFromCW for the walk and why it is the same answer.
//
// Use this for the initial snapshot; use LoadDisplayMessages when the whole
// transcript is needed. Neither is safe for LLM context.
func (s *Service) LoadRecentDisplayMessages(ctx context.Context, threadID string, limit int) ([]*db.Message, error) {
	if limit <= 0 {
		return s.LoadDisplayMessages(ctx, threadID)
	}
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	// The thread row normalizeVisualThread stamps onto the messages depends on
	// nothing the walk reads, so it is read alongside the walk rather than
	// after it: this is the chat-open path, where every serial round trip is
	// paid before the first message renders.
	type threadRow struct {
		thread *db.Thread
		err    error
	}
	threadCh := make(chan threadRow, 1)
	go func() {
		thread, err := s.repo.GetThread(ctx, threadID)
		threadCh <- threadRow{thread, err}
	}()

	latestCW, err := s.repo.GetLatestContextWindow(ctx, threadID)
	if err != nil {
		<-threadCh
		if !isEmptyThread(err) {
			return nil, fmt.Errorf("failed to load latest context window for thread %s: %w", threadID, err)
		}
		return []*db.Message{}, nil
	}

	messages, err := s.recentDisplayMessagesFromCW(ctx, latestCW, limit)
	row := <-threadCh
	if err != nil {
		return nil, err
	}
	return normalizeVisualThreadWith(row.thread, row.err, threadID, messages), nil
}

// recentDisplayMessagesFromCW returns the last `limit` messages of what
// resolveMessagesFromCWOpts(cw, crossCompaction: true) would return, reading
// only as far back up the chain as it has to.
//
// The full resolution is a concatenation, oldest window first, of each
// window's own messages in seq order, each cut only by the edge to its DIRECT
// child:
//
//   - the newest window contributes all of its messages;
//   - a window whose child is a compaction contributes all of them (crossing a
//     compaction inherits the parent whole);
//   - a window whose child is a fork contributes those with seq <= the fork
//     message's seq — or none, when the fork has no fork message.
//
// Messages a window inherited from further back are never cut again, so every
// window's contribution depends on that one edge alone. The tail of the
// concatenation is therefore a walk from the newest window toward the root
// that takes the newest `need` rows of each window's contribution and stops as
// soon as `need` is met — one bounded, indexed read per window visited instead
// of a full read of every window in the chain.
//
// Same circular-chain guard as the full walk. It only fires on a cycle the
// walk actually reaches; a cycle beyond the windows the tail needs is never
// visited, so it no longer fails the read.
func (s *Service) recentDisplayMessagesFromCW(ctx context.Context, latest *db.ContextWindow, limit int) ([]*db.Message, error) {
	return s.recentDisplayMessagesBeforeFromCW(ctx, latest, 0, limit)
}

// recentDisplayMessagesBeforeFromCW is recentDisplayMessagesFromCW below a
// cursor: the last `limit` messages of the resolved transcript whose seq is
// strictly below cursorSeq (0 means no cursor). It is the scroll-back page.
//
// The resolved transcript is seq-ascending (seq is a chat-global allocator
// that a fork and a compaction both continue from), so "the messages below
// the cursor" is a prefix of it and its tail is what the walk collects: the
// cursor simply joins every window's exclusive upper bound, tightened by the
// fork cut where one applies. A window entirely above the cursor contributes
// nothing and the walk moves on to its parent.
//
// The walk reads transcript rows only: DISPLAY_STYLE_HIDDEN rows (LLM-only
// framing that messageproto.Assemble drops from every display response) are
// left out in SQL, so `limit` counts rows the transcript renders. Counting
// them made a scroll-back page come back short by its hidden rows, and a
// window of nothing but hidden rows come back empty with more history below.
// The edges of the walk read no rows (the fork cut is the fork message's
// seq, fetched by id), so leaving hidden rows out cannot move a cut.
func (s *Service) recentDisplayMessagesBeforeFromCW(ctx context.Context, latest *db.ContextWindow, cursorSeq int64, limit int) ([]*db.Message, error) {
	// Each window's contribution, collected newest window first.
	var contributions [][]*db.Message
	need := limit
	visited := make(map[string]bool)

	cw := latest
	contributes := true    // false only for a fork with no fork message
	beforeSeq := cursorSeq // exclusive upper bound on seq; 0 = unbounded
	for need > 0 {
		if visited[cw.ID] {
			return nil, fmt.Errorf("circular reference detected in CW chain at %s", cw.ID)
		}
		visited[cw.ID] = true

		if contributes {
			msgs, err := s.repo.ListRecentTranscriptMessagesInContextWindowBeforeSeq(ctx, cw.ID, beforeSeq, need)
			if err != nil {
				return nil, fmt.Errorf("failed to get messages for CW %s: %w", cw.ID, err)
			}
			contributions = append(contributions, msgs)
			need -= len(msgs)
			if need <= 0 {
				break
			}
		}

		if cw.ParentContextWindowID == nil {
			break
		}

		// What the parent contributes is decided by THIS window's edge to it,
		// and never reaches past the cursor.
		contributes, beforeSeq = true, cursorSeq
		if cw.CompactionSummaryMessageID == nil {
			// A fork: cut the parent's own messages at the fork message.
			if cw.ForkAtMessageID == nil {
				contributes = false
			} else {
				forkMsg, err := s.repo.GetMessage(ctx, *cw.ForkAtMessageID)
				if err != nil {
					return nil, fmt.Errorf("failed to get fork message %s for CW %s: %w", *cw.ForkAtMessageID, cw.ID, err)
				}
				// seq <= forkSeq, as an exclusive bound. Seqs are never
				// negative, so this is >= 1 and never reads as "unbounded".
				if bound := forkMsg.Seq + 1; cursorSeq == 0 || bound < cursorSeq {
					beforeSeq = bound
				}
			}
		}

		parent, err := s.repo.GetContextWindow(ctx, *cw.ParentContextWindowID)
		if err != nil {
			return nil, fmt.Errorf("failed to get parent CW %s: %w", *cw.ParentContextWindowID, err)
		}
		cw = parent
	}

	out := make([]*db.Message, 0, limit-max(need, 0))
	for i := len(contributions) - 1; i >= 0; i-- {
		out = append(out, contributions[i]...)
	}
	return out, nil
}

// normalizeVisualThread stamps every message's ChatID/ThreadID/WorkflowID to
// the requesting thread's own values -- the "visual thread" concept.
// Inherited messages from parent context windows appear as part of the
// current thread/chat for display purposes, so the UI doesn't show a false
// "agent handoff" when viewing a branched chat. Shared by every resolution
// path (full and bounded) so the display contract stays identical.
func (s *Service) normalizeVisualThread(ctx context.Context, threadID string, messages []*db.Message) []*db.Message {
	thread, err := s.repo.GetThread(ctx, threadID)
	return normalizeVisualThreadWith(thread, err, threadID, messages)
}

// normalizeVisualThreadWith is normalizeVisualThread with the thread row
// (or the error reading it) already in hand.
func normalizeVisualThreadWith(thread *db.Thread, err error, threadID string, messages []*db.Message) []*db.Message {
	if err != nil || thread == nil {
		// Thread might not exist yet - just normalize ThreadID without WorkflowID
		for _, msg := range messages {
			msg.ThreadID = threadID
		}
		return messages
	}

	for _, msg := range messages {
		msg.ChatID = thread.ChatID
		msg.ThreadID = threadID
		msg.WorkflowID = thread.WorkflowID
	}
	return messages
}
