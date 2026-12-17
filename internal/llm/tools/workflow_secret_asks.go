// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/secretasks"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A workflow's `secrets:` entry may say how it asks for a secret it does not
// have (mint: or request:, internal/secretasks). Saving such a workflow
// already needs the person's card (workflow_secret_approval.go), which lists
// what it asks for. Once a card-approved save of a complete workflow lands,
// the tool files those asks at control-plane as the chat's owner, for the
// version just saved, each only if the workflow does not already have it.
// Each becomes a secret-request card in the chat naming this tool call, so an
// owner or admin who approved the save in the app approves the requests with
// the same press (their browser decides them at control-plane, as them). A
// draft files nothing: its version is not the one that will run; enabling
// it, or its first refused run, files them then.

// DeclaredSecrets is a saved workflow's asks, filed for its current version.
type DeclaredSecrets struct {
	UserID, OrgID, ChatID, ProjectID string
	WorkflowID                       string
	SavedVersion                     int64
	ToolCallID                       string
	Asks                             []secretasks.Ask
}

// DeclaredSecretFiled is what filing one ask did. Err is that ask's refusal,
// in words the model may read.
type DeclaredSecretFiled struct {
	Name      string
	RequestID string
	Satisfied bool
	Created   bool
	Err       error
}

// DeclaredSecretFiler files a saved workflow's asks. internal/app implements
// it over internal/secretrequests.
type DeclaredSecretFiler interface {
	FileDeclaredSecrets(ctx context.Context, in DeclaredSecrets) ([]DeclaredSecretFiled, error)
}

// WorkflowToolOption configures create_workflow, edit_workflow and
// write_workflow.
type WorkflowToolOption func(*workflowToolOptions)

type workflowToolOptions struct {
	secrets DeclaredSecretFiler
	// gtmTemplates reads a GTM workflow template's definition, for
	// create_workflow's gtm_template. Nil: the parameter is refused.
	gtmTemplates GTMTemplateSource
}

// GTMTemplateSource returns the definition of the caller's org's GTM
// workflow template key, or an error for the model.
type GTMTemplateSource func(ctx *rctx.ToolContext, key string) (string, error)

// WithGTMTemplateSource lets create_workflow start from a GTM workflow
// template (gtm_template), read on the server, so a template larger than an
// agent can copy through a tool call can still become a workflow.
func WithGTMTemplateSource(src GTMTemplateSource) WorkflowToolOption {
	return func(o *workflowToolOptions) { o.gtmTemplates = src }
}

// WithDeclaredSecretFiler files a saved workflow's mint: and request: asks.
// Without one, nothing is filed and the result says so.
func WithDeclaredSecretFiler(f DeclaredSecretFiler) WorkflowToolOption {
	return func(o *workflowToolOptions) { o.secrets = f }
}

func workflowToolOptionsOf(opts []WorkflowToolOption) workflowToolOptions {
	var o workflowToolOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// fileWorkflowSecretAsks files what the definition just saved as draftID
// asks for, and returns the lines the tool's result adds ("" when it asks
// for nothing). It never fails the save: a refusal is reported.
func fileWorkflowSecretAsks(ctx *rctx.ToolContext, repo runCallerStore, filer DeclaredSecretFiler, draftID, def string, status db.WorkflowDraftStatus, savedVersion int64) string {
	wf, err := wfyaml.ParseDraftWorkflow([]byte(def))
	if err != nil {
		return ""
	}
	asks, _ := secretasks.All(wf)
	if len(asks) == 0 {
		return ""
	}
	names := make([]string, 0, len(asks))
	for _, a := range asks {
		names = append(names, a.Name)
	}
	list := strings.Join(names, ", ")
	if status != db.WorkflowDraftStatusComplete {
		return "\n\nSecret requests: none filed yet for " + list + ", because this is a draft. They are filed when the workflow is saved complete, enabled, or first refused a secret."
	}
	if filer == nil || repo == nil {
		return "\n\nSecret requests: not filed for " + list + ": secret requests need Reliant's hosted control plane. An owner can grant them with `forge env secret allow`."
	}
	caller, failure := resolveRunCaller(ctx, repo)
	if failure != nil || caller.chat == nil || ptr.From(caller.chat.OrgID) == "" {
		return "\n\nSecret requests: not filed for " + list + ": this chat belongs to no organization, whose owners and admins would decide them."
	}
	results, err := filer.FileDeclaredSecrets(ctx.Context, DeclaredSecrets{
		UserID: caller.userID, OrgID: ptr.From(caller.chat.OrgID), ChatID: caller.chat.ID, ProjectID: caller.chat.ProjectID,
		WorkflowID: draftID, SavedVersion: savedVersion, ToolCallID: currentToolCallID(ctx), Asks: asks,
	})
	if err != nil {
		return "\n\nSecret requests: not filed for " + list + ": " + requestErrorText(err)
	}
	lines := []string{"", "", "Secret requests (decided by an owner or admin of the organization; nothing is granted until then):"}
	for _, r := range results {
		switch {
		case r.Err != nil:
			lines = append(lines, fmt.Sprintf("- %s: not filed: %s", r.Name, requestErrorText(r.Err)))
		case r.Satisfied:
			lines = append(lines, fmt.Sprintf("- %s: the workflow already has it; nothing filed", r.Name))
		case r.Created:
			lines = append(lines, fmt.Sprintf("- %s: filed request %s; pending", r.Name, r.RequestID))
		default:
			lines = append(lines, fmt.Sprintf("- %s: an identical request %s is already pending", r.Name, r.RequestID))
		}
	}
	return strings.Join(lines, "\n")
}
