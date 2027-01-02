// Copyright (c) 2025 Reliant Labs
//
// Temporal workflow/activity code. The exported functions are registered with
// the Temporal SDK by name and invoked by the runtime, not through a Go
// interface a caller could substitute. Determinism constraints, not an
// interface, define this boundary.
//
//forge:exclude-contract: Temporal activity implementations; the shape is dictated by the Temporal SDK
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// ============================================================================
// TYPES (strongly typed inputs/outputs)
// ============================================================================

// ApprovalCreateInput is the input for the ApprovalCreate activity.
type ApprovalCreateInput struct {
	ChatID             string `json:"chat_id" reliant:"-"`
	WorkflowID         string `json:"workflow_id" reliant:"-"`
	TemporalWorkflowID string `json:"temporal_workflow_id" reliant:"-"`
	ThreadID           string `json:"thread_id,omitempty" reliant:"-"`
	StepID             string `json:"step_id" reliant:"-"`
	// LoopNodeID/LoopIteration identify the loop iteration that raised this
	// approval, mirroring QuestionCreateInput. An approval inside a loop body
	// is otherwise indistinguishable from the same node at the top level.
	LoopNodeID    string `json:"loop_node_id,omitempty" reliant:"-"`
	LoopIteration int    `json:"loop_iteration,omitempty" reliant:"-"`
	// NodePath is the fully-qualified dotted graph position of the approval
	// node. It is carried for observability and is deliberately NOT persisted:
	// the approvals/questions rows key on LoopNodeID, which means loop-scoped
	// identity, not graph path.
	NodePath string `json:"node_path,omitempty" reliant:"-"`
	Title    string `json:"title" reliant:"-"`
	Timeout  string `json:"timeout,omitempty" reliant:"-"` // Duration string, e.g. "1h"
	// ToolCallID is the run's own tool call this approval is about (an
	// activation change, a machine start); empty for a workflow approval
	// node. Its approval is APPROVAL_TYPE_TOOL_CALL: the run answers the call
	// itself, approved or denied.
	ToolCallID string `json:"tool_call_id,omitempty" reliant:"-"`
	// ToolName is that tool call's tool, which decides who may approve it
	// (approvalkind.For: a trigger change needs manage, the machine the
	// owner). Empty for a workflow approval node, and from workflow code
	// that predates the field, whose tool-call approval is then owner-only.
	ToolName string `json:"tool_name,omitempty" reliant:"-"`
	// BatchID is shared by the approvals one step raised together, so they
	// can be decided together. Empty for an approval raised on its own.
	BatchID string `json:"batch_id,omitempty" reliant:"-"`
	// ConnectionProposal is set for a propose_connection card: what it asks
	// the person to connect. It is recorded in the approval's metadata,
	// where ApprovalService reads it to require, and check, the connection
	// the person made.
	ConnectionProposal *core.ConnectionProposal `json:"connection_proposal,omitempty" reliant:"-"`
	// SecretUse is set for a run_with_secrets card: the command, machine and
	// secrets it asks to run with (names only). It is recorded in the
	// approval's metadata, where ApprovalService reads it for the typed card
	// and to approve it only on its own.
	SecretUse *core.SecretUse `json:"secret_use,omitempty" reliant:"-"`
	// ChangeApproval is set for a manage_change card in an environment that
	// needs a person's approval: the action the Reliant app asks the control
	// plane to grant before approving. Recorded in the approval's metadata.
	ChangeApproval *core.ChangeApprovalCard `json:"change_approval,omitempty" reliant:"-"`
	// StatusNotice is set for a manage_status_notice card. Recorded in the
	// approval's metadata, where ApprovalService reads it to show it, and to
	// approve it only on its own, by the owner, with the control plane's
	// grant.
	StatusNotice *core.StatusNoticeCard `json:"status_notice,omitempty" reliant:"-"`
	// StandingApproval is set for a call the owner's approvals setting
	// already approves (automationpolicy.ApprovalSkipAll): the approval is
	// recorded as approved, by that person through that setting, and never
	// shown as a card.
	StandingApproval *core.StandingApproval `json:"standing_approval,omitempty" reliant:"-"`
	// Options and BodyMarkdown are set for the card of a tool call that
	// paused for a person's input (toolinput.ApprovalMetadata): the choices
	// it offers and the markdown it shows. They are recorded in the
	// approval's metadata under the same keys, where ApprovalService reads
	// them back and checks a decision's action_taken against Options.
	Options      []ApprovalOptionInput `json:"options,omitempty" reliant:"-"`
	BodyMarkdown string                `json:"body_markdown,omitempty" reliant:"-"`
	// Arguments is the call's full arguments (JSON) when BodyMarkdown shows
	// them cut short (toolinput.ApprovalMetadata), recorded under the same
	// key so the card can show them in full (Approval.call_arguments).
	Arguments string `json:"arguments,omitempty" reliant:"-"`
}

// ApprovalOptionInput is one choice on an input card, in
// toolinput.ApprovalMetadata's shape.
type ApprovalOptionInput struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Denies      bool   `json:"denies"`
}

// ApprovalCreateOutput is the output from the ApprovalCreate activity.
type ApprovalCreateOutput struct {
	ApprovalID      string `json:"approval_id"`
	AlreadyResolved bool   `json:"already_resolved"`
	Status          string `json:"status"`       // Only set if AlreadyResolved
	ActionTaken     string `json:"action_taken"` // Only set if AlreadyResolved
	// ConnectionID is the connection a person made to approve a connection
	// proposal. Only set if AlreadyResolved.
	ConnectionID string `json:"connection_id,omitempty"`
	// ChangeApprovalGrantID is the control plane's grant a person approved a
	// Forge Change card with. Only set if AlreadyResolved.
	ChangeApprovalGrantID string `json:"change_approval_grant_id,omitempty"`
	// StatusNoticeGrantID is the grant the owner approved a status notice
	// card with. Only set if AlreadyResolved.
	StatusNoticeGrantID string `json:"status_notice_grant_id,omitempty"`
}

// ApprovalResolveInput is the input for the ApprovalResolve activity.
type ApprovalResolveInput struct {
	ApprovalID string `json:"approval_id" reliant:"-"`
	Status     string `json:"status" reliant:"-"` // "timeout"
}

// ApprovalResolveOutput is the output from the ApprovalResolve activity.
type ApprovalResolveOutput struct {
	Success bool `json:"success"`
	// Decision is the person's decision that was saved first, which the close
	// kept; nil when there was none.
	Decision *ApprovalDecision `json:"decision,omitempty"`
}

// ApprovalDecision is what a person decided about an approval, as the run that
// waits for it is told.
type ApprovalDecision struct {
	Status                string `json:"status"`
	ActionTaken           string `json:"action_taken,omitempty"`
	DenialReason          string `json:"denial_reason,omitempty"`
	ConnectionID          string `json:"connection_id,omitempty"`
	ChangeApprovalGrantID string `json:"change_approval_grant_id,omitempty"`
}

// ============================================================================
// ACTIVITY: ApprovalCreateActivity
// ============================================================================

// ApprovalCreateActivity creates an approval record in the DB and returns immediately.
// The workflow then waits on a signal channel for resolution — no polling needed.
type ApprovalCreateActivity struct {
	repo      ApprovalCreateStore
	writes    ApprovalWriter
	approvals ApprovalLookup
	runEvents runevents.Store
}

// NewApprovalCreateActivity creates a new ApprovalCreateActivity
func NewApprovalCreateActivity(deps ApprovalCreateDeps) *ApprovalCreateActivity {
	return &ApprovalCreateActivity{repo: deps.Repo, writes: deps.ApprovalWrites, approvals: deps.Approvals, runEvents: deps.RunEvents}
}

// Name returns the activity name for registration
func (a *ApprovalCreateActivity) Name() string {
	return "ApprovalCreate"
}

// DisplayName returns human-readable name for UI
func (a *ApprovalCreateActivity) DisplayName() string {
	return "ApprovalCreate"
}

// Description returns what the activity does
func (a *ApprovalCreateActivity) Description() string {
	return "Create approval record and return immediately (signal-based)"
}

// Category returns the activity category for UI grouping
func (a *ApprovalCreateActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute creates the approval record. If an earlier attempt of this activity
// already raised it (idempotency), it returns that one. If it is already
// resolved, AlreadyResolved=true is returned so the workflow can skip signal
// waiting. An approval is only ever returned to the request it was raised for
// (approvalMismatch); anything else gets a card of its own, the same one on
// every attempt.
func (a *ApprovalCreateActivity) Execute(ctx context.Context, input ApprovalCreateInput) (ApprovalCreateOutput, error) {
	logger := activity.GetLogger(ctx)

	// Get activity info from Temporal for idempotency key
	activityInfo := activity.GetInfo(ctx)
	activityID := activityInfo.ActivityID
	workflowID := activityInfo.WorkflowExecution.ID

	runID := activityInfo.WorkflowExecution.RunID

	// The run id is part of the key: activity ids start again in every run of
	// a workflow id (a new run of the chat, a continue-as-new).
	entityID := fmt.Sprintf("%s:%s:%s", workflowID, runID, activityID)

	logger.Debug("[ApprovalCreate] Creating approval record",
		"chatID", input.ChatID,
		"workflowID", workflowID,
		"entityID", entityID)

	// Generate approval ID and create record
	approvalID := uuid.New().String()

	// IDEMPOTENCY: Check if an earlier attempt already created this approval.
	existingApproval, err := a.approvals.GetApprovalByEntityID(ctx, entityID)
	if err != nil {
		return ApprovalCreateOutput{}, fmt.Errorf("failed to look up the approval: %w", err)
	}
	if existingApproval != nil {
		if field := approvalMismatch(existingApproval, input, runID); field != "" {
			logger.Warn("[ApprovalCreate] Existing approval is for another request; using this request's own",
				"approvalID", existingApproval.ID, "entityID", entityID, "mismatch", field)
			// entity_id is unique, so this request's card needs another key:
			// the same one on every attempt, or a retry would ask again.
			entityID = replacementEntityID(entityID, input)
			existingApproval, err = a.approvals.GetApprovalByEntityID(ctx, entityID)
			if err != nil {
				return ApprovalCreateOutput{}, fmt.Errorf("failed to look up the approval: %w", err)
			}
			if existingApproval != nil {
				if field := approvalMismatch(existingApproval, input, runID); field != "" {
					// Another attempt would find the same two rows.
					return ApprovalCreateOutput{}, temporal.NewNonRetryableApplicationError(
						fmt.Sprintf("approval %s holds this request's key but is for another request (%s)", existingApproval.ID, field),
						"ApprovalKeyTaken", nil)
				}
			}
		}
	} else {
		// A worker of the previous release keyed the row without the run id.
		// Delete this lookup once no activity it started can still be retried.
		legacyID := fmt.Sprintf("%s:%s", workflowID, activityID)
		existingApproval, err = a.approvals.GetApprovalByEntityID(ctx, legacyID)
		if err != nil {
			return ApprovalCreateOutput{}, fmt.Errorf("failed to look up the approval: %w", err)
		}
		if existingApproval != nil {
			if field := approvalMismatch(existingApproval, input, runID); field != "" {
				logger.Warn("[ApprovalCreate] Existing approval is for another request; raising a new one",
					"approvalID", existingApproval.ID, "entityID", legacyID, "mismatch", field)
				existingApproval = nil
			}
		}
	}
	if existingApproval != nil {
		logger.Debug("[ApprovalCreate] Found existing approval",
			"approvalID", existingApproval.ID,
			"entityID", existingApproval.EntityID,
			"status", existingApproval.Status)

		return approvalOutput(existingApproval), nil
	}

	title := input.Title

	// Build metadata with workflow context for signaling
	metadata := map[string]interface{}{}
	if workflowID != "" {
		metadata["workflow_id"] = workflowID
		metadata["run_id"] = runID
	}
	// Recorded even when empty (a node of an inline body need not have an
	// id): its absence marks a row of the previous release.
	metadata["step_id"] = input.StepID
	approvalType := reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP
	if input.ToolCallID != "" {
		approvalType = reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL
		metadata["tool_call_id"] = input.ToolCallID
	}
	if input.ToolName == names.ToolSendGtmEmail {
		metadata[core.ApprovalMetadataOwnerOnly] = true
	}
	if input.ConnectionProposal != nil {
		metadata[core.ApprovalMetadataConnectionProposal] = input.ConnectionProposal
	}
	if input.SecretUse != nil {
		metadata[core.ApprovalMetadataSecretUse] = input.SecretUse
	}
	if input.ChangeApproval != nil {
		metadata[core.ApprovalMetadataChangeApproval] = input.ChangeApproval
	}
	if input.StatusNotice != nil {
		metadata[core.ApprovalMetadataStatusNotice] = input.StatusNotice
		// Nobody the chat is shared with, whatever the run's decider.
		metadata[core.ApprovalMetadataOwnerOnly] = true
	}
	if input.StandingApproval != nil {
		metadata[core.ApprovalMetadataStandingApproval] = input.StandingApproval
	}
	// An input card's choices and body (design §5.4): no column of their
	// own, the approval's JSON metadata holds them.
	if len(input.Options) > 0 {
		metadata[approvalMetadataOptions] = input.Options
	}
	if input.BodyMarkdown != "" {
		metadata[approvalMetadataBodyMarkdown] = input.BodyMarkdown
	}
	if input.Arguments != "" {
		metadata[approvalMetadataArguments] = input.Arguments
	}
	var batchID *string
	if input.BatchID != "" {
		batchID = &input.BatchID
	}
	var metadataJSON *string
	if len(metadata) > 0 {
		metadataBytes, err := json.Marshal(metadata)
		if err != nil {
			return ApprovalCreateOutput{}, fmt.Errorf("failed to marshal metadata: %w", err)
		}
		metadataStr := string(metadataBytes)
		metadataJSON = &metadataStr
	}

	// Resolve temporal workflow ID: use provided value, fall back to WorkflowID (root workflows)
	temporalWorkflowID := input.TemporalWorkflowID
	if temporalWorkflowID == "" {
		temporalWorkflowID = input.WorkflowID
	}

	var threadID *string
	if input.ThreadID != "" {
		threadID = &input.ThreadID
	}

	// Who may decide it is fixed now, once, and never re-derived: the row
	// carries no tool name to derive it from later (chat-collaboration.md
	// §2.4).
	minRole := approvalkind.For(approvalkind.Source{
		ToolCall:           input.ToolCallID != "",
		ToolName:           input.ToolName,
		ConnectionProposal: input.ConnectionProposal != nil,
		SecretUse:          input.SecretUse != nil,
	}).String()

	approval := &db.Approval{
		ID:                 approvalID,
		ChatID:             input.ChatID,
		ApprovalType:       int32(approvalType),
		EntityID:           entityID,
		Status:             int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:              title,
		Metadata:           metadataJSON,
		TemporalWorkflowID: temporalWorkflowID,
		CreatedAt:          time.Now().UTC(),
		ResolvedAt:         nil,
		ThreadID:           threadID,
		BatchID:            batchID,
		MinRole:            &minRole,
	}

	if input.StandingApproval != nil {
		return a.recordStanding(ctx, approval, input.StandingApproval)
	}

	var stored *db.Approval
	// Dual-write: create approval record + chat_update + mark chat unread atomically.
	//
	// READ COMMITTED, because every write here contends on rows a chat's
	// other writers update too: the chats row (unread) and the user's and
	// the chat's update_stream_counters rows.
	// One assistant turn that makes N tool calls needing approval runs N of
	// these at once on one chat. Under SERIALIZABLE each commit aborts every
	// writer waiting on those rows with 40001 (a row version newer than its
	// snapshot), and with 13 at once 5 exhausted the retry ladder and showed
	// the user an error card. The helpers below already ask for READ
	// COMMITTED (#2524, #2445), but join this transaction and run at its
	// level, so the level is chosen here. It is correct without snapshot
	// isolation because nothing here depends on it:
	//   - the idempotency read is outside the transaction, and entity_id is
	//     UNIQUE (approvals_entity_id_key), so a duplicate insert does
	//     nothing and the read after it finds the row that is there;
	//   - each counter allocation is one UPDATE whose row lock orders the
	//     sequence numbers by commit (chatupdates.Service.CreateChatUpdate);
	//   - unread=true is an idempotent UPDATE that writes (and row-locks)
	//     the chat only when the flag is not already set, so N siblings do
	//     not queue on the chats row once the first has committed it;
	//   - EmitBlocked's "is the run already blocked?" count runs after it
	//     takes the chat's run-event advisory lock, so its statement snapshot
	//     sees every approval a previous holder of that lock committed:
	//     exactly one transaction records the run's "blocked" event. The
	//     lock, not a snapshot, is what makes it correct. It is not a lock on
	//     the chats row: a FOR UPDATE there waited on every message and tool
	//     call insert of the chat (their foreign-key FOR KEY SHARE), which
	//     waited on the update counter this transaction holds, and a turn's
	//     14 approvals deadlocked in prod (store.LockChatForRunEvent).
	// The full attempt budget keeps the Repo ladder (a deadlock, 40P01).
	err = a.repo.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := a.writes.CreateApproval(txCtx, approval); err != nil {
			return fmt.Errorf("failed to create approval: %w", err)
		}
		// An attempt that timed out can still commit its card after the lookup
		// above. The insert then does nothing, and that card is the one the
		// person sees: it is already announced, and the run waits on it.
		var err error
		stored, err = a.approvals.GetApprovalByEntityID(txCtx, entityID)
		if err != nil {
			return fmt.Errorf("failed to read the approval back: %w", err)
		}
		if stored == nil {
			return fmt.Errorf("the approval was not recorded")
		}
		if stored.ID != approvalID {
			return nil
		}

		// Mark chat as unread so UI shows notification badge
		// A failed write has aborted this transaction, so it is returned for
		// RunTx to retry the whole approval: a serialization failure on the
		// user's update counter is the expected one (reliant #2393).
		if err := a.repo.UpdateChatUnread(txCtx, input.ChatID, true, "approval_required"); err != nil {
			return fmt.Errorf("failed to mark chat unread: %w", err)
		}

		// Build chat_update data
		updateData := map[string]interface{}{
			"update_type":   "approval",
			"id":            approvalID,
			"approval_type": approvalTypeName(approvalType),
			"activity_id":   activityID,
			"batch_id":      input.BatchID,
			"status":        "pending",
			"title":         title,
			"created_at":    approval.CreatedAt.Format(time.RFC3339),
		}
		db.AttributeApprovalUpdate(updateData, approval)
		// The live card renders an input card's choices and body without a
		// refetch.
		if len(input.Options) > 0 {
			updateData[approvalMetadataOptions] = input.Options
		}
		if input.BodyMarkdown != "" {
			updateData[approvalMetadataBodyMarkdown] = input.BodyMarkdown
		}
		if input.Arguments != "" {
			updateData[approvalUpdateCallArguments] = input.Arguments
		}
		// The live card knows to ask the control plane for a grant before
		// approving, without a refetch.
		if input.ChangeApproval != nil {
			updateData[core.ApprovalMetadataChangeApproval] = input.ChangeApproval
		}
		// So the live card shows what it asks, and no bare Approve.
		if input.StatusNotice != nil {
			updateData[core.ApprovalMetadataStatusNotice] = input.StatusNotice
		}
		// The live card offers Connect, not an Approve the server refuses,
		// without a refetch.
		if input.ConnectionProposal != nil {
			updateData[core.ApprovalMetadataConnectionProposal] = input.ConnectionProposal
		}

		updateDataJSON, err := json.Marshal(updateData)
		if err != nil {
			return fmt.Errorf("failed to marshal chat_update data: %w", err)
		}

		if err := a.repo.CreateChatUpdate(txCtx, input.ChatID, db.UpdateTypeApproval, approvalID, string(updateDataJSON)); err != nil {
			return fmt.Errorf("failed to create chat_update: %w", err)
		}

		// The run is now waiting on a human: a workflow-event "blocked"
		// transition, recorded with the approval it is blocked on.
		if _, err := runevents.EmitBlocked(txCtx, a.runEvents, runevents.Blocked{
			ChatID:      input.ChatID,
			WorkflowID:  input.WorkflowID,
			BlockerID:   approvalID,
			BlockerKind: "approval",
			Prompt:      title,
		}, approval.CreatedAt); err != nil {
			return fmt.Errorf("failed to record run event: %w", err)
		}

		return nil
	})
	if err != nil {
		return ApprovalCreateOutput{}, err
	}
	if stored.ID != approvalID {
		if field := approvalMismatch(stored, input, runID); field != "" {
			// The next attempt's lookup finds the row and takes another key.
			return ApprovalCreateOutput{}, fmt.Errorf("approval %s was raised for another request under this one's key (%s)", stored.ID, field)
		}
		logger.Info("[ApprovalCreate] An earlier attempt had raised the approval",
			"approvalID", stored.ID, "entityID", entityID)
		return approvalOutput(stored), nil
	}

	logger.Info("[ApprovalCreate] Approval created successfully",
		"approvalID", approvalID,
		"chatID", input.ChatID)

	return ApprovalCreateOutput{
		ApprovalID:      approvalID,
		AlreadyResolved: false,
	}, nil
}

// ============================================================================
// ACTIVITY: ApprovalResolveActivity
// ============================================================================

// ApprovalResolveActivity resolves an approval record in the DB. Used by the workflow
// when the signal timer expires (timeout case).
type ApprovalResolveActivity struct {
	repo ApprovalCloser
}

// NewApprovalResolveActivity creates a new ApprovalResolveActivity
func NewApprovalResolveActivity(repo ApprovalCloser) *ApprovalResolveActivity {
	return &ApprovalResolveActivity{repo: repo}
}

// Name returns the activity name for registration
func (a *ApprovalResolveActivity) Name() string {
	return "ApprovalResolve"
}

// DisplayName returns human-readable name for UI
func (a *ApprovalResolveActivity) DisplayName() string {
	return "ApprovalResolve"
}

// Description returns what the activity does
func (a *ApprovalResolveActivity) Description() string {
	return "Resolve an approval record in the database (timeout cleanup)"
}

// Category returns the activity category for UI grouping
func (a *ApprovalResolveActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute closes the approval the run stopped waiting on: "timeout" (its
// timer fired) is EXPIRED, anything else ("interrupted") CANCELLED. The close
// is announced on the chat feed, or clients keep showing it as pending. A
// person's decision that landed first is kept and answered.
func (a *ApprovalResolveActivity) Execute(ctx context.Context, input ApprovalResolveInput) (ApprovalResolveOutput, error) {
	if a.repo == nil {
		return ApprovalResolveOutput{}, fmt.Errorf("approval resolution store is not configured")
	}
	logger := activity.GetLogger(ctx)
	logger.Info("[ApprovalResolve] Resolving approval",
		"approvalID", input.ApprovalID,
		"status", input.Status)

	status, reason := approvalCloseFor(input.Status)
	closed, err := a.repo.ResolvePendingApproval(ctx, input.ApprovalID, status, reason, input.Status)
	if err != nil {
		return ApprovalResolveOutput{}, cardNotClosed(ctx, input.ApprovalID, fmt.Errorf("failed to resolve approval: %w", err))
	}
	if closed {
		return ApprovalResolveOutput{Success: true}, nil
	}
	existing, err := a.repo.GetApproval(ctx, input.ApprovalID)
	if err != nil {
		return ApprovalResolveOutput{}, cardNotClosed(ctx, input.ApprovalID, fmt.Errorf("failed to read the approval's decision: %w", err))
	}
	return ApprovalResolveOutput{Success: true, Decision: personsDecision(existing)}, nil
}

// personsDecision is the decision a person made on a, or nil: an approval the
// system closed (an earlier attempt of this activity, say) has none.
func personsDecision(a *db.Approval) *ApprovalDecision {
	if a == nil {
		return nil
	}
	switch a.Status {
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED):
	default:
		return nil
	}
	d := &ApprovalDecision{
		Status:                approvalStatusString(a.Status),
		ConnectionID:          a.ApprovedConnectionID(),
		ChangeApprovalGrantID: a.ChangeApprovalGrantID(),
	}
	if a.ActionTaken != nil {
		d.ActionTaken = *a.ActionTaken
	}
	if a.DenialReason != nil {
		d.DenialReason = *a.DenialReason
	}
	return d
}

// approvalCloseFor maps the reason a run stopped waiting on an approval to
// the status it closes with and the reason recorded for the person.
func approvalCloseFor(why string) (int32, string) {
	if why == "timeout" {
		return int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED), "No one answered before the request's time limit; nothing was approved."
	}
	return int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED), "The run waiting on this request was interrupted; nothing was approved."
}

// ============================================================================
// HELPERS
// ============================================================================

// approvalOutput is what a request whose card is a gets: its id to wait on
// while it is pending, else how it was resolved, so the workflow does not wait.
func approvalOutput(a *db.Approval) ApprovalCreateOutput {
	if a.Status == int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		return ApprovalCreateOutput{ApprovalID: a.ID}
	}
	out := ApprovalCreateOutput{
		ApprovalID:            a.ID,
		AlreadyResolved:       true,
		Status:                approvalStatusString(a.Status),
		ConnectionID:          a.ApprovedConnectionID(),
		ChangeApprovalGrantID: a.ChangeApprovalGrantID(),
		StatusNoticeGrantID:   a.StatusNoticeGrantID(),
	}
	if a.ActionTaken != nil {
		out.ActionTaken = *a.ActionTaken
	}
	return out
}

// approvalMismatch names what sets existing apart from the request asking now,
// or "" when it was raised for this very request: the same chat and run, and
// the same tool call or, for an approval node, the same step. A person's
// answer counts for the request they were shown and no other, so a row that
// does not say what it was raised for does not match.
func approvalMismatch(existing *db.Approval, input ApprovalCreateInput, runID string) string {
	var meta struct {
		RunID      string  `json:"run_id"`
		ToolCallID string  `json:"tool_call_id"`
		StepID     *string `json:"step_id"`
	}
	if existing.Metadata == nil || json.Unmarshal([]byte(*existing.Metadata), &meta) != nil {
		return "metadata"
	}
	switch {
	case existing.ChatID != input.ChatID:
		return "chat"
	case runID == "" || meta.RunID != runID:
		return "run_id"
	case meta.ToolCallID != input.ToolCallID:
		return "tool_call"
	case input.ToolCallID != "" || (meta.StepID != nil && *meta.StepID == input.StepID):
		return ""
	case meta.StepID == nil && existing.Title == input.Title &&
		existing.Status == int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING):
		// The previous release recorded no step. Its card still waiting in
		// this run, under the same title, is this one.
		return ""
	}
	return "step"
}

// replacementEntityID is the key of input's card when another request's row
// holds entityID, the key of the activity that asks: entityID and what
// approvalMismatch tells requests of one run apart by.
func replacementEntityID(entityID string, input ApprovalCreateInput) string {
	request := fmt.Sprintf("%q %q %q", input.ChatID, input.ToolCallID, input.StepID)
	return entityID + ":" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(request)).String()
}

// The approval metadata keys of an input card, toolinput.ApprovalMetadata's.
const (
	approvalMetadataOptions      = "options"
	approvalMetadataBodyMarkdown = "body_markdown"
	approvalMetadataArguments    = "arguments"
	// approvalUpdateCallArguments is the chat update key the live card reads
	// the full arguments from (Approval.call_arguments).
	approvalUpdateCallArguments = "call_arguments"
)

// approvalTypeName is an approval type as its chat_update names it.
func approvalTypeName(t reliantv1.ApprovalType) string {
	if t == reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL {
		return "tool_call"
	}
	return "workflow_step"
}

// approvalStatusString converts a proto approval status to a string.
func approvalStatusString(status int32) string {
	switch status {
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED):
		return "approved"
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED):
		return "denied"
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED):
		// What the wait itself returns when its timer fires.
		return "timeout"
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED):
		return "cancelled"
	case int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING):
		return "pending"
	default:
		return "unknown"
	}
}
