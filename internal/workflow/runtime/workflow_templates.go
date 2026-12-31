// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	yaml "gopkg.in/yaml.v3"
)

// ResolveWorkflowTemplates takes a raw workflow map and resolves all {{...}} template
// expressions using the provided inputs. Returns a new map with resolved values.
//
// Template expressions are evaluated using CEL with inputs available at top level.
// Example: "{{inputs.max_turns}}" accesses the max_turns input.
//
// IMPORTANT: Only templates that can be resolved with inputs are resolved here.
// Templates referencing runtime context (nodes.*, output.*, iter.*) are left as-is
// because they must be evaluated at step execution time.
//
// Two rules decide what is left for runtime, and they are independent:
//
//  1. By scope, structural: inside a node, a template that mentions a
//     namespace this pass cannot provide (nodes, iter, output, outputs,
//     failure) is left as-is, whatever key it sits under. Nothing a node field
//     reads from the run can fail here, so a new node field needs no entry
//     in a list to be safe. This is what keeps `with: {commit_id:
//     "{{nodes.pr.data.head.sha}}"}` and `iter.item` in a loop body loadable.
//  2. By key, laziness: the runtimeEvaluatedNodeKeys below are left to node
//     execution even when they read only inputs, because a node that never
//     runs must not be able to fail the run (an action node's `with:` splits
//     `inputs.repo` — a refusal node must be able to reject a malformed repo
//     before anything evaluates it) and because some are evaluated against
//     inputs that can change mid-run.
//
// Deferred sections (preserved as templates for runtime evaluation):
//
//   - "outputs": Workflow-level outputs - resolved at completion via EvaluateWorkflowOutputs()
//     Uses: nodes.*, workflow.* (with execution context)
//
//   - "nodes[*].inputs": Node inputs - resolved at step execution time
//     Uses: nodes.*, inputs.*, workflow.* (with step context)
//
//   - "nodes[*].save_message": Save message configs - resolved after step completion
//     Uses: output.*, nodes.*, inputs.* (with step output context)
//
//   - "observe" and "nodes[*].observe": What a node records - evaluated after the node finishes
//     Uses: output.*, node.*, item, inputs.* (wfcel.ObserveContext)
//
//   - "nodes[*].loop.inline.outputs": Inline loop outputs - resolved at each loop iteration
//     Uses: nodes.* (scoped to inline loop body nodes)
//
// Why "outputs" appears in both skip maps:
//   - topLevelSkip: Skip workflow.outputs (e.g., outputs.final_result)
//   - runtimeEvaluatedNodeKeys: Skip ANY outputs inside nodes subtree (e.g., nodes[0].loop.inline.outputs)
//     This covers inline loop outputs which reference nodes.* from the loop body.
func ResolveWorkflowTemplates(raw map[string]interface{}, inputs map[string]interface{}, workflowCtx *model.WorkflowContext) (map[string]interface{}, error) {
	return resolveWorkflowTemplates(raw, inputs, workflowCtx, runtimeEvaluatedNodeKeys, nil)
}

// runtimeEvaluatedNodeKeys: Keys to skip when inside ANY node in the nodes array
// This applies to the entire subtree under each node element (including nested structures)
var runtimeEvaluatedNodeKeys = map[string]bool{
	"args":         true, // Node args reference nodes.*/inputs.*, evaluated at step execution
	"with":         true, // Action node params reference nodes.*/inputs.*, evaluated when the node runs
	"save_message": true, // Save message templates reference output.*, evaluated after step
	"observe":      true, // What a node records when it finishes; `node` and `item` exist only there and are in no scope list rule 1 reads
	"outputs":      true, // Outputs inside nodes (e.g., loop.inline.outputs) reference nodes.*, evaluated at runtime
	"thread":       true, // Node thread config (inject.content, etc.) references iter.*, evaluated at runtime
	"project":      true, // Project path may reference nodes.* for dynamic worktree paths
	"run":          true, // Legacy: Run commands can reference nodes.* for dynamic command construction
	"command":      true, // Run commands can reference inputs.*/nodes.* for dynamic command construction
	"ref":          true, // Dynamic workflow refs (e.g., nodes.classify.response.workflow), evaluated at runtime
	"items":        true, // Parallel loop items may resolve to arrays/maps or reference inputs.*, evaluated at runtime
	"key":          true, // Parallel loop keys can reference iter.*, evaluated per iteration at runtime
}

// templateFailure handles a template that did not resolve: tmpl at path. The
// error it returns ends the pass; nil leaves the template as written and goes on.
type templateFailure func(path []string, tmpl string, err error) error

// resolveWorkflowTemplates is ResolveWorkflowTemplates with a say in what a
// failed template does, and in which node keys it leaves for later (a run's:
// runtimeEvaluatedNodeKeys). A nil onFailure ends the pass at the first
// failure, as a run does.
func resolveWorkflowTemplates(raw map[string]interface{}, inputs map[string]interface{}, workflowCtx *model.WorkflowContext, runtimeEvaluatedKeys map[string]bool, onFailure templateFailure) (map[string]interface{}, error) {
	// Load-time scope: inputs and workflow metadata, nothing else exists yet.
	if workflowCtx == nil {
		workflowCtx = &model.WorkflowContext{}
	}
	context := &wfcel.WorkflowTemplateContext{Inputs: inputs, Workflow: workflowCtx}

	// topLevelSkip: Keys to skip at workflow root (only applies to direct children of workflow)
	topLevelSkip := map[string]bool{
		"outputs": true, // Workflow outputs reference nodes.*, evaluated at completion
	}
	// triggers[].inputs are templates over the launch event, evaluated when an
	// event fires the trigger (see wfyaml.IsRuntimeEvaluatedTopLevelKey).
	// on_failure's nodes read the failure and the node outputs of a run that
	// is already over, and finally's how it ended. concurrency.key is rendered
	// by the trigger layer per firing, over `trigger` alone, and so are
	// check.repository and check.head_sha; check.output reads the ended run.
	// Attention keys are evaluated once by the root launch runtime, never this
	// generic resolver; placement.priority by the placement layer; carry when
	// the run ends, over what it did and `previous`; observe (the nodes'
	// defaults) when each node finishes.
	for _, key := range []string{"triggers", "on_failure", "finally", "concurrency", "check", "attention", "placement", "carry", "observe"} {
		if wfyaml.IsRuntimeEvaluatedTopLevelKey(key) {
			topLevelSkip[key] = true
		}
	}

	resolved, err := resolveWorkflowTemplatesRecursive(raw, context, topLevelSkip, runtimeEvaluatedKeys, false, nil, onFailure)
	if err != nil {
		return nil, err
	}

	return resolved.(map[string]interface{}), nil
}

// resolveWorkflowTemplatesRecursive walks a value and resolves template expressions,
// with awareness of workflow structure to skip runtime-evaluated sections.
//
// The skip logic works as follows:
// 1. topLevelSkip applies ONLY to direct children of the workflow root
// 2. runtimeEvaluatedKeys applies to ANY key once we're inside the nodes array
// 3. insideNodeSubtree=true is inherited through the ENTIRE subtree under a node
//
// Example path: workflow → nodes → [0] → loop → inline → outputs
//   - At "outputs" under workflow root: topLevelSkip applies → skip
//   - At "outputs" under nodes[0].loop.inline: insideNodeSubtree=true → skip via runtimeEvaluatedKeys
//
// Parameters:
// - value: the value to process
// - context: CEL evaluation context (inputs.*, workflow.*)
// - topLevelSkip: keys to skip at workflow root only
// - runtimeEvaluatedKeys: keys to skip anywhere inside a node's subtree
// - insideNodeSubtree: true when inside ANY node element from the nodes array (inherited by all descendants)
// - path: where value is in the workflow, for onFailure
// - onFailure: what to do with a template that does not resolve (nil: return its error)
func resolveWorkflowTemplatesRecursive(
	value interface{},
	context wfcel.CELEvalContext,
	topLevelSkip map[string]bool,
	runtimeEvaluatedKeys map[string]bool,
	insideNodeSubtree bool,
	path []string,
	onFailure templateFailure,
) (interface{}, error) {
	switch v := value.(type) {
	case map[string]interface{}:
		result := make(map[string]interface{})
		for key, val := range v {
			// Rule 1: Skip top-level keys (only at workflow root, not inherited)
			if topLevelSkip != nil && topLevelSkip[key] {
				result[key] = val
				continue
			}

			// Rule 2: Skip runtime-evaluated keys when inside any node's subtree
			// This flag is inherited through ALL nested structures (loop.inline.outputs, etc.)
			if insideNodeSubtree && runtimeEvaluatedKeys != nil && runtimeEvaluatedKeys[key] {
				result[key] = val
				continue
			}
			// A loop's budget is evaluated when the loop starts (budgetCap),
			// which tells a cap whose template gives null from one left blank.
			if insideNodeSubtree && key == model.BudgetKey && v["type"] == model.NodeTypeLoop {
				result[key] = val
				continue
			}

			// Detect if we're entering the nodes array
			// Clear topLevelSkip for children (no longer at workflow root)
			childTopLevelSkip := topLevelSkip
			if key == "nodes" {
				childTopLevelSkip = nil
			}

			resolved, err := resolveWorkflowTemplatesRecursive(val, context, childTopLevelSkip, runtimeEvaluatedKeys, insideNodeSubtree, append(path, key), onFailure)
			if err != nil {
				return nil, fmt.Errorf("key '%s': %w", key, err)
			}
			result[key] = resolved
		}
		return result, nil

	case []interface{}:
		result := make([]interface{}, len(v))
		for i, val := range v {
			// Inherit insideNodeSubtree from parent, or set it if entering a node element
			// Once inside a node subtree, ALL descendants remain inside
			childInsideNodeSubtree := insideNodeSubtree
			if !childInsideNodeSubtree && runtimeEvaluatedKeys != nil && isMapValue(val) {
				// Entering a new node element (only matters at nodes array level)
				childInsideNodeSubtree = true
			}

			resolved, err := resolveWorkflowTemplatesRecursive(val, context, nil, runtimeEvaluatedKeys, childInsideNodeSubtree, append(path, listElementLabel(i, val)), onFailure)
			if err != nil {
				return nil, fmt.Errorf("index %d: %w", i, err)
			}
			result[i] = resolved
		}
		return result, nil

	case string:
		resolved, err := resolveWorkflowString(v, context, insideNodeSubtree)
		if err != nil && onFailure != nil {
			return v, onFailure(path, v, err)
		}
		return resolved, err

	default:
		// Non-string primitives (int, float, bool, nil) pass through unchanged
		return value, nil
	}
}

// resolveWorkflowString resolves one string of the definition, or returns it as
// written when it can only be read while a node runs.
func resolveWorkflowString(s string, context wfcel.CELEvalContext, insideNodeSubtree bool) (interface{}, error) {
	if insideNodeSubtree {
		deferred, err := referencesRuntimeScope(s, context)
		if err != nil {
			return nil, err
		}
		if deferred {
			return s, nil
		}
	}
	// A declared secret is resolved inside the step's activity, never here:
	// the hole becomes a marker and everything an expression produces is
	// data that cannot become one.
	return stepsecrets.Render(s, func(t string) (interface{}, error) { return resolveTemplateString(t, context) })
}

// listElementLabel names a list's element in a path as validation does: its
// index, with its id when it has one (a node).
func listElementLabel(i int, val interface{}) string {
	if m, ok := val.(map[string]interface{}); ok {
		if id, ok := m["id"].(string); ok && id != "" {
			return fmt.Sprintf("[%d](%s)", i, id)
		}
	}
	return fmt.Sprintf("[%d]", i)
}

// referencesRuntimeScope reports whether the template s mentions a CEL
// namespace that exists only while a node runs, i.e. one the pre-run context
// does not provide. Such a template cannot be evaluated yet.
func referencesRuntimeScope(s string, context wfcel.CELEvalContext) (bool, error) {
	if !wfcel.ContainsTemplate(s) {
		return false, nil
	}
	available := make(map[wfcel.CELNamespace]bool)
	for _, ns := range context.Namespaces() {
		available[ns] = true
	}
	var runtimeOnly []wfcel.CELNamespace
	for _, ns := range wfcel.AllNamespaces() {
		if !available[ns] {
			runtimeOnly = append(runtimeOnly, ns)
		}
	}
	return wfcel.TemplateReferencesAny(s, runtimeOnly)
}

// isMapValue returns true if the value is a map
func isMapValue(v interface{}) bool {
	_, ok := v.(map[string]interface{})
	return ok
}

// resolveTemplateString resolves {{...}} expressions in a string using CEL.
// If the entire string is a single template (e.g., "{{workflow.inputs.max_turns}}"),
// returns the actual typed value (int, bool, etc).
// If the string contains mixed content, returns string with interpolated values.
// Supports full CEL expressions: arithmetic, conditionals, function calls.
func resolveTemplateString(s string, context wfcel.CELEvalContext) (interface{}, error) {
	// No template: returned as-is. Pure expression: native type. Mixed
	// content: interpolated to a string.
	return wfcel.EvaluateTemplate(s, context)
}

// parseResolvedWorkflow parses a raw workflow map (with templates already resolved)
// into a proto V2Workflow.
func parseResolvedWorkflow(resolved map[string]interface{}) (*reliantv1.Workflow, error) {
	// Marshal the resolved map to YAML, then parse via wfyaml.
	yamlData, err := yaml.Marshal(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resolved workflow to YAML: %w", err)
	}
	wf, err := wfyaml.ParseWorkflow(yamlData)
	if err != nil {
		return nil, err
	}
	return LowerForExecution(wf)
}

// ResolveAndParseWorkflow resolves all templates in raw workflow YAML using
// the provided inputs, then parses to a proto V2Workflow.
//
// Use this at runtime when inputs are available.
func ResolveAndParseWorkflow(yamlData []byte, inputs map[string]interface{}, workflowCtx *model.WorkflowContext) (*reliantv1.Workflow, error) {
	// Parse to raw map
	var raw map[string]interface{}
	if err := yaml.Unmarshal(yamlData, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse workflow YAML: %w", err)
	}
	// A definition recorded before requires.cli_login and llm_gateway were
	// removed still parses on replay (removed_definition_keys.go).
	dropRemovedDefinitionKeys(raw)

	// Resolve all templates
	resolved, err := ResolveWorkflowTemplates(raw, inputs, workflowCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve workflow templates: %w", err)
	}

	// Parse to proto
	return parseResolvedWorkflow(resolved)
}
