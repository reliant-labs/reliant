// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A workflow that declares `secrets:` may be allowed a hosted secret, and
// that allowance names the workflow, not its content. So whoever can change
// the definition can change where the secret is sent: repoint a request's
// url and the next run hands the secret to that host. create_workflow,
// edit_workflow and write_workflow therefore need the person's approval card
// whenever the definition declares secrets before OR after the call — an
// edit that adds them, a rename, and a replacement that drops them included.
// The card shows the diff with its URL and host lines first, and names the
// secrets. An unattended run is refused: nobody can see a card. A call that
// touches no secrets either side is unchanged.
//
// The approval binds to exactly the change the card showed (workflowChange's
// hash, which covers the definition as read and as it would be saved), and
// the execution saves only over the version it read, so a workflow that moved
// on between the card and the save is refused, not overwritten.

// workflowChange is what one workflow tool call would save, computed exactly
// as its execution computes it, without writing anything.
type workflowChange struct {
	Tool string `json:"tool"`
	// DraftID and Version are the draft the call writes and the version it
	// read; empty and 0 for create_workflow.
	DraftID string `json:"draft_id,omitempty"`
	Version int64  `json:"version,omitempty"`
	OldName string `json:"old_name,omitempty"`
	OldDef  string `json:"old_definition,omitempty"`
	NewName string `json:"new_name"`
	NewSlug string `json:"new_slug"`
	NewDef  string `json:"new_definition"`
	Status  string `json:"status"`
	// Before and After are what each definition sends where, its
	// children's included (workflow_secret_card.go).
	Before workflowSide `json:"before"`
	After  workflowSide `json:"after"`

	// What the execution saves with, never part of the hash.
	status db.WorkflowDraftStatus
	check  workflowToolCheck
	draft  *db.WorkflowDraft
}

// workflowApprovalTool is a workflow tool with the approval hook: the
// generic tool executes, and PrepareAutomation plans the call with the same
// plan its execution uses.
type workflowApprovalTool[P any] struct {
	Tool
	repo runCallerStore
	plan func(*rctx.ToolContext, P) (workflowChange, *ToolResponse)
}

// Preserve the approval hook when a workflow/global setting binds parameters.
func (t *workflowApprovalTool[P]) Bindings() Bindings { return t.Tool.(BindableTool).Bindings() }
func (t *workflowApprovalTool[P]) WithBindings(bindings Bindings) (Tool, error) {
	bound, err := t.Tool.(BindableTool).WithBindings(bindings)
	if err != nil {
		return t, err
	}
	clone := *t
	clone.Tool = bound
	return &clone, nil
}

// PrepareAutomation implements AutomationApprovalTool.
func (t *workflowApprovalTool[P]) PrepareAutomation(ctx *rctx.ToolContext, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	p, decoded, err := decodeWorkflowCall[P](t, call)
	if err != nil {
		return ActivationPreview{}, false, err
	}
	if !decoded {
		// Input only the execution's schema repair can read raises no card:
		// the execution then refuses a change with secrets, as no card
		// approved it, and saves any other change as before.
		return ActivationPreview{}, false, nil
	}
	return prepareWorkflowChange(ctx, t.repo, call, unattended, func(tc *rctx.ToolContext) (workflowChange, bool) {
		change, failure := t.plan(tc, p)
		return change, failure == nil
	})
}

// workflowSecretsHashPrefix versions the approval hash.
const workflowSecretsHashPrefix = "workflow_secrets:v1:"

// workflowSecretsUnattended is the refusal of such a change in an unattended run.
const workflowSecretsUnattended = "this workflow declares secrets, so changing it needs the person's approval card, and an unattended run cannot show one; nothing was saved"

// workflowSecretsNote is what the tools' descriptions say about the card.
//
//nolint:gosec // G101: a tool description that names secrets, not a credential.
const workflowSecretsNote = "\n\n**Workflows with secrets:** when the workflow, or a workflow it runs by ref, declares `secrets:` before or after the change (including a change that adds or removes them, adds such a ref, or renames the workflow), the person must approve the change on a card that shows the diff, the hosts it adds and removes, and every URL and host change; it is refused in an unattended run. A change too large to show whole on one card is refused: make it in smaller steps. Make one change per turn to such a workflow: the approval covers the workflow exactly as you read it."

func (c workflowChange) secretsBefore() []string { return declaredWorkflowSecrets(c.OldDef) }
func (c workflowChange) secretsAfter() []string  { return declaredWorkflowSecrets(c.NewDef) }

// holdsSecrets reports whether the change needs the person's card: the
// workflow, or a workflow it runs by ref, declares secrets before or after,
// or may (a ref that could not be resolved, or refs in a definition that
// could not be parsed).
func (c workflowChange) holdsSecrets() bool {
	if len(c.secretsBefore()) > 0 || len(c.secretsAfter()) > 0 || c.Before.childSecrets() || c.After.childSecrets() {
		return true
	}
	return (c.Before.Unparsed && strings.Contains(c.OldDef, "ref")) || (c.After.Unparsed && strings.Contains(c.NewDef, "ref"))
}

// gainsApprovalsDecide reports whether the change lets the workflow, or one
// it runs by ref, approve or deny requests when it could not before: by
// declaring the permission, or with a step that targets ApprovalService. A
// ref it adds that cannot be resolved may, so it counts. Its card is always
// shown (automationpolicy.CapabilityApprovalsDecide).
func (c workflowChange) gainsApprovalsDecide() bool {
	if c.After.decides && !c.Before.decides {
		return true
	}
	known := map[string]bool{}
	for _, r := range c.Before.Refs {
		known[r.Ref] = r.Unresolved != ""
	}
	for _, r := range c.After.Refs {
		if r.Unresolved != "" && !known[r.Ref] {
			return true
		}
	}
	return false
}

// decidesApprovals reports whether wf itself may approve or deny requests.
func decidesApprovals(wf *reliantv1.Workflow) bool {
	if model.DeclaresPermission(wf, model.PermissionApprovalsDecide) {
		return true
	}
	decides := false
	closuredigest.WalkNodes(wf, func(_ string, node *reliantv1.Node) {
		decides = decides || model.TargetsApprovalDecision(model.ActionURL(node.GetAction())) ||
			model.TargetsApprovalDecision(model.CelStringRaw(model.GetRunArgs(node).GetCommand()))
	})
	return decides
}

// hash binds an approval to exactly this change.
func (c workflowChange) hash() string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return workflowSecretsHashPrefix + hex.EncodeToString(sum[:])
}

// workflowSecretsRefusal is "" when the calling tool call may save c: c
// touches no secrets, or the person approved exactly c on this call's card.
// Otherwise it is the refusal the model sees.
func workflowSecretsRefusal(ctx *rctx.ToolContext, c workflowChange) string {
	if !c.holdsSecrets() {
		return ""
	}
	exec := automationpolicy.From(ctx.Context)
	if exec.Unattended {
		return "This workflow declares secrets, so changing it needs the person's approval card, and an unattended run cannot show one. Nothing was saved."
	}
	if callID := currentToolCallID(ctx); callID != "" && exec.Approvals[callID] == c.hash() {
		return ""
	}
	return fmt.Sprintf("Workflow %q declares secrets, so this change needs the person's approval card in an interactive chat, for exactly this change to the workflow as it is now. Nothing was saved. If the workflow changed since the card, read it again with get_workflow and make the change again.", c.NewName)
}

// prepareWorkflowChange is the AutomationApprovalTool half every workflow
// tool shares: plan the call as its execution would, and ask for a card only
// when the change touches secrets. A call that would fail anyway raises no
// card; its execution reports why.
func prepareWorkflowChange(ctx *rctx.ToolContext, repo runCallerStore, call ToolCall, unattended bool, plan func(*rctx.ToolContext) (workflowChange, bool)) (ActivationPreview, bool, error) {
	caller, failure := resolveRunCaller(ctx, repo)
	if failure != nil {
		return ActivationPreview{}, false, RefuseActivation("the calling chat could not be resolved", fmt.Errorf("%s", failure.Content))
	}
	// The preview runs outside the tool call, so it reads the drafts as the
	// chat's user, whom the execution acts as, under the call's id.
	tc := *ctx
	if _, ok := auth.GetUserIDFromContext(ctx); !ok {
		tc.Context = auth.WithUser(ctx.Context, caller.userID, "", "")
	}
	tc.Context = context.WithValue(tc.Context, ctxkeys.ToolCallContextKey, &ctxkeys.ToolCallContext{CurrentToolCallID: call.ID})
	change, ok := plan(&tc)
	if !ok || !change.holdsSecrets() {
		return ActivationPreview{}, false, nil
	}
	if unattended {
		return ActivationPreview{}, false, RefuseActivation(workflowSecretsUnattended, errors.New("unattended"))
	}
	title, err := change.card()
	if err != nil {
		return ActivationPreview{}, false, RefuseActivation(err.Error(), err)
	}
	return ActivationPreview{Title: title, Hash: change.hash(), AlwaysAsk: change.gainsApprovalsDecide()}, true, nil
}

// decodeWorkflowCall reads a call's input as the tool's execution will,
// bindings applied. decoded is false for input that does not decode strictly.
func decodeWorkflowCall[P any](t BindableTool, call ToolCall) (p P, decoded bool, err error) {
	input := normalizeModelInput(call.Input, t.ParamSchema())
	if bindings := t.Bindings(); len(bindings) > 0 {
		if input, err = ApplyBindings(t.Name(), input, bindings); err != nil {
			return p, false, RefuseActivation("tool bindings could not be applied", err)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil {
		return p, false, nil
	}
	return p, true, nil
}

// declaredWorkflowSecrets is the secret names a definition declares. It
// reads the definition both as the workflow parser does and as plain YAML
// (so a block the parser rejects still counts), and a definition that is not
// YAML at all counts when it mentions secrets: unknown is treated as yes.
func declaredWorkflowSecrets(def string) []string {
	if strings.TrimSpace(def) == "" {
		return nil
	}
	set := map[string]bool{}
	if wf, err := wfyaml.ParseDraftWorkflow([]byte(def)); err == nil {
		for name := range wf.GetSecrets() {
			set[name] = true
		}
	}
	var top map[string]any
	if err := yaml.Unmarshal([]byte(def), &top); err != nil {
		if strings.Contains(def, "secrets") {
			set["(unreadable definition that mentions secrets)"] = true
		}
	} else if block, ok := top["secrets"]; ok && block != nil {
		names, isMap := block.(map[string]any)
		if !isMap {
			set["(secrets block)"] = true
		}
		for name := range names {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// workflowStatusOf is a status as the card and the hash spell it.
func workflowStatusOf(status db.WorkflowDraftStatus) string {
	if status == db.WorkflowDraftStatusComplete {
		return "complete (runnable)"
	}
	return "draft"
}
