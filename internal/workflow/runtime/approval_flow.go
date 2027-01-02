// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// defaultApprovalTimeout is how long an approval node waits for a human before
// resolving itself as "timeout".
const defaultApprovalTimeout = 1 * time.Hour

// approvalExecution is the fully-resolved description of one approval wait. The
// caller has already evaluated the node's CEL config, so this carries values
// rather than a node.
type approvalExecution struct {
	ChatID     string
	WorkflowID string
	ThreadID   string
	StepID     string
	// LoopNodeID and LoopIteration attribute the approval to the loop
	// iteration that raised it, matching what askQuestionExecution carries.
	LoopNodeID    string
	LoopIteration int
	// NodePath is the fully-qualified dotted graph position of the approval
	// node ("impl_loop.attempt.approve"). Observability only — it is passed to
	// ApprovalCreate for logging and test observation and is never written to
	// the loop_node_id column, which stays loop-scoped.
	NodePath   string
	Title      string
	TimeoutStr string
	// ToolCallID is the run's own tool call the approval is about (an
	// activation change, a machine start); empty for an approval node.
	ToolCallID string
	// ToolName is that tool call's tool; ApprovalCreate decides from it who
	// may approve (internal/approvalkind). Empty for an approval node.
	ToolName string
	// BatchID groups the approvals one step raises together; empty for one
	// raised on its own.
	BatchID string
	// ConnectionProposal is set when the approval is a propose_connection
	// card: what it asks the person to connect. It is recorded on the
	// approval, and a person approves it by making the connection, whose id
	// comes back as the output's connection_id.
	ConnectionProposal *core.ConnectionProposal
	// SecretUse is set when the approval is a run_with_secrets card: the
	// command, machine and secrets it asks to run with, recorded on the
	// approval for the typed card (never a value).
	SecretUse *core.SecretUse
	// ChangeApproval is set when the approval is a manage_change card in an
	// environment that needs a person's approval: the action the Reliant app
	// asks the control plane to grant. A person who approves it with the
	// grant in hand has its id come back as the output's
	// change_approval_grant_id.
	ChangeApproval *core.ChangeApprovalCard
	// StatusNotice is set when the approval is a manage_status_notice card:
	// what it shows. It is approved only with the control plane's grant, whose
	// id comes back as the output's status_notice_grant_id.
	StatusNotice *core.StatusNoticeCard
	// StandingApproval is set when the owner's approvals setting already
	// approves the call: ApprovalCreate records the approval as decided and
	// answers AlreadyResolved, so nothing is shown or waited on. The commands
	// are those of any approval found resolved, so it needs no version marker.
	StandingApproval *core.StandingApproval
	// InputCard is set when the approval is the card of a tool call that
	// paused for a person's input: toolinput.ApprovalMetadata, its options
	// and markdown body. Never the paused call's request state.
	InputCard map[string]interface{}
	// Unattended is true when the run has no human to act on an approval.
	Unattended bool
	// WaitWhenUnattended is the node's when_unattended: wait. In an
	// unattended run the approval is then created for the run owner and
	// waited on, up to its timeout (capped at model.MaxUnattendedWait),
	// instead of resolving at once. Absent (false) in every history recorded
	// before it, so those replay down the auto-resolve path unchanged.
	WaitWhenUnattended bool
	Logger             log.Logger
}

// unattendedApprovalChangeID gates auto-resolving approvals in unattended runs
// with workflow.GetVersion: histories recorded before it created an approval
// row and waited on a timer, which the new path would not replay.
const unattendedApprovalChangeID = "unattended-approval-auto-resolve"

// approvalStatusUnattended is the status an approval node resolves to when no
// human was available. It is neither "approved" nor "denied": nobody decided.
// Every builtin gates on status == 'approved', so it takes the not-approved
// branch without a fabricated denial reason.
const approvalStatusUnattended = "unattended"

// autoResolveUnattendedApproval mirrors autoResolveUnattendedQuestion: it
// decides nothing on anyone's behalf and is labelled as auto-resolved.
func autoResolveUnattendedApproval() map[string]interface{} {
	return map[string]interface{}{
		"approval_id":   "",
		"status":        approvalStatusUnattended,
		"action_taken":  "",
		"auto_resolved": true,
		"resolved_by":   UnattendedResolver,
		"record": UnattendedMarker + " no human is available in this run — this approval " +
			"was NOT granted and NOT denied; it was resolved without a decision.",
	}
}

// approvalExecutionFromNode evaluates an approval node's config and returns the
// resolved wait description. Every caller — top level, sub-workflow body,
// sequential loop body, parallel loop body — resolves the same way, so the
// title/timeout CEL and the "is this actually an approval node" check live here
// rather than being restated at each call site.
func approvalExecutionFromNode(
	node *reliantv1.Node,
	nodeOutputs map[string]interface{},
	workflowInputs map[string]interface{},
	workflowID string,
	workflowName string,
	iterCtx map[string]interface{},
	loopOutputs map[string]interface{},
	execContext *ExecutionContext,
	chatID string,
	loopNodeID string,
	loopIteration int,
	nodePath string,
	logger log.Logger,
) (approvalExecution, error) {
	evalResult, err := EvaluateNodeConfig(
		node, nodeOutputs, workflowID, workflowName,
		workflowInputs, iterCtx, loopOutputs, execContext,
	)
	if err != nil {
		return approvalExecution{}, fmt.Errorf("failed to evaluate approval node config: %w", err)
	}

	args := model.GetApprovalArgs(evalResult)
	if args == nil {
		return approvalExecution{}, fmt.Errorf("expected approval node, got %s", model.NodeType(node))
	}

	threadID := ""
	if execContext != nil {
		threadID = execContext.Thread
	}

	return approvalExecution{
		ChatID:        chatID,
		WorkflowID:    workflowID,
		ThreadID:      threadID,
		StepID:        node.GetId(),
		LoopNodeID:    loopNodeID,
		LoopIteration: loopIteration,
		NodePath:      nodePath,
		Title:         model.CelStringValue(args.GetTitle()),
		TimeoutStr:    model.CelStringValue(args.GetTimeout()),
		Unattended:    IsUnattended(workflowInputs),
		// The node's own opt-in, evaluated (a template may choose it).
		WaitWhenUnattended: model.WaitsWhenUnattended(model.CelStringValue(args.GetWhenUnattended())),
		Logger:             logger,
	}, nil
}

// executeApprovalSignalFlow creates an approval record via the ApprovalCreate
// activity and then blocks on a Temporal signal from the gRPC approval service,
// or on a timeout, whichever comes first.
//
// IDENTITY. Each wait must be addressable on its own, or one loop iteration's
// approval could be satisfied by another's signal. Two things make that true,
// and neither depends on a name this package builds:
//
//   - The approval record's idempotency key is
//     "<temporal workflow id>:<temporal run id>:<temporal activity id>"
//     (ApprovalCreateActivity), and Temporal assigns a fresh, deterministic
//     activity id to every ExecuteActivity in a run — including ones issued
//     from separate workflow.Go goroutines, as parallel loop iterations are.
//     So a second iteration reaching the same node scheduling a second
//     ApprovalCreate gets a distinct entity id and therefore a distinct row.
//     The ids start again in the next run, hence the run id; an existing row
//     is also checked against the request before it is used.
//   - The signal channel is named for the resulting approval id, a per-row
//     UUID, so a signal for iteration 0 cannot wake iteration 1.
//
// Retry safety comes from the same key: a retried attempt has the same run and
// activity id, so the existing row is found, and a resolved one short-circuits
// the wait instead of creating a duplicate. A Temporal reset is a new run: if
// it goes back to before ApprovalCreate completed, the person is asked again.
func executeApprovalSignalFlow(ctx workflow.Context, input approvalExecution) (map[string]interface{}, error) {
	// Unattended: never create the approval row, never wait. Nobody can act on
	// it, so it would only be a gate that resolves "timeout" after an hour.
	//
	// Unless the node opted in with when_unattended: wait. Then the approval
	// is created on the run's chat like any other (the chat's owner, the
	// automation's owner, sees it in their Inbox, and the run's blocked
	// workflow event fires), and waited on up to its timeout. That path
	// consults no version marker: it is the same command sequence an attended
	// approval records, so it replays on any worker.
	if input.Unattended && !input.WaitWhenUnattended &&
		workflow.GetVersion(ctx, unattendedApprovalChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		input.Logger.Info("[Unattended] approval auto-resolved with no decision",
			"stepID", input.StepID, "loopNodeID", input.LoopNodeID, "loopIteration", input.LoopIteration)
		return autoResolveUnattendedApproval(), nil
	}

	timeout := defaultApprovalTimeout
	if input.TimeoutStr != "" {
		if parsed, parseErr := time.ParseDuration(input.TimeoutStr); parseErr == nil {
			timeout = parsed
		}
	}
	if input.Unattended && input.WaitWhenUnattended {
		timeout = capUnattendedWait(timeout, input.Logger, input.StepID)
	}

	temporalWorkflowID := workflow.GetInfo(ctx).WorkflowExecution.ID

	createCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: humanWaitCreateMaxAttempts,
		},
	})

	createInput := map[string]interface{}{
		"chat_id":              input.ChatID,
		"workflow_id":          input.WorkflowID,
		"temporal_workflow_id": temporalWorkflowID,
		"thread_id":            input.ThreadID,
		"step_id":              input.StepID,
		"loop_node_id":         input.LoopNodeID,
		"loop_iteration":       input.LoopIteration,
		"node_path":            input.NodePath,
		"title":                input.Title,
		"timeout":              input.TimeoutStr,
	}
	if input.ToolCallID != "" {
		createInput["tool_call_id"] = input.ToolCallID
	}
	// An activity's input is not part of what a replay compares (only its
	// type is), so adding this key needs no version marker.
	if input.ToolName != "" {
		createInput["tool_name"] = input.ToolName
	}
	if input.BatchID != "" {
		createInput["batch_id"] = input.BatchID
	}
	if input.ConnectionProposal != nil {
		createInput["connection_proposal"] = input.ConnectionProposal
	}
	if input.SecretUse != nil {
		createInput["secret_use"] = input.SecretUse
	}
	if input.ChangeApproval != nil {
		createInput["change_approval"] = input.ChangeApproval
	}
	if input.StatusNotice != nil {
		createInput["status_notice"] = input.StatusNotice
	}
	if input.StandingApproval != nil {
		createInput["standing_approval"] = input.StandingApproval
	}
	// ApprovalCreate records these keys in the approval's metadata
	// (handlers.ApprovalCreateInput.Options / BodyMarkdown / Arguments). An
	// older worker's ApprovalCreate ignores arguments, so the card shows the
	// summary alone, as before.
	for _, key := range []string{"options", "body_markdown", "arguments"} {
		if v, ok := input.InputCard[key]; ok {
			createInput[key] = v
		}
	}

	var createOutput struct {
		ApprovalID      string `json:"approval_id"`
		AlreadyResolved bool   `json:"already_resolved"`
		Status          string `json:"status"`
		ActionTaken     string `json:"action_taken"`
		ConnectionID    string `json:"connection_id,omitempty"`
		ChangeGrantID   string `json:"change_approval_grant_id,omitempty"`
		NoticeGrantID   string `json:"status_notice_grant_id,omitempty"`
	}
	if err := workflow.ExecuteActivity(createCtx, "ApprovalCreate", createInput).Get(ctx, &createOutput); err != nil {
		return nil, fmt.Errorf("ApprovalCreate activity failed: %w", err)
	}

	// Already resolved (idempotency on replay): return without waiting.
	if createOutput.AlreadyResolved {
		output := map[string]interface{}{
			"approval_id":  createOutput.ApprovalID,
			"status":       createOutput.Status,
			"action_taken": createOutput.ActionTaken,
		}
		if createOutput.ConnectionID != "" {
			output["connection_id"] = createOutput.ConnectionID
		}
		if createOutput.ChangeGrantID != "" {
			output["change_approval_grant_id"] = createOutput.ChangeGrantID
		}
		if createOutput.NoticeGrantID != "" {
			output[core.ApprovalMetadataStatusNoticeGrant] = createOutput.NoticeGrantID
		}
		return output, nil
	}

	signalName := "signal.approval." + createOutput.ApprovalID
	signalCh := workflow.GetSignalChannel(ctx, signalName)

	timeoutCtx, cancelTimer := withScopedCancel(ctx)
	timeoutFuture := workflow.NewTimer(timeoutCtx, timeout)

	selector := workflow.NewSelector(ctx)

	var status, actionTaken, denialReason, connectionID, changeGrantID, noticeGrantID string

	selector.AddReceive(signalCh, func(ch workflow.ReceiveChannel, more bool) {
		var signalData map[string]interface{}
		ch.Receive(ctx, &signalData)
		// The owner's current sign-in, when the owner decided
		// (run_session.go): the call the card was for acts with it.
		runSessionFrom(ctx).offerFromSignal(ctx, signalData)
		if s, ok := signalData["status"].(string); ok {
			status = s
		} else {
			status = "approved" // default if signal data is missing status
		}
		if at, ok := signalData["action_taken"].(string); ok {
			actionTaken = at
		}
		if dr, ok := signalData["denial_reason"].(string); ok {
			denialReason = dr
		}
		if id, ok := signalData["connection_id"].(string); ok {
			connectionID = id
		}
		if id, ok := signalData["change_approval_grant_id"].(string); ok {
			changeGrantID = id
		}
		if id, ok := signalData[core.ApprovalMetadataStatusNoticeGrant].(string); ok {
			noticeGrantID = id
		}
		cancelTimer()
	})

	selector.AddFuture(timeoutFuture, func(f workflow.Future) {
		status = "timeout"
	})

	selector.Select(ctx)

	if status == "timeout" {
		resolveInput := map[string]interface{}{
			"approval_id": createOutput.ApprovalID,
			"status":      "timeout",
		}
		var closed closedApproval
		if err := workflow.ExecuteActivity(closeCardContext(ctx), "ApprovalResolve", resolveInput).Get(ctx, &closed); err != nil {
			input.Logger.Warn("[Approval] Failed to resolve approval as timeout in DB",
				"stepID", input.StepID,
				"approvalID", createOutput.ApprovalID,
				"error", err,
			)
		} else if d := closed.Decision; d != nil && takesSavedDecision(ctx) {
			status, actionTaken, denialReason = d.Status, d.ActionTaken, d.DenialReason
			connectionID, changeGrantID = d.ConnectionID, d.ChangeGrantID
		}
	}

	output := map[string]interface{}{
		"approval_id":  createOutput.ApprovalID,
		"status":       status,
		"action_taken": actionTaken,
	}
	if denialReason != "" {
		output["denial_reason"] = denialReason
	}
	if connectionID != "" {
		output["connection_id"] = connectionID
	}
	if changeGrantID != "" {
		output["change_approval_grant_id"] = changeGrantID
	}
	if noticeGrantID != "" {
		output[core.ApprovalMetadataStatusNoticeGrant] = noticeGrantID
	}

	return output, nil
}
