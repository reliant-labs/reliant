package chat

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/model"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

const builtinCompactWorkflow = "builtin://compact"

// CompactChat triggers manual context compaction for a chat
func (s *Service) CompactChat(
	ctx context.Context,
	req *connect.Request[reliantv1.CompactChatRequest],
) (*connect.Response[reliantv1.CompactChatResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.ChatId == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if req.Msg.ThreadId == "" {
		return nil, svcerr.InvalidArgument("thread_id is required")
	}

	// Get chat to verify ownership
	chat, err := s.chatRows().GetChatRow(ctx, req.Msg.ChatId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	if !authz.CanOwnChat(ctx, userID, chat) {
		return nil, svcerr.NotFound("chat")
	}

	threadToCompact := req.Msg.ThreadId
	if err := s.requireThreadInChat(ctx, req.Msg.ChatId, threadToCompact); err != nil {
		return nil, err
	}

	// Check if there are any messages to compact on the specified thread
	messages, err := s.deps.Repo.ListMessages(ctx, req.Msg.ChatId, db.MessageListOptions{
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
	inputs, err := s.compactInputs(ctx, chat.ID, threadToCompact)
	if err != nil {
		return nil, err
	}
	userJWT, _ := auth.GetUserJWT(chat.UserID)

	// Start the compact workflow with a new UUID
	workflowID := workflow.NewWorkflowID()

	workflowOptions := client.StartWorkflowOptions{
		ID:                       workflowID,
		TaskQueue:                workflow.SharedTaskQueue,
		WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING,
		WorkflowExecutionTimeout: workflow.WorkflowExecutionTimeout,
		WorkflowTaskTimeout:      workflow.DynamicWorkflowTaskTimeout,
	}

	// Compact workflow uses the specified thread
	workflowInput := v2.WorkflowInput{
		ChatID:       req.Msg.ChatId,
		WorkflowName: builtinCompactWorkflow,
		Inputs:       inputs,
		ExecContext: &v2.ExecutionContext{
			WorkflowID:   workflowID,
			ChatID:       req.Msg.ChatId,
			WorkflowName: builtinCompactWorkflow,
			Thread:       threadToCompact,
			ThreadMode:   model.ThreadModeInherit,
			UserJWT:      userJWT,
		},
		Trigger: launch.LoadChatTrigger(ctx, s.triggerReads(), req.Msg.ChatId),
	}

	workflowRun, err := s.startChatRun(ctx, workflowOptions, workflowInput)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to start compaction"))
	}

	runID := workflowRun.GetRunID()
	s.runs.RecordRun(ctx, req.Msg.ChatId, workflowID, runID)

	return connect.NewResponse(&reliantv1.CompactChatResponse{
		ChatId:     req.Msg.ChatId,
		WorkflowId: workflowID,
		RunId:      runID,
		Status:     "compacting",
		Message:    "Context compaction started",
	}), nil
}

// compactInputs are the inputs of a compaction of threadID: the thread, and
// what says which provider and account serve the chat now, as its next turn's
// run would have them (its model, its provider binding, its limit and funding
// policy). The rest of the request is the thread's last turn's.
func (s *Service) compactInputs(ctx context.Context, chatID, threadID string) (map[string]interface{}, error) {
	chat, err := s.chatViews().GetChat(ctx, chatID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	inputs := map[string]interface{}{"thread": threadID}
	sel, err := s.selections().Get(ctx, chatID)
	if err != nil {
		// As chatProvider: unknown is no choice, never a guess.
		logging.WarnContext(ctx, "Could not read the chat's selected model; compacting on the thread's last one", "chatID", chatID, "error", err)
	} else if sel != nil && sel.Params["model"] != nil {
		inputs["model"] = sel.Params["model"]
	}
	s.refreshChatProvider(ctx, chat.UserID, chat, builtinCompactWorkflow, inputs)
	s.refreshProviderPolicy(ctx, chat, inputs)
	return inputs, nil
}
