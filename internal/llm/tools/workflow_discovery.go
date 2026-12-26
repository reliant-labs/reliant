// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	"gopkg.in/yaml.v3"
)

// =============================================================================
// LIST WORKFLOWS TOOL
// =============================================================================

type ListWorkflowsParams struct {
	// No user-facing parameters — always returns all workflows from all sources.
}

type listWorkflowsTool struct {
	repo   listWorkflowsStore
	drafts listWorkflowsDrafts
}

const (
	ListWorkflowsToolName        = "list_workflows"
	listWorkflowsToolDescription = `Lists all available workflows (builtin, project, and user-created).

WHEN TO USE:
- To discover available workflows
- To find workflow patterns for common use cases
- Before using get_workflow to view details

RETURNS:
A table of workflows with their descriptions and source (builtin, project, or user).
User workflows also list their draft UUID; builtin and project workflows have none.

Any handle in the Workflow column can be passed straight to get_workflow as id.`
)

func NewListWorkflowsTool(repo listWorkflowsStore, drafts listWorkflowsDrafts) Tool {
	tool := &listWorkflowsTool{repo: repo, drafts: drafts}
	return NewToolWrapper[ListWorkflowsParams, ToolResponse](tool)
}

func (t *listWorkflowsTool) Name() string {
	return ListWorkflowsToolName
}

func (t *listWorkflowsTool) Description() string {
	return listWorkflowsToolDescription
}

func (t *listWorkflowsTool) RequiresPermission(args ListWorkflowsParams) (bool, error) {
	return false, nil
}

func (t *listWorkflowsTool) Execute(ctx *rctx.ToolContext, args ListWorkflowsParams) (ToolResponse, error) {
	source := "all"
	// Only a node reads the structured output, so only its call pays for
	// validating each project workflow.
	structured := isNodeCall(ctx.Context)

	type workflowInfo struct {
		name        string
		id          string // draft UUID; empty for builtin and project workflows, which have no row
		description string
		source      string
		status      string         // "draft" or "complete"
		isValid     bool           // computed now, never stored
		listing     listedWorkflow // what the structured output reads
	}
	var workflows []workflowInfo

	// Get builtin workflows
	if source == "all" || source == "builtin" {
		entries, err := builtin.BuiltinWorkflowsFS.ReadDir(".")
		if err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
					continue
				}

				name := strings.TrimSuffix(entry.Name(), ".yaml")
				if builtin.IsInternalWorkflow(name) {
					continue
				}

				data, err := builtin.BuiltinWorkflowsFS.ReadFile(entry.Name())
				if err != nil {
					continue
				}

				var wf struct {
					Name        string `yaml:"name"`
					Title       string `yaml:"title"`
					Description string `yaml:"description"`
				}
				if err := yaml.Unmarshal(data, &wf); err != nil {
					continue
				}

				desc := wf.Description
				if desc == "" {
					desc = "(no description)"
				}
				if wf.Title != "" {
					desc = wf.Title + " — " + desc
				}

				workflows = append(workflows, workflowInfo{
					name:        wf.Name,
					description: desc,
					source:      "builtin",
					status:      string(db.WorkflowDraftStatusComplete),
					isValid:     true,
					// The embedded file's stem is what builtin:// loads.
					listing: listedWorkflow{ref: workflowref.BuiltinScheme + name, declaredName: wf.Name, definition: data, valid: true},
				})
			}
		}
	}

	// Get project workflows (from .reliant/workflows/ synced via daemon),
	// indexed as every surface indexes them (workflowsource): a file no ref
	// can address — no name:, a name another file shares — is listed invalid.
	if (source == "all" || source == "project") && t.repo != nil {
		if ctx.Project != nil && ctx.Project.ID != "" {
			index, err := workflowsource.ProjectIndex(ctx, t.repo, ctx.Project.ID)
			if err == nil {
				for _, entry := range index.Entries() {
					var wf struct {
						Description string `yaml:"description"`
					}
					if err := yaml.Unmarshal(entry.Content, &wf); err != nil {
						continue
					}

					desc := wf.Description
					if desc == "" {
						desc = "(no description)"
					}
					// The address a ref resolves to: "<repo>/<slug>" for a
					// nested repo's workflow whose bare name is not its own.
					name := entry.Address
					if name == "" {
						name = entry.Location()
					}
					if entry.Problem != nil {
						desc = entry.Problem.Error()
					} else if entry.Warning != nil {
						desc += " (" + entry.Warning.Error() + ")"
					}

					listing := listedWorkflow{declaredName: entry.Name, definition: entry.Content}
					if listing.declaredName == "" {
						listing.declaredName = entry.Location()
					}
					// The table's Valid says a ref can address the file; the
					// structured output also asks whether it would start.
					if entry.Problem == nil {
						listing.ref = entry.Address
						listing.valid = structured && (t.drafts == nil || !validateWorkflowForTool(ctx, t.repo, t.drafts, string(entry.Content)).hasErrors())
					}

					workflows = append(workflows, workflowInfo{
						name:        name,
						description: desc,
						source:      "project",
						status:      string(db.WorkflowDraftStatusComplete),
						isValid:     entry.Problem == nil,
						listing:     listing,
					})
				}
			}
		}
	}

	// Get the user's visible workflows — drafts included, since the agent
	// iterates on them — each with its status and validity computed NOW
	// (validity is never stored; it goes stale when validation gets stricter).
	if (source == "all" || source == "user") && t.drafts != nil {
		userID, ok := auth.GetUserIDFromContext(ctx)
		if ok && userID != "" {
			userWorkflows, err := t.drafts.ListWorkflowDraftsByUser(ctx, userID)
			if err == nil {
				for _, wf := range userWorkflows {
					if wf.IsHidden {
						continue
					}
					desc := "(no description)"
					if wf.Description != nil && *wf.Description != "" {
						desc = *wf.Description
					}

					valid := !validateWorkflowForTool(ctx, t.repo, t.drafts, wf.Definition).hasErrors()
					listing := listedWorkflow{ref: wf.Slug, declaredName: wf.Name, definition: []byte(wf.Definition), valid: valid}
					if wf.Description != nil {
						listing.storedDescription = *wf.Description
					}

					workflows = append(workflows, workflowInfo{
						name:        wf.Slug,
						id:          wf.ID,
						description: desc,
						source:      "user",
						status:      string(wf.Status),
						isValid:     valid,
						listing:     listing,
					})
				}
			}
		}
	}

	// Sort by name
	sort.Slice(workflows, func(i, j int) bool {
		return workflows[i].name < workflows[j].name
	})

	respond := func(text string) ToolResponse {
		response := NewTextResponse(text)
		if !structured {
			return response
		}
		listed := make([]listedWorkflow, len(workflows))
		for i, wf := range workflows {
			listed[i] = wf.listing
			listed[i].source, listed[i].status = wf.source, wf.status
		}
		return WithResponseMetadata(response, listWorkflowsMetadata(listed))
	}

	var sb strings.Builder
	sb.WriteString("# Available Workflows\n\n")

	if len(workflows) == 0 {
		sb.WriteString("No workflows found.\n")
		return respond(sb.String()), nil
	}

	sb.WriteString("| Workflow | ID | Source | Status | Valid | Description |\n")
	sb.WriteString("|----------|----|--------|--------|-------|-------------|\n")
	for _, wf := range workflows {
		desc := wf.description
		if len(desc) > 200 {
			desc = headBytes(desc, 197) + "..."
		}
		valid := "✓"
		if !wf.isValid {
			valid = "✗"
		}
		id := "—"
		if wf.id != "" {
			id = "`" + wf.id + "`"
		}
		fmt.Fprintf(&sb, "| `%s` | %s | %s | %s | %s | %s |\n", wf.name, id, wf.source, wf.status, valid, desc)
	}

	t.writeProvenance(ctx, &sb)

	// The Workflow column holds whatever handle that source has — a draft slug,
	// a project slug, or a builtin name — and get_workflow's `id` accepts all
	// three, so anything in this table can be pasted straight into it.
	sb.WriteString("\nUse `get_workflow` with the `id` parameter to view the full YAML. " +
		"`id` accepts the Workflow name/slug above or the UUID; it is required.\n" +
		"Builtin and project workflows are read-only — copy one with `create_workflow` to make an editable draft.\n")

	return respond(sb.String()), nil
}

// =============================================================================
// GET WORKFLOW TOOL
// =============================================================================

type GetWorkflowParams struct {
	ID        string `json:"id" jsonschema:"required,description=Workflow UUID, slug, or name (from create_workflow or list_workflows)."`
	StartLine *int   `json:"start_line,omitempty" jsonschema:"description=1-based first line of the YAML to return. Only needed for a workflow too large to arrive at once: the response names the start_line that continues."`
	LineCount *int   `json:"line_count,omitempty" jsonschema:"description=How many YAML lines to return from start_line. Omit for as many as fit."`
}

type getWorkflowTool struct {
	repo   getWorkflowStore
	drafts getWorkflowDrafts
}

const (
	GetWorkflowToolName        = "get_workflow"
	getWorkflowToolDescription = `Gets the full YAML definition of a workflow.

WHEN TO USE:
- To view the current state of the workflow you're editing
- Before making edits to understand the structure
- To read a builtin or project workflow as a starting point

PARAMETERS:
- id: (required) Workflow UUID, slug, or name — including a builtin or project
  workflow name straight out of list_workflows, or the id from create_workflow.

- start_line, line_count: (optional) a window of the YAML's lines. A workflow
  that fits arrives whole; a larger one arrives as its first lines that fit,
  with the exact start_line that continues it.

RETURNS:
The complete workflow YAML with validation status. For editable drafts it also
returns the version and timestamp; pass that version as expected_version to
edit_workflow/write_workflow for conflict detection.

Builtin and project workflows are read-only and have no version — copy one into
create_workflow to get an editable draft.`
)

func NewGetWorkflowTool(repo getWorkflowStore, drafts getWorkflowDrafts) Tool {
	tool := &getWorkflowTool{repo: repo, drafts: drafts}
	return NewToolWrapper[GetWorkflowParams, ToolResponse](tool)
}

func (t *getWorkflowTool) Name() string {
	return GetWorkflowToolName
}

func (t *getWorkflowTool) Description() string {
	return getWorkflowToolDescription
}

func (t *getWorkflowTool) RequiresPermission(args GetWorkflowParams) (bool, error) {
	return false, nil
}

func (t *getWorkflowTool) Execute(ctx *rctx.ToolContext, args GetWorkflowParams) (ToolResponse, error) {
	if t.repo == nil || t.drafts == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}

	draft, err := resolveWorkflowDraft(ctx, t.drafts, args.ID)
	if err == nil {
		return formatWorkflowDraftResponse(draft, validateWorkflowForTool(ctx, t.repo, t.drafts, draft.Definition), args.window())
	}

	// list_workflows advertises builtin and project workflows alongside drafts,
	// but neither has a row in workflow_drafts — so without this fallback every
	// builtin name in that table is a dead end. They are read-only: there is
	// nothing to edit and no version to pass back.
	if args.ID != "" {
		if yamlContent, source, found := t.findReadOnlyWorkflow(ctx, args.ID); found {
			return formatReadOnlyWorkflowResponse(args.ID, source, yamlContent, validateWorkflowForTool(ctx, t.repo, t.drafts, yamlContent), args.window()), nil
		}
	}

	return NewTextErrorResponse(err.Error()), nil
}

// findReadOnlyWorkflow looks up a workflow that exists as YAML rather than as a
// draft row: a builtin from the embedded FS, or a project workflow synced into
// the project config by the daemon. Matches on the file/slug handle and on the
// `name:` inside the YAML, because list_workflows shows the former for project
// workflows and the latter for builtins.
func (t *getWorkflowTool) findReadOnlyWorkflow(ctx *rctx.ToolContext, idOrName string) (yamlContent string, source string, found bool) {
	handle := strings.TrimSpace(idOrName)

	entries, err := builtin.BuiltinWorkflowsFS.ReadDir(".")
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
				continue
			}
			fileName := strings.TrimSuffix(entry.Name(), ".yaml")
			if builtin.IsInternalWorkflow(fileName) {
				continue
			}
			data, err := builtin.BuiltinWorkflowsFS.ReadFile(entry.Name())
			if err != nil {
				continue
			}
			var wf struct {
				Name string `yaml:"name"`
			}
			if err := yaml.Unmarshal(data, &wf); err != nil {
				continue
			}
			if handle == fileName || handle == wf.Name {
				return string(data), "builtin", true
			}
		}
	}

	if t.repo == nil || ctx == nil || ctx.Project == nil || ctx.Project.ID == "" {
		return "", "", false
	}
	// A project workflow is addressed by its name: (as a slug, with or
	// without project://), the one rule every surface resolves by.
	index, err := workflowsource.ProjectIndex(ctx, t.repo, ctx.Project.ID)
	if err != nil {
		return "", "", false
	}
	entry, err := index.Lookup(workflowref.ProjectSlug(handle))
	if err != nil {
		return "", "", false
	}
	return string(entry.Content), "project", true
}

// formatReadOnlyWorkflowResponse renders a builtin or project workflow. It
// deliberately omits ID and version — there is no draft to edit and nothing to
// pass to expected_version — and points at the one action that does work.
func formatReadOnlyWorkflowResponse(name, source, yamlContent string, check workflowToolCheck, window yamlWindowRequest) ToolResponse {
	var sb strings.Builder

	fmt.Fprintf(&sb, "# Workflow: %s\n\n", name)
	fmt.Fprintf(&sb, "**Source:** %s (read-only)\n", source)
	writeValidationSection(&sb, check)

	writeWorkflowYAML(&sb, name, yamlContent, window)
	sb.WriteString("---\n")
	sb.WriteString("This workflow is not an editable draft, so `edit_workflow` and `write_workflow` do not apply to it.\n" +
		"Pass this YAML to `create_workflow` as `content` to start an editable copy.\n")

	return NewTextResponse(sb.String())
}

func formatWorkflowDraftResponse(draft *db.WorkflowDraft, check workflowToolCheck, window yamlWindowRequest) (ToolResponse, error) {
	var sb strings.Builder

	fmt.Fprintf(&sb, "# Workflow: %s\n\n", draft.Name)
	fmt.Fprintf(&sb, "**ID:** `%s`\n", draft.ID)
	// Lifecycle is stored; validity is computed now, from the same
	// validation as the section below.
	switch {
	case draft.Status == db.WorkflowDraftStatusComplete && check.hasErrors():
		sb.WriteString("**Status:** complete, but it fails validation now — it will not run until fixed\n")
	case draft.Status == db.WorkflowDraftStatusComplete:
		sb.WriteString("**Status:** complete (runnable)\n")
	case check.hasErrors():
		sb.WriteString("**Status:** draft (not runnable) — has validation errors\n")
	default:
		sb.WriteString("**Status:** draft (not runnable) — valid; mark it complete with `complete: true`\n")
	}
	if draft.IsHidden {
		sb.WriteString("**Visibility:** hidden\n")
	}
	if draft.Description != nil && *draft.Description != "" {
		fmt.Fprintf(&sb, "**Description:** %s\n", *draft.Description)
	}

	writeValidationSection(&sb, check)

	writeWorkflowYAML(&sb, draft.ID, draft.Definition, window)
	sb.WriteString("---\n")
	// The version is the only way to obtain the value that edit_workflow and
	// write_workflow take as expected_version, which is what stops an agent
	// write from silently clobbering a user's unsaved canvas edits.
	fmt.Fprintf(&sb, "**Version:** `%d`\n", draft.Version)
	fmt.Fprintf(&sb, "**Updated at:** `%s`\n", draft.UpdatedAt.Format(time.RFC3339))
	sb.WriteString("\nUse `edit_workflow` for small changes or `write_workflow` to replace entirely.\n" +
		"Pass `expected_version` with the version above to be told about conflicting edits instead of overwriting them.\n")

	return NewTextResponse(sb.String()), nil
}

// yamlWindowRequest is the part of a workflow's YAML get_workflow was asked
// for: start is 1-based, count 0 means as many lines as fit.
type yamlWindowRequest struct{ start, count int }

func (p GetWorkflowParams) window() yamlWindowRequest {
	w := yamlWindowRequest{start: 1}
	if p.StartLine != nil && *p.StartLine > 1 {
		w.start = *p.StartLine
	}
	if p.LineCount != nil && *p.LineCount > 0 {
		w.count = *p.LineCount
	}
	return w
}

// workflowYAMLBudget is how many bytes of YAML one get_workflow response
// carries, under the read ceiling it is delivered with (outputCeilingFor)
// with room for the header, the validation section and the footer. A larger
// workflow arrives as whole lines plus the call that continues, never cut
// mid-line by the generic truncation.
const workflowYAMLBudget = MaxReadSize - 16_000

// writeWorkflowYAML writes the requested window of content as a yaml block.
// A window that is not the whole document says which lines it holds and how
// to read on.
func writeWorkflowYAML(sb *strings.Builder, id, content string, w yamlWindowRequest) {
	writeWorkflowYAMLWithin(sb, id, content, w, workflowYAMLBudget)
}

func writeWorkflowYAMLWithin(sb *strings.Builder, id, content string, w yamlWindowRequest, budget int) {
	lines := strings.SplitAfter(content, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	total := len(lines)
	first := w.start
	if first > total {
		first = total + 1
	}
	last, size := first-1, 0
	for i := first - 1; i < total; i++ {
		if w.count > 0 && last-first+1 >= w.count {
			break
		}
		if size+len(lines[i]) > budget && last >= first {
			break
		}
		size += len(lines[i])
		last = i + 1
	}

	sb.WriteString("\n```yaml\n")
	window := strings.Join(lines[first-1:last], "")
	sb.WriteString(window)
	if window != "" && !strings.HasSuffix(window, "\n") {
		sb.WriteString("\n")
	}
	sb.WriteString("```\n\n")
	if first == 1 && last == total {
		return
	}
	if first > total {
		fmt.Fprintf(sb, "**start_line %d is past the end: the YAML has %d lines.**\n\n", w.start, total)
		return
	}
	fmt.Fprintf(sb, "**Lines %d-%d of %d shown.**", first, last, total)
	if last < total {
		fmt.Fprintf(sb, " To continue, call get_workflow again with id `%s` and start_line=%d.", id, last+1)
	}
	sb.WriteString("\n\n")
}

// =============================================================================
// GET WORKFLOW SUGGESTIONS TOOL
// =============================================================================

type GetWorkflowSuggestionsParams struct {
	// No parameters - returns static suggestions
}

type getWorkflowSuggestionsTool struct{}

const (
	GetWorkflowSuggestionsToolName        = "get_workflow_suggestions"
	getWorkflowSuggestionsToolDescription = `Returns static design suggestions for building workflows.

WHEN TO USE:
- Before starting a new workflow design
- When encountering complexity or unexpected behavior
- To learn best practices for edges, joins, loops, and conditions

RETURNS:
Markdown document with categorized suggestions covering:
- Structure and organization
- Edge routing patterns
- Node vs edge conditions
- Join behavior with conditional sources
- Loop patterns and outputs
- Testing strategies

Note: These are static suggestions. Future calls yield the same results.`
)

func NewGetWorkflowSuggestionsTool() Tool {
	tool := &getWorkflowSuggestionsTool{}
	return NewToolWrapper[GetWorkflowSuggestionsParams, ToolResponse](tool)
}

func (t *getWorkflowSuggestionsTool) Name() string {
	return GetWorkflowSuggestionsToolName
}

func (t *getWorkflowSuggestionsTool) Description() string {
	return getWorkflowSuggestionsToolDescription
}

func (t *getWorkflowSuggestionsTool) RequiresPermission(args GetWorkflowSuggestionsParams) (bool, error) {
	return false, nil
}

func (t *getWorkflowSuggestionsTool) Execute(ctx *rctx.ToolContext, args GetWorkflowSuggestionsParams) (ToolResponse, error) {
	suggestions := `# Workflow Design Suggestions

> **Note:** These are static suggestions. Future calls to this tool will yield the same results.

---

## Structure & Organization

### Break Up Large Workflows
- **Large inline workflows (>8 nodes)** become hard to test and reason about
- Extract complex sections into separate sub-workflows

### Sub-Workflow Options
| Approach | Pros | Cons |
|----------|------|------|
| **Inline** (` + "`inline:`" + `) | Access root ` + "`inputs.*`" + ` directly, tightly coupled | Harder to test in isolation |
| **Referenced** (` + "`ref:`" + `) | Reusable, testable, explicit contract | Must plumb args explicitly |

- Workflows can **nest arbitrarily deep** - extract complexity into layers
- Use **presets** when multiple nodes share the same agent configuration

---

## Edge Routing

### Parallel Execution
` + "```yaml" + `
# ✅ CORRECT: Separate edge blocks for parallel
- from: fanout
  default: task_a
- from: fanout
  default: task_b
- from: fanout
  default: task_c

# ❌ WRONG: Multiple cases = sequential (first-match-wins)
- from: fanout
  cases:
    - to: task_a  # Only this one triggers!
    - to: task_b
    - to: task_c
` + "```" + `

### Key Principles
- Edge cases use **first-match-wins** (like a switch statement)
- Edge ` + "`default`" + ` fires when **NO case matches** - be explicit
- Prefer **node ` + "`condition`" + `** over complex edge routing for skip logic

---

## Node Conditions vs Edge Conditions

| Use | For |
|-----|-----|
| **Node ` + "`condition`" + `** | "Should this step execute?" - simpler, self-contained |
| **Edge ` + "`condition`" + `** | "Where should we route based on output?" - true branching |

` + "```yaml" + `
# Node condition - step decides if it runs
- id: lint
  type: run
  condition: "'lint' in inputs.steps"  # Self-filtering
  command: npm run lint

# Edge condition - route based on output
- from: validate
  cases:
    - to: success
      condition: "nodes.validate.exit_code == 0"
  default: failure
` + "```" + `

---

## Joins

### Critical: Conditional Sources

` + "```yaml" + `
# ✅ CORRECT: Use node condition for optional join sources
- id: lint
  type: run
  condition: "'lint' in inputs.steps"  # Skipped nodes auto-satisfy join

- id: join_checks
  type: join
  condition: all  # Works correctly - skipped lint counts as satisfied
` + "```" + `

` + "```yaml" + `
# ❌ WRONG: Edge conditions for optional join sources
- from: fanout
  cases:
    - to: lint
      condition: "'lint' in inputs.steps"  # If false, join waits forever!
` + "```" + `

### Join Conditions
- ` + "`condition: all`" + ` - Wait for all sources (skipped via node condition = satisfied)
- ` + "`condition: any`" + ` - Fire when first source completes

---

## Loops

### Define Explicit Outputs
The ` + "`while`" + ` condition evaluates the inline workflow's ` + "`outputs`" + `:

` + "```yaml" + `
- id: retry_loop
  type: loop
  while: "outputs.failed == true && iter.iteration < inputs.max_retries"
  inline:
    outputs:
      failed: "{{nodes.verify.exit_code != 0}}"  # Explicit output for while
    nodes:
      - id: attempt
        ...
      - id: verify
        type: run
        command: npm test
` + "```" + `

### Tips
- ` + "`iter.iteration`" + ` is **0-indexed** - use ` + "`iter.iteration + 1`" + ` for display
- Complex retry logic? Extract the retry target to a **referenced workflow**
- Test loop termination explicitly - what outputs make ` + "`while`" + ` become false?

---

## Testing with Scenarios

### Coverage Strategy
- Test **each conditional path combination**
- Parallel execution **multiplies test cases** - test with different enabled steps
- Test **loop termination** explicitly

### Scenario Tips
- Use ` + "`node:`" + ` field to target specific nodes (including inside loops: ` + "`loop_id.node_id`" + `)
- Mock validation nodes with ` + "`exit_code: 0`" + ` or ` + "`exit_code: 1`" + `
- Check ` + "`reached`" + ` and ` + "`not_reached`" + ` to verify routing

---

## Quick Reference

| Problem | Solution |
|---------|----------|
| Nodes share same agent config | Use presets |
| Large inline workflow | Extract to referenced sub-workflow |
| Need parallel execution | Separate edge blocks from same source |
| Optional step in a join | Use node ` + "`condition`" + `, not edge condition |
| Loop doesn't terminate | Define explicit ` + "`outputs`" + ` for ` + "`while`" + ` |
| Complex skip logic | Prefer node ` + "`condition`" + ` over edge routing |
`

	return NewTextResponse(suggestions), nil
}

// writeValidationSection renders a workflow's current validation: every error
// and every warning, from the same run-start-equivalent validation the
// editing tools apply.
func writeValidationSection(sb *strings.Builder, check workflowToolCheck) {
	if check.hasErrors() {
		sb.WriteString("\n**⚠ Validation Errors:**\n```\n")
		if check.syntaxErr != nil {
			sb.WriteString(check.syntaxErr.Error() + "\n")
		} else {
			for _, e := range check.result.Errors() {
				sb.WriteString(e.Error() + "\n")
			}
		}
		sb.WriteString("```\n")
	} else {
		sb.WriteString("**Validation:** ✓ Valid\n")
	}
	if w := check.warningsText(); w != "" {
		sb.WriteString("\n" + w)
	}
}

// workflowProvenanceReader says which machine and commit each synced copy of
// a project workflow comes from (catalogreads.Catalog.ProjectWorkflowProvenance). A store
// without it lists no provenance.
type workflowProvenanceReader interface {
	ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]config.WorkflowProvenance, error)
}

// writeProvenance lists where each project workflow is defined: every machine
// that syncs it, the file, and the branch, commit and state it was synced at
// ("machine cicd at control-plane/.reliant/workflows/release.yaml @ main
// 1a2b3c4, clean"), flagging a copy on a feature branch or with uncommitted
// changes. A run executes its own machine's copy, so two machines can run
// different definitions of one name; this is where that shows.
func (t *listWorkflowsTool) writeProvenance(ctx *rctx.ToolContext, sb *strings.Builder) {
	reader, ok := t.repo.(workflowProvenanceReader)
	if !ok || ctx.Project == nil || ctx.Project.ID == "" {
		return
	}
	provenance, err := reader.ProjectWorkflowProvenance(ctx, ctx.Project.ID)
	if err != nil || len(provenance) == 0 {
		return
	}
	sb.WriteString("\n## Where project workflows are defined\n\n")
	sb.WriteString("A run reads the copy on the machine it runs on.\n\n")
	for _, p := range provenance {
		name := p.Name
		if name == "" {
			name = p.RelativePath
		}
		fmt.Fprintf(sb, "- `%s`: %s\n", name, p.Describe())
		for _, w := range p.Warnings() {
			fmt.Fprintf(sb, "  - ⚠ %s\n", w)
		}
	}
}
