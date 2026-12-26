// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	yaml "gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// AddStartFindings adds to result what would stop a run of wf before its first
// node: the templates a run resolves at its start are resolved here by the same
// pass (ResolveWorkflowTemplates), over the inputs' defaults. Static analysis
// checks an expression in the scope it is meant for, and cannot see one that
// the run reads too early.
//
// An expression that does not compile fails every run, whatever its inputs, so
// it is an error. One that fails on a value is a warning: the value may be a
// required input that only a run has.
//
// A workflow that is invalid already gets no start findings: they would repeat
// what is wrong with it. Only wf itself is checked, not the workflows it refs:
// a run resolves its root definition alone.
func AddStartFindings(wf *reliantv1.Workflow, result *validation.Result) {
	addStartFindings(wf, result, runtimeEvaluatedNodeKeys)
}

// addStartFindings is AddStartFindings for a run that leaves deferredKeys for
// its nodes' execution.
func addStartFindings(wf *reliantv1.Workflow, result *validation.Result, deferredKeys map[string]bool) {
	if wf == nil || result == nil || result.HasErrors() {
		return
	}
	// The run's own round trip (load_workflow.go re-marshals what it parsed).
	yamlData, err := wfyaml.MarshalWorkflow(wf)
	if err != nil {
		return
	}
	var raw map[string]interface{}
	if err := yaml.Unmarshal(yamlData, &raw); err != nil {
		return
	}

	inputs, workflowCtx := startInputs(wf), startWorkflowContext(wf)
	celCtx := &wfcel.WorkflowTemplateContext{Inputs: inputs, Workflow: workflowCtx}
	var found []*validation.Error
	resolved, err := resolveWorkflowTemplates(raw, inputs, workflowCtx, deferredKeys, func(path []string, tmpl string, err error) error {
		found = append(found, startFindings(append([]string{wf.GetName()}, path...), tmpl, err, celCtx)...)
		return nil
	})
	if err == nil && len(found) == 0 {
		// The resolved definition is parsed again, and a value can be one its
		// field does not take.
		if _, err := parseResolvedWorkflow(resolved); err != nil {
			result.AddWarning(validation.CategoryRuntime, []string{wf.GetName()}, "",
				fmt.Sprintf("with the inputs' defaults, a run would fail at its start: %v", err))
		}
	}
	slices.SortStableFunc(found, func(a, b *validation.Error) int {
		return strings.Compare(strings.Join(a.Path, "."), strings.Join(b.Path, "."))
	})
	for _, f := range found {
		result.Add(f)
	}
}

// startFindings says which expressions of the template at path fail, and why.
// Each is tried alone: err is only the first to fail, and one that fails on a
// value must not hide one that does not compile.
func startFindings(path []string, tmpl string, err error, ctx wfcel.CELEvalContext) []*validation.Error {
	var found []*validation.Error
	exprs, scanErr := wfcel.TemplateExpressions(tmpl, false)
	if scanErr == nil {
		for _, expr := range exprs {
			if _, secret := stepsecrets.PlainName(expr); secret {
				continue // resolved inside the step, never at the start
			}
			if _, err := wfcel.EvaluateValue(expr, ctx); err != nil {
				found = append(found, startFinding(path, expr, err))
			}
		}
	}
	if len(found) == 0 {
		found = append(found, &validation.Error{Severity: validation.SeverityError, Category: validation.CategoryCELSyntax, Path: path,
			Message: fmt.Sprintf("%s cannot be read when a run starts: %v", strings.TrimSpace(tmpl), err)})
	}
	return found
}

// startFinding is one expression that failed.
func startFinding(path []string, expr string, err error) *validation.Error {
	hole := "{{ " + strings.TrimSpace(expr) + " }}"
	var evalErr *wfcel.EvalError
	if !errors.As(err, &evalErr) || evalErr.Phase == wfcel.PhaseEval {
		return &validation.Error{Severity: validation.SeverityWarning, Category: validation.CategoryRuntime, Path: path,
			Message:    fmt.Sprintf("%s is evaluated when a run starts, and fails with the inputs' defaults: %v", hole, err),
			Suggestion: "a run given inputs the expression accepts is fine; otherwise give the input a default it accepts, or guard the expression"}
	}
	reason, category := err.Error(), validation.CategoryCELSemantic
	if len(evalErr.Issues) > 0 {
		reason = evalErr.Issues[0].Message
	}
	if evalErr.Phase == wfcel.PhaseSyntax {
		category = validation.CategoryCELSyntax
	}
	return &validation.Error{Severity: validation.SeverityError, Category: category, Path: path,
		Message: fmt.Sprintf("%s is evaluated when a run starts and does not compile there, so every run would fail: %s", hole, reason)}
}

// startInputs are the inputs of a run nobody gave any: the schema's defaults,
// and stand-ins for what the runtime injects into every run.
func startInputs(wf *reliantv1.Workflow) map[string]interface{} {
	return ApplyDefaultsForRuntime(map[string]interface{}{
		inputKeyProjectPath:  startStandIn,
		"chat_id":            startStandIn,
		"workflow_id":        startStandIn,
		"unique_activity_id": startStandIn,
	}, wf.GetInputs())
}

// startWorkflowContext is the `workflow` namespace of such a run.
func startWorkflowContext(wf *reliantv1.Workflow) *model.WorkflowContext {
	return &model.WorkflowContext{ID: startStandIn, Name: wf.GetName(), Path: startStandIn}
}

const startStandIn = "validation"
