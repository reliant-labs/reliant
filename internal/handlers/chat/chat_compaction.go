// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// While a chat is compacted (CompactChat) it takes no message and starts no
// other run: the summary replaces the context as it was read, so a message
// saved meanwhile would be left out of every later turn. Each path that would
// save one or start a run asks here, under the run-control lock CompactChat
// holds from its own checks to its start. What still gets through (a caller
// that went on without the lock, a card answered on a run that had died) is
// caught where the summary is saved: it is dropped when the thread has moved
// on (handlers.CompactActivity).

// errCompacting refuses what cannot happen while the chat is compacted.
var errCompacting = svcerr.FailedPrecondition("This chat is being compacted. Try again in a moment.")

// refuseWhileCompacting is errCompacting while chatID is being compacted.
//
// The compaction's row, written before its start, says when to ask Temporal; a
// chat with none under way costs one row read. Temporal has the last word, so
// a row its run did not live to end holds nothing up, and when it cannot be
// asked the answer is an error, as it is for the state of the chat's own run.
func (s *Service) refuseWhileCompacting(ctx context.Context, chatID string) error {
	if s.runs == nil {
		return nil
	}
	row, err := s.compactionRow(ctx, core.CompactionWorkflowID(chatID))
	if err != nil || row == nil || !row.Status.Live() {
		return err
	}
	// Its start may still be on its way to Temporal.
	if row.Status == db.Pending() && time.Since(row.CreatedAt) < core.StartAttemptDeadline {
		return errCompacting
	}
	return s.refuseWhileOpen(ctx, row.ID)
}

// settleCompaction is refuseWhileCompacting for a caller about to use the run
// chat names. A server from before compactions had an id of their own named the
// compaction there instead: that one is waited for like any other, and once it
// has ended the chat is given back its own run, in chat and in the database.
// Called under the run-control lock: the run given back may be starting anew.
func (s *Service) settleCompaction(ctx context.Context, chat *db.Chat) error {
	if err := s.refuseWhileCompacting(ctx, chat.ID); err != nil {
		return err
	}
	named := chat.MainThreadID()
	if s.runs == nil || named == "" {
		return nil
	}
	row, err := s.compactionRow(ctx, named)
	if err != nil || row == nil || row.WorkflowName != core.CompactWorkflowName {
		return err
	}
	if err := s.refuseWhileOpen(ctx, named); err != nil {
		return err
	}
	s.restoreOwnRun(ctx, chat, row)
	return nil
}

// settleCompactionLocked is settleCompaction for a caller that does not hold
// the run-control lock.
func (s *Service) settleCompactionLocked(ctx context.Context, chat *db.Chat) error {
	if s.runs == nil {
		return nil
	}
	release := s.runs.LockRunControl(ctx, chat.ID)
	defer release()
	return s.settleCompaction(ctx, chat)
}

// compactionRow is the workflow row of id, nil when there is none.
func (s *Service) compactionRow(ctx context.Context, id string) (*db.Workflow, error) {
	row, err := s.deps.Workflows.LoadWorkflow(ctx, id)
	if svcerr.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check whether the chat is being compacted"))
	}
	return row, nil
}

func (s *Service) refuseWhileOpen(ctx context.Context, workflowID string) error {
	state, err := s.runs.State(ctx, workflowID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
	}
	if state.Exists && state.IsRunning {
		return errCompacting
	}
	return nil
}

// restoreOwnRun makes chat name its own run again after compaction, which it
// names, has ended; and gives the compacted thread back to the run it belongs
// to. The chat's own run is its one root run that has a thread of its own id.
// When that is not exactly one, nothing is changed.
func (s *Service) restoreOwnRun(ctx context.Context, chat *db.Chat, compaction *db.Workflow) {
	own, err := s.ownRuns(ctx, chat.ID)
	if err != nil || len(own) != 1 {
		logging.ErrorContext(ctx, "A chat names an ended compaction as its run and its own run could not be told; leaving it",
			"chatID", chat.ID, "workflowID", compaction.ID, "candidates", len(own), "error", err)
		return
	}
	runID := ""
	if state, err := s.runs.State(ctx, own[0]); err == nil {
		runID = state.RunID
	}
	s.runs.RecordRun(ctx, chat.ID, own[0], runID)
	chat.WorkflowID, chat.RunID = &own[0], &runID

	owner, err := s.deps.Repo.GetWorkflowByThread(ctx, chat.ID, compaction.Thread)
	if err == nil && owner != nil {
		_, err = s.deps.Repo.UpdateThreadWorkflow(ctx, compaction.Thread, owner.ID)
	}
	if err != nil {
		logging.WarnContext(ctx, "Could not give a compacted thread back to its run",
			"chatID", chat.ID, "threadID", compaction.Thread, "error", err)
	}
	logging.InfoContext(ctx, "A chat named an ended compaction as its run; it names its own again",
		"chatID", chat.ID, "compactionID", compaction.ID, "workflowID", own[0])
}

func (s *Service) ownRuns(ctx context.Context, chatID string) ([]string, error) {
	all, err := s.deps.Repo.ListWorkflowsByChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	var own []string
	for _, wf := range all {
		if wf.ParentID != nil || wf.WorkflowName == core.CompactWorkflowName {
			continue
		}
		thread, err := s.deps.Repo.GetThread(ctx, wf.ID)
		if err != nil && !svcerr.IsNotFound(err) {
			return nil, err
		}
		if err == nil && thread != nil && thread.ChatID == chatID {
			own = append(own, wf.ID)
		}
	}
	return own, nil
}

// cancelCompactionLocked is cancelCompaction for a caller that does not hold
// the run-control lock.
func (s *Service) cancelCompactionLocked(ctx context.Context, chatID string) {
	if s.runs != nil {
		release := s.runs.LockRunControl(ctx, chatID)
		defer release()
	}
	s.cancelCompaction(ctx, chatID)
}

// cancelCompaction stops chatID's compaction, if one is under way. The
// conversation stays as it was. Best-effort: one that cannot be reached ends by
// its own timeout. Called under the run-control lock: a compaction recorded and
// not yet started is not there to cancel.
func (s *Service) cancelCompaction(ctx context.Context, chatID string) {
	id := core.CompactionWorkflowID(chatID)
	if row, err := s.deps.Workflows.LoadWorkflow(ctx, id); svcerr.IsNotFound(err) || (err == nil && (row == nil || !row.Status.Live())) {
		return
	}
	err := s.deps.Temporal.CancelWorkflow(ctx, id, "")
	var notFound *serviceerror.NotFound
	if err != nil && !errors.As(err, &notFound) {
		logging.ErrorContext(ctx, "Failed to cancel a chat's compaction", "error", err, "chatID", chatID, "workflowID", id)
	}
}
