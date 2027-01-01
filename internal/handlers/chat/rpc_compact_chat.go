package chat

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/model"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// CompactChat starts a compaction of one of a chat's threads, "" being its main
// thread. The compaction runs beside the chat's own run, never as it: it has the
// chat's one compaction id (core.CompactionWorkflowID), and the chat goes on
// naming its own run. While it runs the chat takes no message
// (chat_compaction.go).
func (s *Service) CompactChat(
	ctx context.Context,
	req *connect.Request[reliantv1.CompactChatRequest],
) (*connect.Response[reliantv1.CompactChatResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.ChatId == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}

	// Get chat to verify ownership
	row, err := s.chatRows().GetChatRow(ctx, req.Msg.ChatId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	if !authz.CanOwnChat(ctx, userID, row) {
		return nil, svcerr.NotFound("chat")
	}

	// From the checks to the start, so no message is saved and no run starts
	// in between. Refused without the lock: that is what the lock is for.
	release, err := s.runs.TryLockRunControl(ctx, req.Msg.ChatId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Unavailable("this chat cannot be compacted right now; try again"))
	}
	defer release()

	chat, err := s.chatViews().GetChat(ctx, req.Msg.ChatId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	// Before the compaction is recorded (startCompaction).
	if err := s.refuseWhileHeld(ctx, chat.ID); err != nil {
		return nil, err
	}
	if err := s.settleCompaction(ctx, chat); err != nil {
		return nil, err
	}

	threadToCompact := req.Msg.ThreadId
	if threadToCompact == "" {
		threadToCompact = chat.MainThreadID()
	}
	if threadToCompact == "" {
		return nil, svcerr.FailedPrecondition("cannot compact: this chat has not started")
	}
	if err := s.requireThreadInChat(ctx, chat.ID, threadToCompact); err != nil {
		return nil, err
	}

	// Check if there are any messages to compact on the specified thread
	messages, err := s.deps.Repo.ListMessages(ctx, chat.ID, db.MessageListOptions{
		Thread: &threadToCompact,
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check messages"))
	}

	if len(messages) == 0 {
		return nil, svcerr.FailedPrecondition("cannot compact: thread has no messages")
	}

	// Check if a workflow is already running - use Temporal as source of truth
	if workflowID := chat.MainThreadID(); workflowID != "" {
		temporalState, err := s.runs.State(ctx, workflowID)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
		}
		if temporalState.Exists && temporalState.IsRunning {
			return nil, svcerr.FailedPrecondition("cannot compact while a workflow is running")
		}
	}

	// A compaction repeats the thread's last model request, so it needs one.
	// The thread records it as it takes a turn; one last active before turns
	// were recorded has none until its next.
	if _, found, err := s.deps.LastRequests.GetThreadRequestSnapshot(ctx, threadToCompact); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check the thread's last request"))
	} else if !found {
		return nil, svcerr.FailedPrecondition("This conversation can't be compacted yet. Send a message first, then compact it.")
	}
	trigger, err := launch.LoadChatTrigger(ctx, s.triggerReads(), chat.ID)
	if err != nil {
		return nil, err
	}
	inputs := s.compactInputs(ctx, chat, threadToCompact)
	execContext := &v2.ExecutionContext{
		WorkflowID:   core.CompactionWorkflowID(chat.ID),
		ChatID:       chat.ID,
		WorkflowName: core.CompactWorkflowName,
		Thread:       threadToCompact,
		ThreadMode:   model.ThreadModeInherit,
	}
	s.handSession(ctx, chat, execContext, inputs)

	runID, err := s.startCompaction(ctx, chat, v2.WorkflowInput{
		ChatID:       chat.ID,
		WorkflowName: core.CompactWorkflowName,
		Inputs:       inputs,
		ExecContext:  execContext,
		Trigger:      trigger,
	})
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&reliantv1.CompactChatResponse{
		ChatId:     chat.ID,
		WorkflowId: core.CompactionWorkflowID(chat.ID),
		RunId:      runID,
		Status:     "compacting",
		Message:    "Context compaction started",
	}), nil
}

// compactionExecutionTimeout is when Temporal ends a compaction that did not
// end by itself. The compact workflow's own timeout (30m, workflow/builtin)
// ends it before, and tells the chat; this one also holds with no worker to run
// it, and the chat takes messages again.
const compactionExecutionTimeout = 35 * time.Minute

// startCompaction records chat's compaction and starts it, and returns its run
// id. The record comes first: it is what a send reads to know of the compaction
// (refuseWhileCompacting). Called under the run-control lock.
func (s *Service) startCompaction(ctx context.Context, chat *db.Chat, input v2.WorkflowInput) (string, error) {
	workflowID := input.ExecContext.WorkflowID
	// The last compaction writes how it ended just before its run closes.
	if err := s.refuseWhileOpen(ctx, workflowID); err != nil {
		return "", err
	}
	recordedAt := time.Now().UTC()
	if err := s.deps.Repo.StartCompaction(ctx, &db.Workflow{
		ID:           workflowID,
		ChatID:       chat.ID,
		WorkflowName: core.CompactWorkflowName,
		Thread:       input.ExecContext.Thread,
		Status:       db.Pending(),
		CreatedAt:    recordedAt,
		OwnerUserID:  &chat.UserID,
	}); err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to start compaction"))
	}

	// Counted from the record, which is read as a start on its way until then.
	startCtx, cancel := context.WithDeadline(ctx, recordedAt.Add(core.StartAttemptDeadline))
	defer cancel()
	run, err := s.startChatRun(startCtx, client.StartWorkflowOptions{
		ID:                       workflowID,
		TaskQueue:                workflow.SharedTaskQueue,
		WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL,
		// Without it the SDK returns the open run as if it had started it.
		WorkflowExecutionErrorWhenAlreadyStarted: true,
		WorkflowExecutionTimeout:                 compactionExecutionTimeout,
		WorkflowTaskTimeout:                      workflow.DynamicWorkflowTaskTimeout,
	}, input)
	if err != nil {
		s.endFailedCompactionStart(ctx, workflowID, err)
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to start compaction"))
	}
	if _, err := s.deps.Repo.CompareAndSwapWorkflowStatus(ctx, workflowID, db.Active(), db.Pending()); err != nil {
		// The run's own "started" does it.
		logging.WarnContext(ctx, "Failed to mark a started compaction active", "error", err, "chatID", chat.ID)
	}
	return run.GetRunID(), nil
}

// endFailedCompactionStart ends the record of a compaction whose start failed
// with cause, unless Temporal has it all the same, or cannot say: then the
// record stays, and whoever reads it asks Temporal again. It outlives the
// request, whose deadline may be what failed the start.
func (s *Service) endFailedCompactionStart(ctx context.Context, workflowID string, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	state, err := s.runs.State(ctx, workflowID)
	if err == nil && !state.IsRunning {
		_, err = s.deps.Repo.CompareAndSwapWorkflowStatus(ctx, workflowID, db.Failed(), db.Pending())
	}
	logging.WarnContext(ctx, "A compaction could not be started", "error", cause, "workflowID", workflowID, "running", state.IsRunning, "recordError", err)
}

// compactInputs are the inputs of a compaction of chat's threadID: the thread, and
// what says which provider and account serve the chat now, as its next turn's
// run would have them (its model, its provider binding, its limit and funding
// policy). The rest of the request is the thread's last turn's.
func (s *Service) compactInputs(ctx context.Context, chat *db.Chat, threadID string) map[string]interface{} {
	inputs := map[string]interface{}{"thread": threadID}
	sel, err := s.selections().Get(ctx, chat.ID)
	if err != nil {
		// As chatProvider: unknown is no choice, never a guess.
		logging.WarnContext(ctx, "Could not read the chat's selected model; compacting on the thread's last one", "chatID", chat.ID, "error", err)
	} else if sel != nil && sel.Params["model"] != nil {
		inputs["model"] = sel.Params["model"]
	}
	s.refreshChatProvider(ctx, chat.UserID, chat, core.CompactWorkflowName, inputs)
	s.refreshProviderPolicy(ctx, chat, inputs)
	return inputs
}
