// Copyright (c) 2026 Reliant Labs
package validation

import (
	"fmt"
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

const builtinRefPrefix = "builtin://"

// validateTriggerDefault checks enabled_by_default. The server turns such a
// trigger on for a person who chose nothing, so it must be able to run on
// nothing they chose: a schedule (an event source needs an account to listen
// through), with a default for every input the workflow requires.
//
// Only a built-in's is ever acted on. A fork of one keeps the line, so
// elsewhere it is a warning, not an error.
func validateTriggerDefault(wf *reliantv1.Workflow, wt *reliantv1.WorkflowTrigger, opts *ValidationOptions, path []string, result *Result) {
	if !wt.GetEnabledByDefault() {
		return
	}
	const field = "enabled_by_default"
	if wt.GetSchedule() == nil {
		result.AddErrorWithSuggestion(CategoryTrigger, path, field,
			"only a schedule can be on by default: any other source listens through an account the person has to choose",
			"remove enabled_by_default, or give the trigger a schedule")
	}
	var missing []string
	for name, input := range wf.GetInputs() {
		if _, mapped := wt.GetInputs()[name]; !mapped && model.IsInputRequired(input) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		result.AddErrorWithSuggestion(CategoryTrigger, path, field,
			fmt.Sprintf("required input(s) %s have no default, and nobody is asked for them when a trigger is on by default", strings.Join(missing, ", ")),
			"give each a default, or map it in the trigger's inputs")
	}
	if opts == nil {
		return
	}
	if ref := strings.TrimSpace(opts.CanonicalWorkflowRef); ref != "" && !strings.HasPrefix(ref, builtinRefPrefix) {
		result.AddWarning(CategoryTrigger, path, field,
			"only a workflow that ships with Reliant is turned on by default; this one runs once somebody enables it")
	}
}
