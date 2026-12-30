// Copyright (c) 2025 Reliant Labs
package runs

import (
	"context"
	"errors"
	"fmt"

	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// EndForDelete ends workflowID, the run or the compaction of a chat whose rows
// are about to be deleted, and reports whether it was open. It stops the run
// as Terminate does: a cooperative cancel, so its finally: runs while the rows
// it reads are still there, and a hard terminate only for a run that does not
// acknowledge in time.
//
// Unlike Terminate, it returns nil only once Temporal has said that the
// execution is closed, or that there is none. A Temporal that cannot be
// reached and a run still in its completion code (core.ErrRunStillEnding) are
// errors: the caller keeps the rows and asks again later, or ends a run it has
// waited for long enough with TerminateForDelete.
func (s *Service) EndForDelete(ctx context.Context, chatID, workflowID string) (bool, error) {
	state, err := s.State(ctx, workflowID)
	if err != nil {
		return false, err
	}
	if !state.IsRunning {
		return false, nil
	}
	if !s.cancelCooperatively(ctx, stopTarget{chatID: chatID, workflowID: workflowID}) {
		if err := s.TerminateForDelete(ctx, workflowID); err != nil {
			return false, err
		}
		return true, nil
	}
	if state, err = s.State(ctx, workflowID); err != nil {
		return false, err
	}
	if state.IsRunning {
		return false, fmt.Errorf("run %s: %w", workflowID, core.ErrRunStillEnding)
	}
	return true, nil
}

// TerminateForDelete ends workflowID at once, whatever it is doing: nothing
// more of it runs, its finally: included. Like EndForDelete it returns nil only
// once Temporal has said that the execution is closed, or that there is none.
func (s *Service) TerminateForDelete(ctx context.Context, workflowID string) error {
	terminator, ok := s.temporal.(TemporalTerminator)
	if !ok {
		return errors.New("temporal client cannot terminate workflows")
	}
	var closed *serviceerror.NotFound
	if err := terminator.TerminateWorkflow(ctx, workflowID, "", "The chat is being deleted"); err != nil && !errors.As(err, &closed) {
		return fmt.Errorf("terminate run %s: %w", workflowID, err)
	}
	// The rows may stay for now, if another run of the project does not end: a
	// row left live would read as a run that died.
	if err := s.markTerminated(ctx, workflowID); err != nil {
		return err
	}
	state, err := s.State(ctx, workflowID)
	if err != nil {
		return err
	}
	if state.IsRunning {
		return fmt.Errorf("run %s is still open after it was terminated", workflowID)
	}
	return nil
}
