// Copyright (c) 2025 Reliant Labs
package tools

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// =============================================================================
// CREATE WORKFLOW TOOL
// =============================================================================

type CreateWorkflowParams struct {
	Name     *string `json:"name,omitempty" jsonschema:"description=Workflow name. If omitted a random name is generated."`
	Content  *string `json:"content,omitempty" jsonschema:"description=Initial workflow YAML content. If omitted the default agent template is used."`
	Complete *bool   `json:"complete,omitempty" jsonschema:"description=Mark the workflow complete (runnable). Rejected if it has validation errors. Default false: saved as a draft."`
	// GtmTemplate starts the workflow from a GTM workflow template's
	// definition, read on the server instead of copied through content.
	GtmTemplate *string `json:"gtm_template,omitempty" jsonschema:"description=Instead of content: the key of one of the org's GTM workflow templates (get_gtm_workflow_template)\\, whose whole definition the workflow starts from. Tailor it after with edit_workflow."`
}

type CreateWorkflowResult struct {
	ID     string `json:"id"`     // UUID of the created draft
	Name   string `json:"name"`   // Display name
	Slug   string `json:"slug"`   // Reference name for ref: field
	Status string `json:"status"` // "draft" or "complete"
}

type createWorkflowTool struct {
	repo         createWorkflowStore
	drafts       createWorkflowDrafts
	slugs        WorkflowSlugChecker
	secrets      DeclaredSecretFiler
	gtmTemplates GTMTemplateSource
}

const (
	CreateWorkflowToolName        = "create_workflow"
	createWorkflowToolDescription = `Create a new workflow.

Returns the workflow UUID which you can then use with get_workflow, edit_workflow, and write_workflow.

Workflows start as DRAFTS: stored even with validation errors, so you can
iterate, but never runnable. Pass complete: true (here, or on a later
edit_workflow/write_workflow) once it validates to make it runnable — that is
rejected while it has errors. YAML that does not parse is rejected either way.

**Parameters:**
- name: (optional) Workflow name. A random name is generated if omitted.
- content: (optional) Complete workflow YAML. The default agent template is used if omitted.
- complete: (optional) true to mark it complete (runnable). Default: draft.
- gtm_template: (optional, instead of content) a GTM workflow template's key: the workflow starts from its whole definition, read on the server. Tailor it after with edit_workflow.

**Response:**
The resulting status and every current validation error and warning, plus
JSON with id, name, slug, and status.

**Example — create with defaults:**
{}

**Example — create with name and content:**
{
  "name": "my-review-workflow",
  "content": "name: my-review-workflow\nentry: [agent]\nnodes:\n  - id: agent\n    type: call_llm"
}`
)

func NewCreateWorkflowTool(repo createWorkflowStore, drafts createWorkflowDrafts, slugs WorkflowSlugChecker, opts ...WorkflowToolOption) Tool {
	o := workflowToolOptionsOf(opts)
	tool := &createWorkflowTool{repo: repo, drafts: drafts, slugs: slugs, secrets: o.secrets, gtmTemplates: o.gtmTemplates}
	var callers runCallerStore
	if repo != nil {
		callers = repo
	}
	return &workflowApprovalTool[CreateWorkflowParams]{Tool: NewToolWrapper[CreateWorkflowParams, ToolResponse](tool), repo: callers, plan: tool.plan}
}

func (t *createWorkflowTool) Name() string {
	return CreateWorkflowToolName
}

func (t *createWorkflowTool) Description() string {
	return createWorkflowToolDescription + workflowSecretsNote
}

func (t *createWorkflowTool) RequiresPermission(args CreateWorkflowParams) (bool, error) {
	return false, nil
}

func (t *createWorkflowTool) Execute(ctx *rctx.ToolContext, args CreateWorkflowParams) (ToolResponse, error) {
	change, failure := t.plan(ctx, args)
	if failure != nil {
		return *failure, nil
	}
	if refusal := workflowSecretsRefusal(ctx, change); refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	userID, _ := auth.GetUserIDFromContext(ctx)
	now := time.Now().UTC()
	draftID := uuid.New().String()
	workflowName, slug, status, check := change.NewName, change.NewSlug, change.status, change.check

	draft := &db.WorkflowDraft{
		ID:         draftID,
		UserID:     userID,
		OrgID:      workflowChatOrg(ctx, t.repo, userID),
		Name:       workflowName,
		Slug:       slug,
		Definition: change.NewDef,
		Status:     status,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	if err := t.drafts.CreateWorkflowDraft(ctx, draft); err != nil {
		if errors.Is(err, db.ErrWorkflowSlugTaken) {
			return NewTextErrorResponse(workflowSlugTakenMessage(slug)), nil
		}
		return NewTextErrorResponse(fmt.Sprintf("Failed to create workflow draft: %v", err)), nil
	}

	result := CreateWorkflowResult{
		ID:     draftID,
		Name:   workflowName,
		Slug:   slug,
		Status: string(status),
	}

	responseText := check.outcome(fmt.Sprintf(
		"Workflow '%s' created successfully.\n\nID: %s\nSlug: %s\n\nPass this `id` (%[2]s) to every subsequent call: `get_workflow` to view the definition, `edit_workflow`/`write_workflow` to modify it, and the scenario tools. Nothing remembers which workflow this chat is working on.",
		workflowName, draftID, slug,
	), status)
	responseText += fileWorkflowSecretAsks(ctx, runCallers(t.repo), t.secrets, draftID, change.NewDef, status, 1)

	return WithResponseMetadata(NewTextResponse(responseText), result), nil
}

// plan is what a create_workflow call would save, or the error it answers
// with: name, definition and status resolved and validated, the slug free.
func (t *createWorkflowTool) plan(ctx *rctx.ToolContext, args CreateWorkflowParams) (workflowChange, *ToolResponse) {
	fail := func(msg string) (workflowChange, *ToolResponse) {
		resp := NewTextErrorResponse(msg)
		return workflowChange{}, &resp
	}
	if t.repo == nil || t.slugs == nil || t.drafts == nil {
		return fail("This tool requires a database connection and is not available in daemon-only mode")
	}

	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return fail("Unable to determine user identity")
	}

	// Determine name: param > YAML > random
	var workflowName string
	if args.Name != nil && *args.Name != "" {
		workflowName = *args.Name
	}

	// A GTM template's definition, read on the server, stands in for content.
	if args.GtmTemplate != nil && strings.TrimSpace(*args.GtmTemplate) != "" {
		if args.Content != nil && *args.Content != "" {
			return fail("Give content or gtm_template, not both: create from the template, then tailor it with edit_workflow.")
		}
		if t.gtmTemplates == nil {
			return fail("gtm_template is not available here: GTM workflow templates need the Reliant server. Pass the YAML as content instead.")
		}
		def, err := t.gtmTemplates(ctx, strings.TrimSpace(*args.GtmTemplate))
		if err != nil {
			return fail(err.Error())
		}
		args.Content = &def
	}

	// Determine content: param > default template
	var definition string
	if args.Content != nil && *args.Content != "" {
		definition = *args.Content

		// Extract name from YAML if not provided via param
		if workflowName == "" {
			var wfMeta struct {
				Name string `yaml:"name"`
			}
			if err := yaml.Unmarshal([]byte(definition), &wfMeta); err == nil && wfMeta.Name != "" {
				workflowName = wfMeta.Name
			}
		}
	} else {
		// Use default agent template
		data, err := builtin.BuiltinWorkflowsFS.ReadFile("agent.yaml")
		if err != nil {
			definition = "name: agent\ndescription: \"\"\nnodes: []"
		} else {
			definition = string(data)
		}
	}

	// Fall back to a generated name if still empty. It derives from the tool
	// call, so the approval preview and the execution name it alike.
	if workflowName == "" {
		workflowName = "workflow-" + uuid.New().String()[:8]
		if callID := currentToolCallID(ctx); callID != "" {
			workflowName = "workflow-" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(callID)).String()[:8]
		}
	}

	// Replace name in template if using default template and name was provided
	if args.Content == nil || *args.Content == "" {
		definition = strings.Replace(definition, "name: agent", "name: "+workflowName, 1)
	}

	slug := generateSlugFromName(workflowName)

	// Validate exactly as run start will. A draft stores despite errors; a
	// complete workflow must pass.
	status := resolveToolStatus(args.Complete, nil)
	check := validateWorkflowForTool(ctx, t.repo, t.drafts, definition)
	if rejection := check.gate("created", status); rejection != "" {
		return fail(rejection)
	}

	if taken, err := t.slugs.WorkflowSlugExists(ctx, userID, slug); err == nil && taken {
		return fail(workflowSlugTakenMessage(slug))
	}

	change := workflowChange{
		Tool: CreateWorkflowToolName, NewName: workflowName, NewSlug: slug, NewDef: definition, Status: workflowStatusOf(status),
		status: status, check: check,
	}
	change.analyze(ctx, t.repo, t.drafts)
	return change, nil
}

// workflowChatOrg is the org a workflow the agent creates belongs to: the
// calling chat's, as WorkflowService.CreateWorkflowDraft gives one its acting
// org, once userID is verified a live member of it. It fails closed to nil
// (no org, as before): no chat, a chat with no org, or a membership that
// does not say yes.
func workflowChatOrg(ctx *rctx.ToolContext, chats runCallerStore, userID string) *string {
	if ctx.ChatID == "" {
		return nil
	}
	chat, err := chats.GetChat(ctx, ctx.ChatID)
	if err != nil || chat == nil || chat.OrgID == nil || *chat.OrgID == "" {
		return nil
	}
	if authz.OrgMemberDenial(ctx, userID, *chat.OrgID) != nil {
		return nil
	}
	return chat.OrgID
}

// =============================================================================
// EDIT WORKFLOW TOOL
// =============================================================================

type EditWorkflowParams struct {
	ID              string `json:"id" jsonschema:"required,description=Workflow UUID, slug, or name (from create_workflow or list_workflows)."`
	OldString       string `json:"old_string" jsonschema:"required,description=The exact text to find and replace in the workflow YAML"`
	NewString       string `json:"new_string" jsonschema:"required,description=The replacement text"`
	ExpectedVersion *int64 `json:"expected_version,omitempty" jsonschema:"description=Optional version number from get_workflow for conflict detection"`
	Complete        *bool  `json:"complete,omitempty" jsonschema:"description=true: mark complete (runnable; rejected on validation errors). false: save as a draft. Omitted: keep the current status."`
}

type editWorkflowTool struct {
	repo    workflowWriteStore
	drafts  writeWorkflowDrafts
	secrets DeclaredSecretFiler
}

const (
	EditWorkflowToolName        = "edit_workflow"
	editWorkflowToolDescription = `Make precise text replacements in the workflow YAML.

Use this for small changes like:
- Adding or modifying a node
- Updating an edge condition
- Changing input parameters

The old_string must match exactly (including whitespace and indentation).
Include enough context to ensure a unique match.

**Conflict Detection:**
If you provide expected_version (from get_workflow), the edit will fail if the 
workflow was modified since you last viewed it.

**Draft vs complete:**
A draft stores the edit even with validation errors. A complete (runnable)
workflow must stay valid: an edit that introduces errors is rejected unless you
pass complete: false, which saves it as a draft. Pass complete: true to mark it
complete once it validates. The response always shows the resulting status and
every current error and warning.

**Parameters:**
- id: (required) Workflow UUID, slug, or name (the id returned by create_workflow, or from list_workflows).
- old_string: (required) Exact text to replace.
- new_string: (required) Replacement text.
- expected_version: (optional) Version number for conflict detection.
- complete: (optional) true = mark complete, false = save as draft, omitted = keep current status.

**Example:**
{
  "old_string": "  - id: agent\n    type: call_llm",
  "new_string": "  - id: agent\n    type: call_llm\n    model: \"{{inputs.model}}\""
}`
)

func NewEditWorkflowTool(repo workflowWriteStore, drafts writeWorkflowDrafts, opts ...WorkflowToolOption) Tool {
	tool := &editWorkflowTool{repo: repo, drafts: drafts, secrets: workflowToolOptionsOf(opts).secrets}
	// The store also reads chats (toolStore); the approval preview resolves
	// the calling chat's user with it.
	callers, _ := repo.(runCallerStore)
	return &workflowApprovalTool[EditWorkflowParams]{Tool: NewToolWrapper[EditWorkflowParams, ToolResponse](tool), repo: callers, plan: tool.plan}
}

func (t *editWorkflowTool) Name() string {
	return EditWorkflowToolName
}

func (t *editWorkflowTool) Description() string {
	return editWorkflowToolDescription + workflowSecretsNote
}

func (t *editWorkflowTool) RequiresPermission(args EditWorkflowParams) (bool, error) {
	return false, nil // Workflow edits don't require file permission
}

func (t *editWorkflowTool) Execute(ctx *rctx.ToolContext, args EditWorkflowParams) (ToolResponse, error) {
	// The replacement is computed from the draft as read, and saved only if
	// the draft is still at that version. Two edits issued in the same turn
	// both read one version; the one saved second finds the draft moved on
	// and is applied again to the new content, exactly as if the two had run
	// one after the other — or fails if its old_string is no longer there. A
	// caller that pinned expected_version gets the conflict instead. An edit
	// re-applied to a workflow with secrets is a different change from the
	// one its card showed, so it is refused (workflowSecretsRefusal).
	for attempt := 1; ; attempt++ {
		resp, conflict := t.editOnce(ctx, args)
		if !conflict {
			return resp, nil
		}
		if args.ExpectedVersion != nil || attempt >= editWorkflowMaxAttempts {
			return NewTextErrorResponse(
				"Workflow was modified by another edit while this one was being saved, so this edit was not applied.\n\n" +
					"Please call get_workflow again to see the latest changes, then retry.",
			), nil
		}
	}
}

// editWorkflowMaxAttempts bounds how often one edit is re-applied after a
// concurrent write moved the draft on.
const editWorkflowMaxAttempts = 5

// editOnce applies args to the draft as it is now. conflict reports that the
// draft was written between the read and the save, and nothing was saved.
func (t *editWorkflowTool) editOnce(ctx *rctx.ToolContext, args EditWorkflowParams) (resp ToolResponse, conflict bool) {
	change, failure := t.plan(ctx, args)
	if failure != nil {
		return *failure, false
	}
	if refusal := workflowSecretsRefusal(ctx, change); refusal != "" {
		return NewTextErrorResponse(refusal), false
	}
	draft, workflowName, slug, status := change.draft, change.NewName, change.NewSlug, change.status

	// Save the updated draft with synced name, only over the version read.
	if err := t.drafts.UpdateWorkflowDraftDefinitionAtVersion(ctx, draft.ID, draft.Version, workflowName, slug, change.NewDef, status); err != nil {
		if errors.Is(err, db.ErrWorkflowDraftVersionConflict) {
			return ToolResponse{}, true
		}
		if errors.Is(err, db.ErrWorkflowSlugTaken) {
			return NewTextErrorResponse(workflowSlugTakenMessage(slug)), false
		}
		return NewTextErrorResponse(fmt.Sprintf("Failed to save workflow: %v", err)), false
	}

	text := change.check.outcome("Workflow updated successfully.\n\nUse `get_workflow` to see the full result.", status)
	text += fileWorkflowSecretAsks(ctx, runCallers(t.repo), t.secrets, draft.ID, change.NewDef, status, change.Version+1)
	return NewTextResponse(text), false
}

// plan is what an edit_workflow call would save over the draft as it is
// now, or the error it answers with.
func (t *editWorkflowTool) plan(ctx *rctx.ToolContext, args EditWorkflowParams) (workflowChange, *ToolResponse) {
	fail := func(msg string) (workflowChange, *ToolResponse) {
		resp := NewTextErrorResponse(msg)
		return workflowChange{}, &resp
	}
	if t.repo == nil || t.drafts == nil {
		return fail("This tool requires a database connection and is not available in daemon-only mode")
	}
	if args.OldString == "" {
		return fail("old_string is required")
	}
	if args.NewString == "" {
		return fail("new_string is required (use delete operations explicitly if removing content)")
	}

	draft, err := resolveWorkflowDraft(ctx, t.drafts, args.ID)
	if err != nil {
		return fail(err.Error())
	}

	// Check for conflicts if expected_version is provided
	if args.ExpectedVersion != nil {
		if draft.Version != *args.ExpectedVersion {
			return fail(fmt.Sprintf(
				"Workflow was modified since you last viewed it.\n\n"+
					"Your version: %d\n"+
					"Current version: %d\n\n"+
					"Please call get_workflow again to see the latest changes.",
				*args.ExpectedVersion,
				draft.Version,
			))
		}
	}

	// Apply the text replacement
	oldContent := draft.Definition
	if !strings.Contains(oldContent, args.OldString) {
		return fail(
			"old_string not found in workflow. Make sure it matches exactly, including whitespace and indentation.\n\n" +
				"Tip: Use get_workflow to see the current content.",
		)
	}

	// Check for multiple matches
	count := strings.Count(oldContent, args.OldString)
	if count > 1 {
		return fail(fmt.Sprintf(
			"old_string appears %d times in the workflow. Please provide more context to ensure a unique match.",
			count,
		))
	}

	newContent := strings.Replace(oldContent, args.OldString, args.NewString, 1)

	// Validate exactly as run start will. A draft stores despite errors; a
	// workflow that is (or is being made) complete must pass, and on
	// rejection the stored workflow is left as it was.
	status := resolveToolStatus(args.Complete, draft)
	check := validateWorkflowForTool(ctx, t.repo, t.drafts, newContent)
	if rejection := check.gate("updated", status); rejection != "" {
		return fail(rejection)
	}

	// Extract name from the updated YAML to keep draft name in sync. The
	// gate above already rejected content that is not YAML.
	var wfMeta struct {
		Name string `yaml:"name"`
	}
	_ = yaml.Unmarshal([]byte(newContent), &wfMeta)
	workflowName := wfMeta.Name
	if workflowName == "" {
		workflowName = draft.Name // Keep existing name if not found in YAML
	}
	slug := generateSlugFromName(workflowName)

	change := workflowChange{
		Tool: EditWorkflowToolName, DraftID: draft.ID, Version: draft.Version,
		OldName: draft.Name, OldDef: oldContent, NewName: workflowName, NewSlug: slug, NewDef: newContent, Status: workflowStatusOf(status),
		status: status, check: check, draft: draft,
	}
	change.analyze(ctx, t.repo, t.drafts)
	return change, nil
}

// =============================================================================
// WRITE WORKFLOW TOOL
// =============================================================================

type WriteWorkflowParams struct {
	// ID selects an EXISTING draft; write_workflow never creates one. Required:
	// nothing binds a chat to a draft.
	ID string `json:"id" jsonschema:"required,description=Workflow UUID, slug, or name (from create_workflow or list_workflows)."`

	// Name is optional - overrides name in YAML if provided
	Name *string `json:"name,omitempty" jsonschema:"description=Workflow name. Overrides name in YAML if provided."`

	Content string `json:"content" jsonschema:"required,description=The complete workflow YAML content"`

	ExpectedVersion *int64 `json:"expected_version,omitempty" jsonschema:"description=Optional version number for conflict detection."`

	Complete *bool `json:"complete,omitempty" jsonschema:"description=true: mark complete (runnable; rejected on validation errors). false: save as a draft. Omitted: keep the current status."`
}

// WriteWorkflowResult is the structured response from write_workflow
type WriteWorkflowResult struct {
	ID      string `json:"id"`      // UUID of the draft
	Name    string `json:"name"`    // Display name
	Slug    string `json:"slug"`    // Reference name for ref: field
	Created bool   `json:"created"` // true if new, false if updated
	Status  string `json:"status"`  // "draft" or "complete"
}

type writeWorkflowTool struct {
	repo    workflowWriteStore
	drafts  writeWorkflowDrafts
	secrets DeclaredSecretFiler
}

const (
	WriteWorkflowToolName        = "write_workflow"
	writeWorkflowToolDescription = `Replace an existing workflow draft with YAML content.

**Usage:**
{
  "content": "name: my-workflow\nentry: [agent]\nnodes:\n  - id: agent\n    type: call_llm"
}

The content must be valid workflow YAML with at minimum:
- name: Workflow name
- entry: List of entry point node IDs  
- nodes: Array of node definitions
- edges: Array of edge definitions (optional for single-node workflows)

**Draft vs complete:**
A draft stores the content even with validation errors. A complete (runnable)
workflow must stay valid: content with errors is rejected unless you pass
complete: false, which saves it as a draft. Pass complete: true to mark it
complete once it validates.

**Parameters:**
- id: (required) Workflow UUID, slug, or name (the id returned by create_workflow, or from list_workflows).
- name: (optional) Overrides the name in YAML. Used for display name.
- content: (required) Complete workflow YAML content.
- expected_version: (optional) Version number for conflict detection.
- complete: (optional) true = mark complete, false = save as draft, omitted = keep current status.

**Response:**
The resulting status and every current validation error and warning, plus
JSON with id, name, slug, status, and created (false for updates).
The slug can be used in ref: fields to reference this workflow.`
)

func NewWriteWorkflowTool(repo workflowWriteStore, drafts writeWorkflowDrafts, opts ...WorkflowToolOption) Tool {
	tool := &writeWorkflowTool{repo: repo, drafts: drafts, secrets: workflowToolOptionsOf(opts).secrets}
	// The store also reads chats (toolStore); the approval preview resolves
	// the calling chat's user with it.
	callers, _ := repo.(runCallerStore)
	return &workflowApprovalTool[WriteWorkflowParams]{Tool: NewToolWrapper[WriteWorkflowParams, ToolResponse](tool), repo: callers, plan: tool.plan}
}

func (t *writeWorkflowTool) Name() string {
	return WriteWorkflowToolName
}

func (t *writeWorkflowTool) Description() string {
	return writeWorkflowToolDescription + workflowSecretsNote
}

func (t *writeWorkflowTool) RequiresPermission(args WriteWorkflowParams) (bool, error) {
	return false, nil // Workflow edits don't require file permission
}

func (t *writeWorkflowTool) Execute(ctx *rctx.ToolContext, args WriteWorkflowParams) (ToolResponse, error) {
	change, failure := t.plan(ctx, args)
	if failure != nil {
		return *failure, nil
	}
	if refusal := workflowSecretsRefusal(ctx, change); refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	draft, status, check := change.draft, change.status, change.check
	draft.Name = change.NewName
	draft.Slug = change.NewSlug

	// Save the updated draft with synced name/slug. A pinned expected_version
	// is enforced at the write, under the draft's lock, not only at the read
	// above: a write between the two is a conflict too. Without one, a full
	// replacement is the caller's intent whatever was there — except over a
	// workflow with secrets, whose card approved replacing exactly the
	// version read.
	save := func() error {
		return t.drafts.UpdateWorkflowDraftDefinition(ctx, draft.ID, draft.Name, draft.Slug, args.Content, status)
	}
	version := args.ExpectedVersion
	if version == nil && change.holdsSecrets() {
		version = &change.Version
	}
	if version != nil {
		save = func() error {
			return t.drafts.UpdateWorkflowDraftDefinitionAtVersion(ctx, draft.ID, *version, draft.Name, draft.Slug, args.Content, status)
		}
	}
	if err := save(); err != nil {
		if errors.Is(err, db.ErrWorkflowDraftVersionConflict) {
			return NewTextErrorResponse(fmt.Sprintf(
				"Workflow was modified since you last viewed it (your version: %d).\n\n"+
					"Please call get_workflow again to see the latest changes.",
				*version,
			)), nil
		}
		if errors.Is(err, db.ErrWorkflowSlugTaken) {
			return NewTextErrorResponse(workflowSlugTakenMessage(draft.Slug)), nil
		}
		return NewTextErrorResponse(fmt.Sprintf("Failed to save workflow: %v", err)), nil
	}
	var created bool // always false - we only update

	// Build the result
	result := WriteWorkflowResult{
		ID:      draft.ID,
		Name:    draft.Name,
		Slug:    draft.Slug,
		Created: created,
		Status:  string(status),
	}

	// Format response with both text and structured data
	action := "updated"
	if created {
		action = "created"
	}

	responseText := check.outcome(fmt.Sprintf(
		"Workflow '%s' %s successfully.\n\nID: %s\nSlug: %s (use in ref: fields)\n\nUse `get_workflow` to see the full result.",
		draft.Name, action, draft.ID, draft.Slug,
	), status)
	responseText += fileWorkflowSecretAsks(ctx, runCallers(t.repo), t.secrets, draft.ID, args.Content, status, change.Version+1)

	return WithResponseMetadata(NewTextResponse(responseText), result), nil
}

// plan is what a write_workflow call would save over the draft as it is
// now, or the error it answers with.
func (t *writeWorkflowTool) plan(ctx *rctx.ToolContext, args WriteWorkflowParams) (workflowChange, *ToolResponse) {
	fail := func(msg string) (workflowChange, *ToolResponse) {
		resp := NewTextErrorResponse(msg)
		return workflowChange{}, &resp
	}
	if t.repo == nil || t.drafts == nil {
		return fail("This tool requires a database connection and is not available in daemon-only mode")
	}

	if args.Content == "" {
		return fail("content is required")
	}

	// Extract the name from the YAML
	var wfMeta struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal([]byte(args.Content), &wfMeta); err != nil {
		return fail(fmt.Sprintf("Failed to parse workflow YAML: %v", err))
	}

	// Determine the workflow name: param > YAML
	workflowName := wfMeta.Name
	if args.Name != nil && *args.Name != "" {
		workflowName = *args.Name
	}
	if workflowName == "" {
		return fail("Workflow name is required. Provide it via the 'name' parameter or in the YAML content.")
	}

	draft, err := resolveWorkflowDraft(ctx, t.drafts, args.ID)
	if err != nil {
		return fail(err.Error())
	}

	// Validate exactly as run start will. A draft stores despite errors; a
	// workflow that is (or is being made) complete must pass.
	status := resolveToolStatus(args.Complete, draft)
	check := validateWorkflowForTool(ctx, t.repo, t.drafts, args.Content)
	if rejection := check.gate("saved", status); rejection != "" {
		return fail(rejection)
	}

	// Check for conflicts if expected_version is provided
	if args.ExpectedVersion != nil {
		if draft.Version != *args.ExpectedVersion {
			return fail(fmt.Sprintf(
				"Workflow was modified since you last viewed it.\n\n"+
					"Your version: %d\n"+
					"Current version: %d\n\n"+
					"Please call get_workflow again to see the latest changes.",
				*args.ExpectedVersion,
				draft.Version,
			))
		}
	}

	change := workflowChange{
		Tool: WriteWorkflowToolName, DraftID: draft.ID, Version: draft.Version,
		OldName: draft.Name, OldDef: draft.Definition, NewName: workflowName, NewSlug: generateSlugFromName(workflowName), NewDef: args.Content,
		Status: workflowStatusOf(status), status: status, check: check, draft: draft,
	}
	change.analyze(ctx, t.repo, t.drafts)
	return change, nil
}

// =============================================================================
// HELPER FUNCTIONS
// =============================================================================

// generateSlugFromName is the slug a workflow name is stored and compared
// under — workflowref.Slug, the one slug every surface uses.
func generateSlugFromName(name string) string {
	return workflowref.Slug(name)
}

// workflowSlugTakenMessage is what the model sees when a name maps to a slug the
// user already has. Retrying the same name cannot succeed.
func workflowSlugTakenMessage(slug string) string {
	return fmt.Sprintf(
		"A workflow with slug %q already exists. Choose a different name, or call `list_workflows` to find the existing one and pass its `id` to the editing tools.",
		slug)
}

// runCallers is repo as the store the calling chat is read with, or nil.
func runCallers(repo any) runCallerStore {
	if r, ok := repo.(runCallerStore); ok && r != nil {
		return r
	}
	return nil
}
