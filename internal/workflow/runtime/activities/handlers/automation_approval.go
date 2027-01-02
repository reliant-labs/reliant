package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// AutomationApprovalActivity previews through the exact tool factory that executes.
type AutomationApprovalActivity struct {
	factory  *tools.ToolsFactory
	executor *ExecuteToolsActivity
}

// WithExecutionStore gives the preview what the call itself would run with:
// its chat, its workspace, and who is behind the run (withRunSession).
func (a *AutomationApprovalActivity) WithExecutionStore(repo ExecuteToolsStore, triggers AttendanceTriggers, rows WorkspaceRows) *AutomationApprovalActivity {
	a.executor = NewExecuteToolsActivity(ExecuteToolsDeps{Store: repo, Triggers: triggers, Rows: rows})
	return a
}

// withSession returns ctx with the session the call itself would act with.
func (a *AutomationApprovalActivity) withSession(ctx context.Context, in types.AutomationApprovalInput) (context.Context, error) {
	if a.executor == nil || a.executor.repo == nil {
		if in.Unattended {
			return auth.WithRunSession(ctx, "", ""), nil
		}
		return ctx, nil
	}
	chat, err := a.executor.repo.GetChat(ctx, in.ChatID)
	if err != nil {
		return nil, fmt.Errorf("read the chat for an approval preview: %w", err)
	}
	return withRunSession(ctx, a.executor.repo, a.executor.triggers, chat, in.UserJWT), nil
}

func NewAutomationApprovalActivity(f *tools.ToolsFactory) *AutomationApprovalActivity {
	return &AutomationApprovalActivity{factory: f}
}
func (*AutomationApprovalActivity) Name() string        { return "AutomationApprovalPreview" }
func (*AutomationApprovalActivity) DisplayName() string { return "Preview automation approval" }
func (*AutomationApprovalActivity) Description() string {
	return "Validate and describe an activation before asking its owner"
}
func (*AutomationApprovalActivity) Category() schema.ActivityCategory { return schema.CategoryAgentic }
func (a *AutomationApprovalActivity) Execute(ctx context.Context, in types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
	refuse := func(err error) (types.AutomationApprovalPreview, error) {
		// Validation errors can quote arbitrary input/graph values, so the
		// cause goes to the server log only (with the names of what was
		// activated, never the input). The caller gets the classification,
		// which names fields and inputs, never their values.
		reason := tools.ActivationRefusalReason(err)
		if reason == "" {
			reason = "unclassified " + strings.ToLower(svcerr.Code(err).String()) + " error (logged server-side)"
		}
		// Only the names are logged. Unmarshal fills them even when another
		// field has the wrong type.
		var names tools.ActivationParams
		_ = json.Unmarshal([]byte(in.ToolInput), &names)
		logging.WarnContext(ctx, "Activation approval refused",
			"tool", in.ToolName, "chat_id", in.ChatID, "tool_call_id", in.ToolCallID,
			"workflow_ref", names.Workflow, "workflow_trigger", names.WorkflowTrigger, "trigger_id", names.TriggerID,
			"reason", reason, "code", svcerr.Code(err).String(), "error", err)
		subject := "Activation"
		switch in.ToolName {
		case tools.ToolManageMachine:
			subject = "Machine change"
		case tools.ToolManageMachinePool:
			subject = "Machine pool change"
		case tools.ToolManageChange:
			subject = "Forge Change"
		case tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow:
			subject = "Workflow change"
		case tools.ToolSendGtmEmail:
			// The card itself leads with "Send email “<subject>” to <n>
			// recipients?" (internal/gtm/email); a refusal has no card, and
			// never quotes the email.
			subject = "GTM email send"
		case tools.ToolProposeConnection:
			// Its refusals are written for the model whole: a status and
			// what to do instead (connection_proposal_tool.go).
			if tools.ActivationRefusalReason(err) != "" {
				return types.AutomationApprovalPreview{Refusal: strings.TrimSuffix(reason, ".") + "."}, nil
			}
			subject = "Connection proposal"
		case tools.ToolManageStatusNotice:
			// Its refusals say what to do and what did not happen, whole
			// (status_notice_publish.go).
			if tools.ActivationRefusalReason(err) != "" {
				return types.AutomationApprovalPreview{Refusal: strings.TrimSuffix(reason, ".") + "."}, nil
			}
			subject = "Status notice"
		case tools.ToolRunWithSecrets:
			// Its refusals are one line naming the fix (an admin's grant, a
			// daemon update), written for the model whole.
			if tools.ActivationRefusalReason(err) != "" {
				return types.AutomationApprovalPreview{Refusal: strings.TrimSuffix(reason, ".") + "."}, nil
			}
			subject = "Secret use"
		}
		return types.AutomationApprovalPreview{Refusal: subject + " could not be validated for approval: " + reason + ". Nothing changed."}, nil
	}
	if a.factory == nil {
		return refuse(tools.RefuseActivation("activation management is unavailable on this server", fmt.Errorf("no tools factory")))
	}
	ctx, err := a.withSession(ctx, in)
	if err != nil {
		return types.AutomationApprovalPreview{}, err
	}
	caps := tools.CapabilitiesFromProto(in.Capabilities)
	if caps.Binds(in.ToolName) {
		if a.executor == nil {
			return refuse(tools.RefuseActivation("tool bindings cannot be resolved on this server", fmt.Errorf("no binding resolver")))
		}
		tec, reason := a.executor.loadToolExecutionContext(ctx, in.ChatID, in.Thread, in.ToolName, in.ToolInput, in.ToolCallID, "")
		if reason != "" {
			return refuse(tools.RefuseActivation("tool bindings could not be resolved", fmt.Errorf("%s", reason)))
		}
		input, reason := a.executor.boundToolInput(ctx, caps, tec)
		if reason != "" {
			return refuse(tools.RefuseActivation("tool bindings could not be resolved", fmt.Errorf("%s", reason)))
		}
		in.ToolInput = input
	}
	tool := a.factory.GetToolByName(in.ToolName, nil)
	approval, ok := tool.(tools.AutomationApprovalTool)
	if !ok {
		return refuse(tools.RefuseActivation("this tool does not support activation approval", fmt.Errorf("%s is not an AutomationApprovalTool", in.ToolName)))
	}
	// run_with_secrets asks the run's own machine for the digests its card
	// binds: route the preview to it as the call itself will be routed.
	if in.ToolName == tools.ToolRunWithSecrets && !in.Unattended && a.executor != nil {
		var refusal string
		if ctx, refusal = a.executor.withCallDaemonSelector(ctx, in); refusal != "" {
			return types.AutomationApprovalPreview{Refusal: refusal + "."}, nil
		}
	}
	// The run the server is executing, for a tool that tells the control
	// plane which one a call comes from.
	ctx = automationpolicy.WithExecution(ctx, automationpolicy.Execution{ChatID: in.ChatID, RunID: in.RunID})
	preview, needsApproval, err := approval.PrepareAutomation(rctx.NewToolContext(ctx, in.ChatID, in.Thread, nil, nil), tools.ToolCall{ID: in.ToolCallID, Name: in.ToolName, Input: in.ToolInput}, in.Unattended)
	if err != nil {
		return refuse(err)
	}
	out := types.AutomationApprovalPreview{Title: preview.Title, Hash: preview.Hash, NoApproval: !needsApproval, Connection: preview.Connection, ChangeApproval: preview.ChangeApproval, StatusNotice: preview.StatusNotice}
	switch preview.Kind {
	case tools.PreviewKindConnectionProposal:
		out.Kind = types.PreviewKindConnectionProposal
	case tools.PreviewKindSecretUse:
		out.Kind = types.PreviewKindSecretUse
		out.SecretUse = preview.SecretUse
		out.BodyMarkdown = preview.Body
	}
	if needsApproval {
		out.StandingApproval = a.standingApproval(ctx, in, preview)
	}
	return out, nil
}
