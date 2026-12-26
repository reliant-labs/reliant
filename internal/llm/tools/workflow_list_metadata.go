// Copyright (c) 2025 Reliant Labs
package tools

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/untrusted"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const (
	// listWorkflowsMaxEntries bounds the structured listing, which a workflow
	// node carries in its output; the text table is not cut.
	listWorkflowsMaxEntries = 200
	// listWorkflowsNameRunes and listWorkflowsDescriptionRunes bound the
	// strings people write.
	listWorkflowsNameRunes        = 200
	listWorkflowsDescriptionRunes = 300
)

// ListWorkflowsResponseMetadata is the machine-readable half of
// list_workflows' result.
type ListWorkflowsResponseMetadata struct {
	Workflows []ListedWorkflow `json:"workflows"`
	// Total is how many workflows there are, before the cut.
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

// ListedWorkflow is one workflow of the listing.
type ListedWorkflow struct {
	// Ref is what start_run's workflow param takes, or "" when no ref reaches
	// this entry: a project file that cannot be addressed, or one the owner's
	// saved workflow of the same name shadows.
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Source      string `json:"source" jsonschema:"enum=builtin,enum=project,enum=saved"`
	Status      string `json:"status" jsonschema:"enum=draft,enum=complete"`
	// Runnable is whether Ref names a complete, valid workflow that start_run
	// can be given.
	Runnable bool `json:"runnable"`
	// AutomationOnly is the definition's: no chat starts it (start_run does).
	AutomationOnly bool `json:"automation_only"`
	// Hidden is the definition's: a building block, left out of pickers.
	Hidden bool `json:"hidden"`
	// RequiredInputs are the inputs whoever starts it must fill.
	RequiredInputs []string `json:"required_inputs"`
}

// listedWorkflow is one row of the listing as the tool read it.
type listedWorkflow struct {
	ref          string
	declaredName string
	definition   []byte
	// storedDescription is a saved workflow's own, for a definition with none.
	storedDescription string
	// source is the table's word: builtin, project or user.
	source, status string
	valid          bool
}

// listWorkflowsMetadata renders the listing's rows, in their order, as the
// structured output.
func listWorkflowsMetadata(rows []listedWorkflow) ListWorkflowsResponseMetadata {
	// A bare name resolves to the owner's saved workflow before the project's
	// (workflowref.Resolve), so a project workflow sharing a slug with one has
	// no ref of its own. A repo-qualified address names the project's alone.
	saved := map[string]bool{}
	for _, row := range rows {
		if row.source == "user" {
			saved[row.ref] = true
		}
	}

	meta := ListWorkflowsResponseMetadata{
		Workflows: []ListedWorkflow{},
		Total:     len(rows),
		Truncated: len(rows) > listWorkflowsMaxEntries,
	}
	if meta.Truncated {
		rows = rows[:listWorkflowsMaxEntries]
	}
	for _, row := range rows {
		entry := ListedWorkflow{
			Ref:            row.ref,
			Name:           untrusted.Line(row.declaredName, listWorkflowsNameRunes),
			Source:         row.source,
			Status:         row.status,
			RequiredInputs: []string{},
		}
		switch {
		case row.source == "user":
			entry.Source = "saved"
		case row.source == "project" && saved[row.ref]:
			entry.Ref = ""
		}
		description := row.storedDescription
		wf, err := wfyaml.ParseWorkflow(row.definition)
		if err == nil {
			entry.Title = untrusted.Line(wf.GetTitle(), listWorkflowsNameRunes)
			if wf.GetDescription() != "" {
				description = wf.GetDescription()
			}
			entry.AutomationOnly = wf.GetAutomationOnly()
			entry.Hidden = wf.GetHidden()
			for _, input := range validation.RequiredParamInputs(wf.GetInputs()) {
				entry.RequiredInputs = append(entry.RequiredInputs, untrusted.Line(input, listWorkflowsNameRunes))
			}
		}
		entry.Description = untrusted.Line(description, listWorkflowsDescriptionRunes)
		// builtin://conversation is reserved for general chats: the launcher
		// refuses any other start of it.
		entry.Runnable = err == nil && row.valid && row.status == string(db.WorkflowDraftStatusComplete) &&
			entry.Ref != "" && entry.Ref != workflowref.BuiltinScheme+"conversation"
		meta.Workflows = append(meta.Workflows, entry)
	}
	return meta
}
