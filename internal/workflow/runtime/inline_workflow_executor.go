// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/preset"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// InlineWorkflowExecutor manages inline sub-workflow execution within the parent workflow.
// Instead of spawning a Temporal child workflow, it:
// - Loads the sub-workflow definition
// - Executes sub-workflow nodes inline
// - Shares the parent's Temporal workflow context
// - Returns the sub-workflow's outputs
//
// This is similar to InlineLoopExecutor but for single-execution workflow: nodes.
type InlineWorkflowExecutor struct {
	ctx            workflow.Context
	workflowID     string
	chatID         string
	workflowName   string
	workflowInputs map[string]interface{}
	nodeOutputs    map[string]interface{}
	childTracker   *ChildWorkflowTracker
	logger         log.Logger

	// Inline workflow-specific state
	nodeID               string                    // The workflow: node ID being executed
	node                 *reliantv1.Node           // The workflow: node being executed (original, pre-evaluation)
	evalResult           *reliantv1.Node           // The workflow: node after CEL evaluation (resolved CelStrings)
	subWorkflowName      string                    // Name/identity of the sub-workflow to execute
	subWorkflowInputs    map[string]interface{}    // Evaluated inputs for the sub-workflow
	subWorkflow          *reliantv1.Workflow       // Loaded sub-workflow definition
	subWorkflowSemantics *RuntimeSemantics         // Core semantics for nested workflow/loop nodes in subWorkflow
	invocationContract   *core.SubWorkflowContract // Core contract for this node invocation
	loopNodeID           string                    // Parent loop node ID (if executing within a loop)
	loopIteration        int                       // Parent loop iteration (if executing within a loop)

	// heartbeatRestarts bounds how many fresh retry ladders each step may be
	// granted after losing one to heartbeat RPC failures. See
	// heartbeat_ladder.go.
	heartbeatRestarts ladderRestarts

	// nodePathPrefix is the fully-qualified dotted path of the scope CONTAINING
	// this workflow: node, empty at the top level. This node's own path is that
	// prefix plus nodeID, and the sub-workflow's nodes hang off that.
	//
	// It is separate from loopNodeID because loopNodeID is loop-scoped identity
	// (a persisted column) that deliberately holds a single id: composing this
	// into it would change what the DB rows mean. See
	// types.RuntimeContext.NodePath.
	nodePathPrefix string

	// threadTracker tracks threads for runtime thread mapping
	threadTracker *ThreadTracker

	// execContext is the unified execution context (thread, message, loop, parent).
	// Required: This is the source of truth for execution state.
	execContext *ExecutionContext

	// projectPath for loading presets in spawned workflows
	projectPath string

	// pauseCtrl bundles pause-checking and cancellable-context callbacks.
	pauseCtrl *PauseController

	// makeThreadPauseCtrl creates per-thread PauseControllers for pause-aware execution.
	// Propagated from the root workflow to support nested spawn tool calls.
	makeThreadPauseCtrl func(string) *PauseController
	// threadInterrupt observes interrupts for this inline workflow's thread.
	threadInterrupt *ThreadInterrupt
	// makeThreadInterrupt creates per-thread interrupt handles for spawned/nested threads.
	makeThreadInterrupt func(string) *ThreadInterrupt

	// seedNodeOutputs pre-populates the body's `nodes`. Only an on_failure
	// handler sets it: it reads the outputs of the run it is handling.
	seedNodeOutputs map[string]interface{}

	// childFailure is armed for a ref'd child that declares on_failure
	// (child_on_failure.go); nil otherwise.
	childFailure *childFailureScope
	// outcome and outcomeNode are the last completed terminal declaration in
	// the body's evaluated graph, and its node (child_outcome.go).
	outcome, outcomeNode string
	// bodyInputs and bodyNodeOutputs are the child's own inputs and node
	// outputs as its graph ran, which its on_failure handler reads.
	bodyInputs      map[string]interface{}
	bodyNodeOutputs map[string]interface{}
}

// threadForError is the thread this inline workflow's failures belong to, or ""
// when there is no execution context to read one from.
//
// "" is a real answer, not a placeholder: an error carrying no thread is
// chat-scoped and renders in every thread, so the caller must be able to tell
// "unknown" apart from a known thread and must not substitute the chat id.
func (e *InlineWorkflowExecutor) threadForError() string {
	if e.execContext == nil {
		return ""
	}
	return e.execContext.Thread
}

// NewInlineWorkflowExecutor creates a new executor for inline workflow execution.
func NewInlineWorkflowExecutor(
	ctx workflow.Context,
	workflowID string,
	chatID string,
	workflowName string,
	workflowInputs map[string]interface{},
	nodeOutputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	node *reliantv1.Node,
	evalResult *reliantv1.Node,
	loopNodeID string,
	loopIteration int,
) (*InlineWorkflowExecutor, error) {
	subWorkflowName := model.NodeRef(evalResult)
	if subWorkflowName == "" {
		if wfArgs := model.GetSubWorkflowArgs(node); wfArgs != nil && wfArgs.GetInline() != nil {
			// Inline nodes inherit parent workflow identity by contract.
			subWorkflowName = workflowName
		} else {
			return nil, fmt.Errorf("workflow node %s has empty workflow ref", node.GetId())
		}
	}

	// Build sub-workflow inputs from resolved args + sub-workflow args
	subInputs := model.NodeMergedSubWorkflowInputs(evalResult)

	return &InlineWorkflowExecutor{
		ctx:               ctx,
		workflowID:        workflowID,
		chatID:            chatID,
		workflowName:      workflowName,
		workflowInputs:    workflowInputs,
		nodeOutputs:       nodeOutputs,
		childTracker:      childTracker,
		logger:            workflow.GetLogger(ctx),
		nodeID:            node.GetId(),
		node:              node,
		evalResult:        evalResult,
		subWorkflowName:   subWorkflowName,
		subWorkflowInputs: subInputs,
		loopNodeID:        loopNodeID,
		loopIteration:     loopIteration,
	}, nil
}

// WithThreadTracker sets the thread tracker for recording thread resolutions.
func (e *InlineWorkflowExecutor) WithThreadTracker(tracker *ThreadTracker) *InlineWorkflowExecutor {
	e.threadTracker = tracker
	return e
}

// WithSeedNodeOutputs starts the body's `nodes` from these outputs (a copy of
// a failed run's), which the body can read and never changes.
func (e *InlineWorkflowExecutor) WithSeedNodeOutputs(outputs map[string]interface{}) *InlineWorkflowExecutor {
	e.seedNodeOutputs = outputs
	return e
}

// WithNodePathPrefix sets the dotted graph path of the scope containing this
// workflow: node. Unset at the top level, where this node's path is just its id.
func (e *InlineWorkflowExecutor) WithNodePathPrefix(prefix string) *InlineWorkflowExecutor {
	e.nodePathPrefix = prefix
	return e
}

// nodePath is this workflow: node's own fully-qualified path, and the prefix
// its sub-workflow's nodes compose against.
// toleratedScope is where this sub-workflow's node nodeID sits, scoped as its
// steps' attempts are (the StepExecutor built for them), for the failed
// attempt a tolerated failure records (tolerate_failure.go).
func (e *InlineWorkflowExecutor) toleratedScope(nodeID string) toleratedScope {
	loopNodeID := e.loopNodeID
	if loopNodeID == "" {
		loopNodeID = e.nodeID
	}
	return toleratedScope{
		WorkflowID:    e.workflowID,
		StepID:        nodeID,
		NodePath:      joinNodePath(e.nodePath(), nodeID),
		LoopNodeID:    loopNodeID,
		LoopIteration: e.loopIteration,
	}
}

func (e *InlineWorkflowExecutor) nodePath() string {
	return joinNodePath(e.nodePathPrefix, e.nodeID)
}

// daemonScope is the CEL scope the node's own `daemon:` expression resolves
// in: the scope the node sits in, as its other fields see it.
func (e *InlineWorkflowExecutor) daemonScope() *wfcel.NodeResolutionContext {
	iterMap, _ := e.workflowInputs["iter"].(map[string]interface{})
	return &wfcel.NodeResolutionContext{
		Inputs:   e.workflowInputs,
		Nodes:    e.nodeOutputs,
		Workflow: workflowContextToTyped(buildWorkflowContext(e.workflowID, e.workflowName, e.chatID, e.workflowInputs, e.execContext)),
		Iter:     iterContextFromMap(iterMap),
	}
}

// WithExecContext sets the unified execution context.
// Required: This is the source of truth for execution state.
func (e *InlineWorkflowExecutor) WithExecContext(ctx *ExecutionContext) *InlineWorkflowExecutor {
	e.execContext = e.childTracker.ambientMemoryContext(ctx, e.evalResult)
	return e
}

// WithProjectPath sets the project path for loading presets in spawned workflows.
func (e *InlineWorkflowExecutor) WithProjectPath(projectPath string) *InlineWorkflowExecutor {
	e.projectPath = projectPath
	return e
}

// WithPauseController sets the PauseController for pause-aware execution.
func (e *InlineWorkflowExecutor) WithPauseController(pc *PauseController) *InlineWorkflowExecutor {
	e.pauseCtrl = pc
	return e
}

// WithMakeThreadPauseCtrl sets the per-thread PauseController factory for spawn support.
func (e *InlineWorkflowExecutor) WithMakeThreadPauseCtrl(fn func(string) *PauseController) *InlineWorkflowExecutor {
	e.makeThreadPauseCtrl = fn
	return e
}

// WithThreadInterrupts sets the interrupt handle for this inline workflow's thread.
func (e *InlineWorkflowExecutor) WithThreadInterrupts(interrupt *ThreadInterrupt) *InlineWorkflowExecutor {
	e.threadInterrupt = interrupt
	return e
}

// WithMakeThreadInterrupt sets the per-thread interrupt handle factory for spawn support.
func (e *InlineWorkflowExecutor) WithMakeThreadInterrupt(fn func(string) *ThreadInterrupt) *InlineWorkflowExecutor {
	e.makeThreadInterrupt = fn
	return e
}

// WithInvocationContract sets the core semantic contract for this sub-workflow invocation.
func (e *InlineWorkflowExecutor) WithInvocationContract(contract core.SubWorkflowContract) *InlineWorkflowExecutor {
	e.invocationContract = &contract
	// Only override the sub-workflow name when the contract identity is a resolved
	// literal (not a template like "{{inputs.some_ref}}"). Template refs are
	// resolved at runtime by EvaluateNodeConfig and stored in subWorkflowName before
	// this method is called; overwriting with the unresolved template would cause
	// ActivityLoadWorkflow to fail with "workflow not found".
	if contract.WorkflowIdentity != "" && !strings.Contains(contract.WorkflowIdentity, "{{") {
		e.subWorkflowName = contract.WorkflowIdentity
	}
	return e
}

// WithWorkflowContext overrides the workflow context.
// This is required when running inside workflow.Go() goroutines to avoid
// "trying to block on coroutine which is already blocked" errors.
// Each goroutine must use its own context for blocking operations.
func (e *InlineWorkflowExecutor) WithWorkflowContext(ctx workflow.Context) *InlineWorkflowExecutor {
	e.ctx = ctx
	e.logger = workflow.GetLogger(ctx)
	return e
}

// GetThread returns the current thread from execContext.
func (e *InlineWorkflowExecutor) GetThread() string {
	if e.execContext != nil {
		return e.execContext.Thread
	}
	return ""
}

// loadAndMergePresets loads presets specified on the node and merges their params into subInputs.
// Presets are merged as a base layer - explicit args will override these values later.
//
// Preset names may contain CEL {{...}} template expressions which are evaluated
// against the current workflow inputs + node outputs before loading.
//
// The presets map can target:
// - "default": params are applied directly to top-level inputs
// - "GroupName": params are applied as "GroupName.param" keys
func (e *InlineWorkflowExecutor) loadAndMergePresets(subInputs map[string]interface{}) error {
	wfArgs := model.GetSubWorkflowArgs(e.node)
	presets := wfArgs.GetPresets()
	// Check for work BEFORE demanding the input that work would need. A node
	// with no presets needs no project path, and failing it here made the
	// project path a precondition of sub-workflow execution generally rather
	// than of preset loading specifically.
	if len(presets) == 0 {
		return nil
	}

	// A run with no project path loads its presets like any other:
	// LoadPresetParams never reads the path (presetsNeedNoPathChangeID). Only a
	// history recorded before that gate replays the old refusal — terminal,
	// because the spawn retry loop is unbounded.
	if presetsRefuseUnsetPath(e.ctx, e.projectPath) {
		return &TerminalError{Message: "project path not set, cannot load presets"}
	}

	e.logger.Debug("[InlineWorkflow] Loading presets for sub-workflow",
		"nodeID", e.nodeID,
		"presets", presets,
	)

	// Preset names belong to the scope the workflow node lives in: its nodes,
	// inputs, workflow, and the enclosing loop's iter when inside one.
	evalCtx := &wfcel.EdgeEvalContext{
		Nodes:    e.nodeOutputs,
		Inputs:   e.workflowInputs,
		Workflow: workflowContextToTyped(buildWorkflowContext(e.workflowID, e.workflowName, e.chatID, e.workflowInputs, e.execContext)),
		Iter:     e.enclosingIter(),
	}
	// The presets the child runs as name its agent on its spans
	// (run_telemetry.go). Recorded as they load, so the names are the
	// resolved ones, in applyPresets' sorted group order.
	var loaded []string
	load := func(name string) (map[string]interface{}, error) {
		params, err := e.loadPresetParams(name)
		if err == nil {
			loaded = append(loaded, name)
		}
		return params, err
	}
	if err := applyPresets(presets, subInputs, evalCtx, load, e.logger, e.nodeID); err != nil {
		return err
	}
	if e.execContext != nil {
		e.execContext.Telemetry = withPreset(e.execContext.Telemetry, strings.Join(loaded, ","))
	}
	return nil
}

// presetLoaderFunc loads a preset's params by name. Extracted for testability.
type presetLoaderFunc func(presetName string) (map[string]interface{}, error)

// applyPresets resolves CEL templates in preset names, loads each preset via the
// given loader, and merges the resulting params into subInputs. This is a pure
// helper (no Temporal dependency) so it can be unit-tested with a fake loader.
func applyPresets(
	presets map[string]string,
	subInputs map[string]interface{},
	evalCtx *wfcel.EdgeEvalContext,
	loader presetLoaderFunc,
	logger log.Logger,
	nodeID string,
) error {
	// Sort preset group names for deterministic activity scheduling order.
	// Map iteration order is non-deterministic, which would cause different
	// activity scheduling order on replay, triggering non-determinism errors.
	groupNames := make([]string, 0, len(presets))
	for groupName := range presets {
		groupNames = append(groupNames, groupName)
	}
	sort.Strings(groupNames)

	for _, groupName := range groupNames {
		rawPresetName := presets[groupName]
		if rawPresetName == "" {
			continue
		}

		resolvedPresetName, err := ResolvePresetName(rawPresetName, evalCtx)
		if err != nil {
			return fmt.Errorf("resolve preset template %q for group %q: %w", rawPresetName, groupName, err)
		}

		if resolvedPresetName != rawPresetName {
			logger.Debug("[InlineWorkflow] Resolved preset template",
				"nodeID", nodeID,
				"group", groupName,
				"template", rawPresetName,
				"resolved", resolvedPresetName,
			)
		}

		if resolvedPresetName == "" {
			logger.Debug("[InlineWorkflow] Skipping empty preset name after template evaluation",
				"nodeID", nodeID,
				"group", groupName,
				"template", rawPresetName,
			)
			continue
		}

		// A preset that fails to load must fail the spawn. Skipping it ran the
		// agent under the workflow's defaults while reporting success — the
		// caller asked for a specific preset and silently got a different
		// model, tool set and prompt.
		params, err := loader(resolvedPresetName)
		if err != nil {
			return fmt.Errorf("load preset %q for group %q: %w", resolvedPresetName, groupName, err)
		}

		mergePresetParams(subInputs, groupName, params)

		logger.Debug("[InlineWorkflow] Applied preset params",
			"nodeID", nodeID,
			"preset", resolvedPresetName,
			"group", groupName,
			"paramCount", len(params),
		)
	}

	return nil
}

// mergePresetParams merges a single preset's params into subInputs under the
// given group. The default group is flattened onto the top-level; named groups
// are nested under subInputs[groupName].
func mergePresetParams(subInputs map[string]interface{}, groupName string, params map[string]interface{}) {
	// A preset's `providers:` and `memory:` policies are facts about the run,
	// so they land at the top level whichever group the preset targets.
	for paramName, paramValue := range params {
		if preset.IsRunInput(paramName) {
			subInputs[paramName] = paramValue
		}
	}
	if groupName == DefaultPresetGroup {
		for paramName, paramValue := range params {
			subInputs[paramName] = paramValue
		}
		return
	}
	groupMap, _ := subInputs[groupName].(map[string]interface{})
	if groupMap == nil {
		groupMap = make(map[string]interface{})
		subInputs[groupName] = groupMap
	}
	for paramName, paramValue := range params {
		if preset.IsRunInput(paramName) {
			continue
		}
		groupMap[paramName] = paramValue
	}
}

// loadPresetParams loads a preset by name and returns its params.
// Uses the V2_LoadPresetParams activity to avoid import cycles.
func (e *InlineWorkflowExecutor) loadPresetParams(presetName string) (map[string]interface{}, error) {
	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	}

	var params map[string]interface{}
	// chat_id scopes a project preset to the run's project and machine,
	// the catalog the run was admitted against (LoadPresetParamsActivity).
	err := executeBookkeeping(e.ctx, activityOpts, "LoadPresetParams", types.LoadPresetParamsInput{
		ProjectPath: e.projectPath,
		ChatID:      e.chatID,
		PresetName:  presetName,
		CatalogPin:  catalogPinFrom(e.ctx),
	}).Get(e.ctx, &params)

	if err != nil {
		return nil, err
	}

	return params, nil
}

func (e *InlineWorkflowExecutor) inputPolicy() core.InputPolicy {
	if e.invocationContract == nil {
		return core.InputPolicyRefPresetsArgsDefaults
	}
	return e.invocationContract.InputPolicy
}

func (e *InlineWorkflowExecutor) loadStrategy() core.LoadStrategy {
	if e.invocationContract == nil {
		return core.LoadStrategyLoadByWorkflowRef
	}
	return e.invocationContract.LoadStrategy
}

func (e *InlineWorkflowExecutor) compileSubWorkflowSemantics() error {
	if e.subWorkflow == nil {
		return fmt.Errorf("sub-workflow not loaded for node %s", e.nodeID)
	}
	semantics, err := CompileRuntimeSemantics(e.subWorkflow, e.subWorkflowName)
	if err != nil {
		return err
	}
	e.subWorkflowSemantics = semantics
	return nil
}

// buildSubWorkflowInputs assembles the input map for a sub-workflow. The result
// depends on the node's InputPolicy, which determines whether the sub-workflow
// is inlined or ref-based.
//
// InputPolicyInlineInheritParentInputs (inline nodes):
//
//	Returns the parent's workflowInputs map *by reference*. Because the pointer
//	is shared, any global signal update (e.g. user changes a param in the
//	toolbar) mutates the parent map and is visible to every inline child
//	immediately—no extra propagation path is needed. This is the correct
//	semantic: an inline sub-workflow IS the parent, just scoped to a subset of
//	nodes. Example: the `planning` node inside a one-ring workflow.
//
//	A body that receives args (InlineBodyArgs) gets a map of its own instead:
//	the parent's inputs under the args (InlineBodyInputs). It follows the
//	parent's later updates (followParentInputs).
//
// InputPolicyRefPresetsArgsDefaults (ref-based nodes):
//
//	Builds a *new* map by layering presets → resolved args → schema defaults.
//	Args containing template expressions like `model: "{{inputs.model}}"` are
//	resolved once at node-start time. This map is then registered with the
//	ChildWorkflowTracker (see RegisterThreadInputs) so that the signal handler
//	in setupInputUpdateHandler can propagate global updates into it. Users can
//	also send thread-scoped param updates via the UI for per-thread overrides.
//	Example: a `plan` node that refs `builtin://agent`.
//
// Staleness gotcha for ref-based sub-workflows:
//
//	If a ref-based node resolves its args BEFORE a global signal arrives, those
//	resolved values are stale. The global-to-thread propagation in
//	setupInputUpdateHandler fixes this for values that are re-read at evaluation
//	time (e.g. conditions in loops), because it writes directly into the
//	registered thread input map. However, args that were already expanded into
//	concrete values during construction (e.g. a system_prompt template resolved
//	at node start) are NOT retroactively updated. For those, callers should use
//	thread-scoped param updates via the __thread signal key.
func (e *InlineWorkflowExecutor) buildSubWorkflowInputs() map[string]interface{} {
	inputs, _, err := e.buildSubWorkflowInputsWithOwnership()
	if err != nil {
		// Only reachable from tests, which construct executors without
		// presets. The real execution path calls
		// buildSubWorkflowInputsWithOwnership and propagates this error.
		panic(err)
	}
	return inputs
}

// buildSubWorkflowInputsWithOwnership builds the sub-workflow inputs and also
// reports which of those keys this thread set EXPLICITLY for itself — its preset
// params and its node args. Those keys are authoritative for the thread and are
// protected from global param updates (see ChildWorkflowTracker.threadOwnedKeys).
//
// Passthrough keys are deliberately NOT owned: passthrough exists precisely to
// track the parent's value, so a later global update should keep reaching them.
func (e *InlineWorkflowExecutor) buildSubWorkflowInputsWithOwnership() (map[string]interface{}, map[string]bool, error) {
	if e.inputPolicy() == core.InputPolicyInlineInheritParentInputs {
		declared := e.subWorkflow.GetInputs()
		if len(InlineBodyArgs(e.workflowInputs, e.subWorkflowInputs, declared)) > 0 && inlineBodyReceivesArgs(e.ctx) {
			inputs, ownedKeys := InlineBodyInputs(e.workflowInputs, e.subWorkflowInputs, declared)
			raw := InlineBodyArgs(e.workflowInputs, model.GetSubWorkflowArgs(e.node).GetArgs(), declared)
			setInlineWrittenInputs(e.workflowInputs, inputs, raw, declared, ownedKeys)
			return inputs, ownedKeys, nil
		}
		// Share the parent's map directly — NOT a copy.
		// See doc comment above for the full rationale.
		return e.workflowInputs, nil, nil
	}

	args := model.GetSubWorkflowArgs(e.node)
	if err := refuseUnknownCaps(e.ctx, e.nodeID, model.CelStringRaw(args.GetRef()), args.GetArgs(), e.subWorkflow); err != nil {
		return nil, nil, err
	}

	subInputs := make(map[string]interface{})
	ownedKeys := make(map[string]bool)

	if wfArgs := model.GetSubWorkflowArgs(e.node); wfArgs != nil && len(wfArgs.GetPresets()) > 0 {
		// No fallback: a preset that names a model but fails to load would
		// otherwise run the agent on the workflow's default model while
		// reporting success, which is exactly the class of silent
		// substitution this path is meant to prevent.
		if err := e.loadAndMergePresets(subInputs); err != nil {
			return nil, nil, fmt.Errorf("load presets for node %s: %w", e.nodeID, err)
		}
		for key := range subInputs {
			ownedKeys[key] = true
		}
	}

	// Passthrough: forward specified parent inputs to the child workflow.
	// Applied after presets so passthrough values override preset defaults,
	// but before explicit args so args always win.
	if passthrough := model.NodePassthrough(e.evalResult); len(passthrough) > 0 {
		for _, name := range passthrough {
			if val, ok := e.workflowInputs[name]; ok {
				subInputs[name] = val
				delete(ownedKeys, name)
			}
		}
	}

	// What the presets set and nothing has replaced, before the node's args.
	fromPresets := maps.Clone(ownedKeys)

	rememberPresetModel(subInputs)
	overlayNodeArgs(subInputs, ownedKeys, e.subWorkflowInputs)

	if len(e.subWorkflow.GetInputs()) > 0 {
		subInputs = ApplyDefaultsForRuntime(subInputs, e.subWorkflow.GetInputs())
	}

	// Last, so nothing above can undo it: an unattended run stays unattended in
	// every child. See unattended.go for why this is enforced here instead of
	// being left to each YAML's passthrough list.
	propagateUnattended(e.workflowInputs, subInputs)
	propagateActingIdentity(e.workflowInputs, subInputs)
	propagateTrigger(e.workflowInputs, subInputs)
	propagateFailure(e.workflowInputs, subInputs)
	propagateProviderPreference(e.workflowInputs, subInputs)
	propagateMemoryPolicy(e.workflowInputs, subInputs, e.subWorkflow.GetMemory())
	setChildWrittenInputs(e.workflowInputs, subInputs, childInputSources{
		ref:         model.CelStringRaw(model.GetSubWorkflowArgs(e.node).GetRef()),
		args:        model.GetSubWorkflowArgs(e.node).GetArgs(),
		passthrough: model.NodePassthrough(e.evalResult),
		fromPresets: fromPresets,
		declared:    e.subWorkflow.GetInputs(),
	})

	return subInputs, ownedKeys, nil
}

// overlayNodeArgs lays a node's args over the inputs its presets produced, and
// marks them owned by the thread.
//
// The provider policy is the one input that merges instead of replacing: a
// spawn call's `providers` beats its preset's field by field, so
// `providers: {prefer: [...]}` on a spawn does not erase the preset's on_limit.
func overlayNodeArgs(subInputs map[string]interface{}, ownedKeys map[string]bool, args map[string]interface{}) {
	presetPolicy := readProviderPolicy(subInputs)
	for key, value := range args {
		subInputs[key] = value
		ownedKeys[key] = true
	}
	if _, argsSetPolicy := args[InputKeyProviderPolicy]; argsSetPolicy {
		if merged := mergeProviderPolicy(presetPolicy, readProviderPolicy(args)); !merged.IsZero() {
			subInputs[InputKeyProviderPolicy] = merged.Value()
		}
	}
}

// Execute runs the sub-workflow inline and returns its outputs.
// This is the main entry point - it handles the full sub-workflow lifecycle:
// 1. Emit thread_created event for threads owned by this node
// 2. Load sub-workflow definition
// 3. Auto-save trigger message if present in execContext
// 4. Execute sub-workflow nodes
// 5. Evaluate and return sub-workflow outputs
func (e *InlineWorkflowExecutor) Execute() (map[string]interface{}, error) {
	e.logger.Debug("[InlineWorkflow] Starting inline workflow execution",
		"nodeID", e.nodeID,
		"subWorkflow", e.subWorkflowName,
		"hasExecContext", e.execContext != nil,
	)

	// A `daemon: {pool:}` on the node places its whole sub-workflow on one
	// member (run_placement.go): the node runs no step of its own, so
	// StepExecutor.Start never sees it.
	placed, err := placeStructuralDaemon(e.ctx, e.chatID, e.workflowID, e.nodePath(), e.node, e.daemonScope, e.execContext)
	if err != nil {
		return nil, err
	}
	// A node that sets preflight checks the machine its body runs on first,
	// and moves off one that fails (node_preflight.go).
	placed, err = preflightStructural(e.ctx, e.chatID, e.workflowID, e.nodePath(), e.node, resolveNodeDaemonSelector(e.node, e.daemonScope), placed)
	if err != nil {
		return nil, err
	}
	e.execContext = placed

	// Emit thread_created for all threads this node owns
	if e.execContext != nil {
		e.emitThreadCreated()
	}

	// Load sub-workflow definition
	if err := e.loadSubWorkflow(); err != nil {
		return nil, fmt.Errorf("failed to load sub-workflow %s: %w", e.subWorkflowName, err)
	}

	// A review node (lowered to this workflow node, review_node.go) runs in
	// the reviewer session its caller derived (workflowNodeContext), before
	// this executor or the session's thread existed: every model call in it
	// is held to the reviewer's tools, at any depth. One that arrives without
	// that session fails closed rather than running a reviewer unclamped, or
	// in a thread an earlier round wrote.
	review := model.IsLoweredReviewNode(e.node)
	if review && (e.execContext == nil || !e.execContext.Reviewer) {
		return nil, fmt.Errorf("review node %s: reached without a reviewer session", e.nodeID)
	}

	// Execute sub-workflow. A ref'd child with its own on_failure runs it
	// when it fails, before the failure reaches the parent.
	failureScope := e.beginChildFailureScope()
	outputs, err := e.executeSubWorkflow()
	e.finishChildFailureScope(failureScope, err)
	// A body that ended on a declared failure is recorded, or fails the
	// node when it propagates its outcome (child_outcome.go).
	if err == nil {
		err = e.settleDeclaredOutcome()
	}
	if err != nil {
		return nil, fmt.Errorf("sub-workflow %s failed: %w", e.subWorkflowName, err)
	}

	// The review node's output is its verdict, checked, with the session it
	// ran in and its role; a missing or malformed verdict fails the node.
	if review {
		outputs, err = reviewNodeOutputs(outputs, e.execContext)
		if err != nil {
			return nil, fmt.Errorf("review node %s: %w", e.nodeID, err)
		}
	}

	// Emit thread_completed for all threads this node owns
	if e.execContext != nil {
		e.emitThreadCompleted()
	}

	e.logger.Debug("[InlineWorkflow] Inline workflow completed",
		"nodeID", e.nodeID,
		"subWorkflow", e.subWorkflowName,
		"outputKeys", getMapKeys(outputs),
	)

	// A `workflow:` node is structural in exactly the sense a loop is: its BODY
	// dispatches activities, but the node itself runs none, so the outputs it
	// publishes and the moment it finished are visible nowhere outside this
	// workflow. Reported here, at the single success exit, from the value this
	// call is about to return — an observation, never a decision. A no-op
	// unless an observer is attached (structural_observer.go); every error path
	// above returns before this, because a node that failed did not complete.
	recordStructuralCompleted(e.ctx, e.nodePath(), outputs)

	return outputs, nil
}

// loadSubWorkflow loads the sub-workflow definition from the registry or from inline config based on core contract.
func (e *InlineWorkflowExecutor) loadSubWorkflow() error {
	if e.loadStrategy() == core.LoadStrategyInlineEmbedded {
		// Use evalResult (CEL-resolved node) to extract the inline workflow.
		// The original e.node still contains unresolved CelString templates
		// (e.g. ref: "{{inputs.some_ref}}") in nested nodes. The evalResult
		// has those templates resolved to concrete values.
		sourceNode := e.evalResult
		if sourceNode == nil {
			sourceNode = e.node
		}
		wfArgs := model.GetSubWorkflowArgs(sourceNode)
		if wfArgs == nil || wfArgs.GetInline() == nil {
			return fmt.Errorf("inline sub-workflow missing embedded workflow for node %s", e.nodeID)
		}
		wf := wfArgs.GetInline()
		if wf.GetName() == "" {
			wf.Name = e.subWorkflowName
		}
		e.subWorkflow = wf
		e.logger.Debug("[InlineWorkflow] Using inline sub-workflow",
			"nodeID", e.nodeID,
			"workflowIdentity", e.subWorkflowName,
			"nodeCount", len(wf.GetNodes()),
		)
		return e.compileSubWorkflowSemantics()
	}

	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}

	workflowRef := e.subWorkflowName
	if e.invocationContract != nil && e.invocationContract.WorkflowRef != "" && !strings.Contains(e.invocationContract.WorkflowRef, "{{") {
		workflowRef = e.invocationContract.WorkflowRef
	}
	loadInput := types.LoadWorkflowInput{
		ChatID:       e.chatID,
		WorkflowName: workflowRef,
		CatalogPin:   catalogPinFrom(e.ctx),
		WorkflowID:   e.workflowID,
	}
	// LoadedWorkflow matches the output of ActivityLoadWorkflow (LoadWorkflowOutput in handlers)
	var loadedWf LoadedWorkflow
	if err := executeBookkeeping(e.ctx, activityOpts, "ActivityLoadWorkflow", loadInput).Get(e.ctx, &loadedWf); err != nil {
		return fmt.Errorf("activity load failed: %w", err)
	}

	wf, err := LoadWorkflow(loadedWf.WorkflowJSON)
	if err != nil {
		return fmt.Errorf("parse workflow: %w", err)
	}
	// Run nodes a definition recorded before llm_gateway's removal set it on
	// refuse their command (removed_definition_keys.go).
	markRecordedLLMGateway(wf, loadedWf.WorkflowJSON)

	e.subWorkflow = wf
	e.logger.Debug("[InlineWorkflow] Loaded sub-workflow",
		"nodeID", e.nodeID,
		"workflowIdentity", e.subWorkflowName,
		"workflowRef", workflowRef,
		"nodeCount", len(wf.Nodes),
	)
	return e.compileSubWorkflowSemantics()
}

// executeSubWorkflow runs all nodes in the sub-workflow.
// Returns the evaluated workflow outputs when complete.
func (e *InlineWorkflowExecutor) executeSubWorkflow() (map[string]interface{}, error) {
	// Create step outputs map for the sub-workflow (scoped to sub-workflow)
	subNodeOutputs := make(map[string]interface{}, len(e.seedNodeOutputs))
	for k, v := range e.seedNodeOutputs {
		subNodeOutputs[k] = v
	}

	// Build unique activity ID base for this execution.
	// Use workflowID (unique per spawn) + nodeID + subWorkflowName.
	// Do NOT use workflow.Now() - parallel goroutines get the same time,
	// causing duplicate activity IDs.
	uniqueActivityIDBase := fmt.Sprintf("%s-%s-%s", e.workflowID, e.nodeID, e.subWorkflowName)

	// Get thread from execContext (required)
	subThread := e.GetThread()
	if subThread == "" {
		return nil, fmt.Errorf("sub-workflow %s requires execContext with thread (node: %s)", e.subWorkflowName, e.nodeID)
	}
	e.logger.Debug("[InlineWorkflow] Using thread from execContext",
		"nodeID", e.nodeID,
		"thread", subThread,
		"mode", e.execContext.ThreadMode,
	)

	// Build sub-workflow inputs from core semantic contract.
	subInputs, ownedKeys, err := e.buildSubWorkflowInputsWithOwnership()
	if err != nil {
		return nil, err
	}
	// Inherit mode from parent if not explicitly set in sub-workflow inputs
	if _, ok := subInputs["mode"]; !ok {
		subInputs["mode"] = getModeFromInputs(e.workflowInputs)
	}
	e.bodyInputs, e.bodyNodeOutputs = subInputs, subNodeOutputs
	// The args of an inline body around this one stay the thread's too.
	inline := e.inputPolicy() == core.InputPolicyInlineInheritParentInputs
	var heldKeys map[string]bool
	if inline {
		heldKeys = e.childTracker.argKeys(e.workflowInputs)
	} else {
		heldKeys = e.childTracker.passedArgKeys(e.workflowInputs, e.evalResult)
	}
	e.childTracker.captureThreadResetInputs(subThread, subInputs, withArgKeys(ownedKeys, heldKeys))
	// What the user set on this thread alone wins over everything the thread
	// started with — the model they switched a stopped agent to, above all.
	// Only for a body with inputs of its own (ownedKeys is set): the map of an
	// inline body without args IS its parent's, and a thread's choice must not
	// leak into the parent.
	if ownedKeys != nil {
		e.childTracker.applyThreadInputOverrides(subThread, subInputs, ownedKeys)
		if inline {
			defer e.childTracker.followParentInputs(e.workflowInputs, subInputs, ownedKeys)()
			heldKeys = withArgKeys(ownedKeys, heldKeys)
		}
		defer e.childTracker.holdArgKeys(subInputs, heldKeys)()
	}

	// Register thread inputs for per-thread param queries and updates.
	// This allows the root workflow's query/signal handlers to access this thread's inputs.
	if e.childTracker != nil && subThread != "" {
		e.childTracker.RegisterThreadInputs(subThread, subInputs, withArgKeys(ownedKeys, heldKeys))
		defer e.childTracker.UnregisterThreadInputs(subThread)
	}

	e.logger.Debug("[InlineWorkflow] Executing sub-workflow",
		"nodeID", e.nodeID,
		"subWorkflow", e.subWorkflowName,
		"thread", subThread,
		"inputKeys", getMapKeys(subInputs),
	)

	// Create state machine for sub-workflow
	bodyScope := subWorkflowScope(e.enclosingIter())
	stateMachine := NewSimplifiedStateMachine(e.workflowID, e.subWorkflow).
		WithLoopScope(func() *LoopScope { return bodyScope }).
		WithExecContext(e.execContext)

	// Create step executor for sub-workflow.
	//
	// loopNodeID keeps the OUTERMOST id on purpose: it is loop-scoped identity,
	// persisted to the loop_node_id column under a unique index over
	// (workflow_id, loop_node_id, loop_iteration), and it must stay a single
	// id. The graph POSITION of these nodes is carried separately by
	// nodePathPrefix below, which composes at every boundary.
	stepLoopNodeID := e.loopNodeID
	if stepLoopNodeID == "" {
		stepLoopNodeID = e.nodeID
	}
	executor := NewStepExecutor(
		e.ctx,
		e.workflowID,
		e.chatID,
		e.subWorkflowName,
		subInputs,
		subNodeOutputs,
		e.childTracker,
	).WithLoopContext(stepLoopNodeID, e.loopIteration).
		WithEnclosingIter(e.enclosingIterMap()).
		WithNodePathPrefix(e.nodePath()).
		WithExecContext(e.execContext).
		WithProjectPath(e.projectPath).
		WithWorkflow(e.subWorkflow).
		WithPauseController(e.pauseCtrl).
		WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
		WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, subThread)).
		WithMakeThreadInterrupt(e.makeThreadInterrupt)

	// Initialize join state for the sub-workflow
	joinState := NewJoinState()
	joinState.InitializeJoins(e.subWorkflow)

	// Start with initial event
	initialEvent := &core.WorkflowEvent{
		ID:           fmt.Sprintf("%s-start", uniqueActivityIDBase),
		WorkflowID:   e.workflowID,
		ChatID:       e.chatID,
		WorkflowName: e.subWorkflowName,
		StepID:       "",
		Data:         subInputs,
	}

	events := []*core.WorkflowEvent{initialEvent}
	var runningSteps []*RunningStep

	// Main execution loop (same pattern as InlineLoopExecutor)
	for {
		// Yield to the Temporal scheduler to prevent deadlock detection during replay.
		_ = workflow.Sleep(e.ctx, 0)

		// Check for workflow cancellation
		if e.ctx.Err() != nil {
			e.logger.Info("[InlineWorkflow] Workflow cancelled",
				"nodeID", e.nodeID,
				"subWorkflow", e.subWorkflowName,
			)
			return nil, e.ctx.Err()
		}

		// Check for pause signal at step boundary
		e.pauseCtrl.DoCheckPause(e.ctx)

		// A spawn runs inline in the parent's Temporal execution, so cancelling
		// one is not something Temporal can do for us — it is this check.
		// Stopping at a step boundary means no activity is in flight and the
		// thread's history stays consistent.
		if e.pauseCtrl.IsCancelled() {
			e.logger.Info("[InlineWorkflow] Thread cancelled by user; stopping",
				"nodeID", e.nodeID,
				"subWorkflow", e.subWorkflowName,
			)
			return nil, ErrThreadCancelled
		}

		// Process join events first
		events = processJoinEvents(events, joinState, e.subWorkflow, e.workflowID, e.chatID, e.subWorkflowName, subNodeOutputs, e.logger, nil, func(joinID string) {
			recordJoinSatisfied(e.ctx, joinNodePath(e.nodePath(), joinID))
		}, workflow.Now(e.ctx))

		// Find triggered steps
		triggeredNodes, err := stateMachine.FindTriggeredNodes(events, subNodeOutputs, subInputs)
		if err != nil {
			return nil, fmt.Errorf("find triggered nodes for inline workflow %s: %w", e.subWorkflowName, err)
		}
		events = nil // Clear processed events

		// Process triggered nodes
		for _, triggered := range triggeredNodes {
			node := triggered.Node

			// Skip join nodes - they are handled by processJoinEvents
			if node.GetType() == model.NodeTypeJoin {
				continue
			}

			// Check node condition - if false, skip execution
			skipped, skipEvt, condErr := skipNodeIfConditionFalse(
				e.ctx, node, subNodeOutputs, subInputs,
				e.workflowID, e.chatID, e.subWorkflowName, e.execContext, e.logger,
				bodyScope,
				e.nodePath(),
			)
			if condErr != nil {
				return nil, condErr
			}
			if skipped {
				events = append(events, skipEvt)
				continue
			}
			// The verdict this node declares, at entry (child_outcome.go).
			e.noteOutcome(node)

			// Handle loop nodes
			if node.GetType() == model.NodeTypeLoop {
				loopContract, contractErr := e.subWorkflowSemantics.RequireContractForNode(node.GetId(), model.NodeTypeLoop)
				if contractErr != nil {
					return nil, contractErr
				}
				loopExecutor, err := NewInlineLoopExecutor(
					e.ctx,
					e.workflowID,
					e.chatID,
					e.subWorkflowName,
					subInputs,
					subNodeOutputs,
					e.childTracker,
					triggered,
				)
				if err != nil {
					return nil, fmt.Errorf("failed to create loop executor for %s: %w", node.GetId(), err)
				}

				// Pass exec context, project path, and activity ID prefix
				// The activity ID prefix ensures uniqueness when multiple inline workflows
				// run in parallel (e.g., impl_1, impl_2, impl_3 all running agent loops)
				loopExecutor = loopExecutor.WithActivityIDPrefix(uniqueActivityIDBase).
					WithNodePathPrefix(e.nodePath())
				if e.execContext != nil {
					loopExecutor = loopExecutor.WithExecContext(e.execContext)
				}
				if e.projectPath != "" {
					loopExecutor = loopExecutor.WithProjectPath(e.projectPath)
				}
				loopExecutor = loopExecutor.WithPauseController(e.pauseCtrl).
					WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
					WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, loopExecutor.GetThread())).
					WithMakeThreadInterrupt(e.makeThreadInterrupt).
					WithInvocationContract(loopContract)

				loopOutput, err := loopExecutor.Execute()
				var toleratedLoop map[string]interface{}
				if err != nil {
					out, ok := toleratedFailure(node, err)
					if !ok {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), node.GetId()), 1)
						return nil, fmt.Errorf("loop %s failed: %w", node.GetId(), err)
					}
					logToleratedFailure(e.logger, node.GetId(), err)
					recordToleratedFailure(e.ctx, e.toleratedScope(node.GetId()), err)
					toleratedLoop = out
				}

				// Store loop output and create completion event
				nid := node.GetId()
				// ProtoLoopOutputToMap handles both sequential and parallel loop output formats.
				loopOutputMap := model.ProtoLoopOutputToMap(loopOutput)
				if toleratedLoop != nil {
					loopOutputMap = toleratedLoop
				}
				subNodeOutputs[nid] = loopOutputMap
				loopEvent := &core.WorkflowEvent{
					ID:           fmt.Sprintf("%s-loop-%s", uniqueActivityIDBase, nid),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.subWorkflowName,
					StepID:       nid,
					Data:         loopOutputMap,
				}
				events = append(events, loopEvent)
				continue
			}

			// Handle workflow nodes (recursive inline execution)
			if node.GetType() == model.NodeTypeWorkflow || node.GetType() == model.NodeTypeRouter {
				var inlineOutput map[string]interface{}
				var err error

				if node.GetType() == model.NodeTypeRouter {
					// Router nodes handle their own workflow selection and execution
					inlineOutput, err = e.executeNestedRouter(triggered, subNodeOutputs, subInputs, uniqueActivityIDBase)
				} else {
					inlineOutput, err = e.executeNestedWorkflow(triggered, subNodeOutputs, subInputs, uniqueActivityIDBase)
				}
				tolerated := false
				if err != nil {
					out, ok := toleratedFailure(node, err)
					if !ok {
						// The deepest scope records first; the recorder keeps the
						// first, so this names the nested node only when nothing
						// inside it did (its config would not evaluate).
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), node.GetId()), 1)
						return nil, err
					}
					logToleratedFailure(e.logger, node.GetId(), err)
					recordToleratedFailure(e.ctx, e.toleratedScope(node.GetId()), err)
					inlineOutput, tolerated = out, true
				}
				nid := node.GetId()
				if !tolerated {
					inlineOutput = publishWorkflowNodeOutputs(e.ctx, node, inlineOutput)
					if node.GetType() == model.NodeTypeWorkflow {
						reportNodeExecution(e.ctx, e.execContext, joinNodePath(e.nodePath(), nid), model.NodeTypeWorkflow)
					}
				}
				subNodeOutputs[nid] = inlineOutput

				// Execute save_message if configured on the nested workflow node
				// IMPORTANT: Use parent's execContext, not child's, so save_message saves to the
				// parent workflow's thread. The save_message is declared on the node in the parent
				// workflow, so it should act in the parent's context. Not for a
				// tolerated failure: the node did not complete.
				if node.GetSaveMessage() != nil && !tolerated {
					_, err := ExecuteSaveMessageForNode(
						e.ctx,
						node,
						inlineOutput,
						e.workflowID,
						e.subWorkflowName,
						e.chatID,
						subInputs,
						e.execContext, // Use parent's context so save_message saves to parent's thread
						e.loopNodeID,
						e.loopIteration,
					)
					if err != nil {
						e.logger.Error("[InlineWorkflow] save_message failed for nested workflow",
							"nodeID", e.nodeID,
							"nestedNodeID", nid,
							"error", err,
						)
						// Same as the nested node's own failure above.
						return nil, fmt.Errorf("save_message for nested workflow %s: %w", nid, err)
					}
				}

				nestedEvent := &core.WorkflowEvent{
					ID:           fmt.Sprintf("%s-nested-%s", uniqueActivityIDBase, nid),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.subWorkflowName,
					StepID:       nid,
					Data:         inlineOutput,
				}
				events = append(events, nestedEvent)
				continue
			}

			// Handle approval nodes inline (signal-based)
			if node.GetType() == model.NodeTypeApproval {
				approvalOutput, err := e.executeApproval(triggered, subNodeOutputs, subInputs, uniqueActivityIDBase)
				if err != nil {
					return nil, fmt.Errorf("approval %s failed: %w", node.GetId(), err)
				}
				nid := node.GetId()
				// Reported once resolved: the wait is never charged.
				reportNodeExecution(e.ctx, e.execContext, joinNodePath(e.nodePath(), nid), model.NodeTypeApproval)
				subNodeOutputs[nid] = approvalOutput
				approvalEvent := &core.WorkflowEvent{
					ID:           fmt.Sprintf("%s-approval-%s", uniqueActivityIDBase, nid),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.subWorkflowName,
					StepID:       nid,
					Data:         approvalOutput,
				}
				events = append(events, approvalEvent)
				continue
			}

			// Handle ask_question nodes inline (signal-based, like approval)
			if node.GetType() == model.NodeTypeAskQuestion {
				questionOutput, err := e.executeAskQuestion(triggered, subNodeOutputs, subInputs, uniqueActivityIDBase)
				if err != nil {
					return nil, fmt.Errorf("ask_question %s failed: %w", node.GetId(), err)
				}
				nid := node.GetId()
				// An activity node where StepExecutor runs it (reported in
				// HandleCompletion); answered inline here, and reported the same.
				reportNodeExecution(e.ctx, e.execContext, joinNodePath(e.nodePath(), nid), model.NodeTypeAskQuestion)
				subNodeOutputs[nid] = questionOutput
				questionEvent := &core.WorkflowEvent{
					ID:           fmt.Sprintf("ask-question-%s-%s", nid, uniqueActivityIDBase),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.subWorkflowName,
					StepID:       nid,
					Data:         questionOutput,
				}
				events = append(events, questionEvent)
				continue
			}

			// Start regular step execution (action, run)
			// StepID (node.ID) is used as the tracking key
			running := executor.Start(triggered)
			runningSteps = append(runningSteps, running)
		}

		// Check if we're done (no running steps and no pending events)
		if len(runningSteps) == 0 && len(events) == 0 {
			// Evaluate workflow outputs
			outputs, err := e.evaluateOutputs(subNodeOutputs, subInputs)
			if err != nil {
				e.logger.Error("[InlineWorkflow] Failed to evaluate outputs",
					"nodeID", e.nodeID,
					"subWorkflow", e.subWorkflowName,
					"error", err,
				)
				return nil, fmt.Errorf("failed to evaluate sub-workflow outputs: %w", err)
			}

			return outputs, nil
		}

		// Wait for step completions
		if len(runningSteps) > 0 && !routePendingFirst(e.ctx, len(events)) {
			completedSteps := waitForStepCompletions(e.ctx, runningSteps)

			for _, running := range completedSteps {
				stepEvent := executor.HandleCompletion(running)
				runningSteps = removeRunningStep(runningSteps, running)

				// Handle CanceledError - the activity was cancelled by the shared
				// activityCtx (i.e. the user paused). Block until resume HERE and
				// re-dispatch just this step, keeping the frame on the stack.
				//
				// This used to return the error and let the stack unwind to the
				// top-level retryLoop, which re-Execute()d the whole loop node.
				// That rebuilt every frame below it, so anything a node does on
				// ENTRY ran a second time: on chat 4d92f694 a pause during the
				// implementer's first attempt re-forked its thread and re-injected
				// the opening message verbatim, telling the agent to restart
				// attempt 1 thirty minutes later.
				//
				// Resuming in place is also what the top-level executor has always
				// done (workflow.go, "Activity cancelled, blocking until resume
				// then retrying"), which is why a plain agent loop paused
				// correctly and only nested workflow nodes regressed.
				if stepEvent.Error != nil {
					var canceledErr *temporal.CanceledError
					if errors.As(stepEvent.Error, &canceledErr) {
						e.logger.Info("[InlineWorkflow] Activity cancelled, blocking until resume then retrying in place",
							"stepID", running.StepID,
							"cause", executor.cancelCause(running),
						)
						e.pauseCtrl.DoCheckPause(e.ctx)
						// A genuine CancelWorkflow (not a pause) must still unwind,
						// or this would spin re-dispatching into a dead context.
						if e.ctx.Err() != nil {
							return nil, e.ctx.Err()
						}
						if stoppedMidStep(e.ctx, e.pauseCtrl) {
							return nil, ErrThreadCancelled
						}
						// Yield so replay does not trip deadlock detection.
						_ = workflow.Sleep(e.ctx, 0)
						// A call_llm the pause cut off continues its partial;
						// a tool batch an interrupt cancelled is settled
						// instead of run again (interrupt_settle.go).
						executor.noteCancelled(running)
						newRunning := executor.Start(&core.TriggeredNode{
							Node:  running.Node,
							Event: running.Event,
						})
						runningSteps = append(runningSteps, newRunning)
						continue
					}
				}

				// A ladder spent entirely on heartbeat RPC failures is not a
				// failed step; see the matching comment in loop_executor.go.
				if stepEvent.RetryExhausted && heartbeatCancelExhausted(stepEvent.Error) &&
					e.heartbeatRestarts.grantRestart(running.StepID) {
					e.logger.Warn("[InlineWorkflow] Retry ladder consumed by heartbeat RPC failures; re-dispatching with a fresh ladder instead of pausing",
						"nodeID", e.nodeID,
						"subWorkflow", e.subWorkflowName,
						"stepID", running.StepID,
						"restart", e.heartbeatRestarts[running.StepID],
						"maxRestarts", maxHeartbeatLadderRestarts,
						"error", stepEvent.Error,
					)
					_ = workflow.Sleep(e.ctx, 0)
					newRunning := executor.Start(&core.TriggeredNode{
						Node:  running.Node,
						Event: running.Event,
					})
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				// Handle retry exhaustion - pause workflow and retry on resume.
				if stepEvent.RetryExhausted {
					// An on_failure handler never parks: the run is already
					// failed and nothing will resume it.
					if e.pauseCtrl.failsFast() {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), 1)
						return nil, stepEvent.Error
					}
					// A provider usage limit holds the step, root or sub-agent,
					// until the limit resets; see usage_limit_wait.go.
					if waited := e.pauseCtrl.waitOutUsageLimit(e.ctx, e.threadForError(), running.StepID, stepEvent.Error); waited.Handled {
						if waited.Err != nil {
							return nil, waited.Err
						}
						newRunning := executor.Start(&core.TriggeredNode{
							Node:  running.Node,
							Event: running.Event,
						})
						runningSteps = append(runningSteps, newRunning)
						continue
					}
					// A sub-agent ends alone and reports to its parent; only
					// the root pauses the run. See failsAlone.
					if e.pauseCtrl.failsAlone(e.ctx) {
						exhaustion := retryExhaustionError{
							ChatID:       e.chatID,
							WorkflowID:   e.workflowID,
							WorkflowName: e.workflowName,
							Message:      stepEvent.Error.Error(),
							Thread:       e.threadForError(),
							Err:          stepEvent.Error,
						}
						// See the matching comment in loop_executor.go.
						if retriesForUnreadMessage(e.ctx, e.childTracker, exhaustion) {
							e.logger.Info("[InlineWorkflow] Sub-agent step failed with a message unread; retrying in place for it",
								"nodeID", e.nodeID,
								"subWorkflow", e.subWorkflowName,
								"stepID", running.StepID,
								"thread", e.threadForError(),
								"error", stepEvent.Error,
							)
							newRunning := executor.Start(&core.TriggeredNode{
								Node:  running.Node,
								Event: running.Event,
							})
							runningSteps = append(runningSteps, newRunning)
							continue
						}
						logSubAgentEnd(e.logger, stepEvent.Error, "[InlineWorkflow] Sub-agent step failed; ending this agent and reporting to its parent",
							"nodeID", e.nodeID,
							"subWorkflow", e.subWorkflowName,
							"stepID", running.StepID,
							"thread", e.threadForError(),
							"error", stepEvent.Error,
						)
						return nil, endSubAgent(e.ctx, exhaustion, running.StepID)
					}

					// Unless pausing would only hold the run for nothing: see
					// endsRunInsteadOfPausing.
					if endErr := e.pauseCtrl.endsRunInsteadOfPausing(running.StepID, stepEvent.Error); endErr != nil {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), 1)
						return nil, endErr
					}

					e.logger.Warn("[InlineWorkflow] Activity exhausted retries; pausing until resume",
						"nodeID", e.nodeID,
						"subWorkflow", e.subWorkflowName,
						"stepID", running.StepID,
						"error", stepEvent.Error,
					)

					// Emit error to UI
					errorCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
						StartToCloseTimeout: 30 * time.Second,
						RetryPolicy: &temporal.RetryPolicy{
							MaximumAttempts: 3,
						},
					})
					var errorResult map[string]interface{}
					errStr := stepEvent.Error.Error()
					exhaustion := retryExhaustionError{
						ChatID:       e.chatID,
						WorkflowID:   e.workflowID,
						WorkflowName: e.workflowName,
						Message:      errStr,
						Thread:       e.threadForError(),
						Err:          stepEvent.Error,
					}
					if summary := extractLLMErrorSummary(errStr); summary != "" {
						exhaustion.Summary = summary + ". Workflow paused — send a message to retry."
					}
					_ = workflow.ExecuteActivity(errorCtx, "WorkflowError", exhaustion.payload()).Get(e.ctx, &errorResult)

					// Update DB status to paused
					_ = notifyWorkflowStatus(e.ctx, e.chatID, e.workflowID, e.workflowName, "paused", "", "", nil)

					// Self-pause and block until resume
					e.pauseCtrl.DoRequestPauseFor(stepEvent.Error)
					e.pauseCtrl.DoCheckPause(e.ctx)
					// An unattended run whose pause outlived its self-resume
					// ladder ends here, with the cause (pause_coordinator.go).
					if gaveUp := e.pauseCtrl.gaveUp(); gaveUp != nil {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), 1)
						return nil, gaveUp
					}
					_ = workflow.Sleep(e.ctx, 0)

					// Resumed! Update DB status back to running
					_ = notifyWorkflowStatus(e.ctx, e.chatID, e.workflowID, e.workflowName, "started", "", "", &workflowStatusOpts{Resumed: true})

					e.logger.Info("[InlineWorkflow] Resumed after pause, retrying step",
						"nodeID", e.nodeID,
						"stepID", running.StepID,
					)

					// Retry the step
					triggeredNode := &core.TriggeredNode{
						Node:  running.Node,
						Event: running.Event,
					}
					newRunning := executor.Start(triggeredNode)
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				if routingErr := EnsureStepEventRoutable(stepEvent); routingErr != nil {
					recordFailedNode(e.ctx, joinNodePath(e.nodePath(), stepEvent.StepID), 1)
					e.logger.Error("[InlineWorkflow] Step failed, aborting inline workflow",
						"nodeID", e.nodeID,
						"subWorkflow", e.subWorkflowName,
						"stepID", stepEvent.StepID,
						"retryExhausted", stepEvent.RetryExhausted,
						"isTerminal", isTerminalError(routingErr),
						"error", routingErr,
					)
					return nil, routingErr
				}

				// The step got through, so forget any ladders it lost to an
				// earlier burst.
				e.heartbeatRestarts.clear(stepEvent.StepID)

				events = append(events, stepEvent.ToEvent())
			}
		}
	}
}

// executeApproval handles approval nodes inline using the signal-based wait in
// approval_flow.go, which is the same path a loop body takes.
func (e *InlineWorkflowExecutor) executeApproval(
	triggered *core.TriggeredNode,
	nodeOutputs map[string]interface{},
	workflowInputs map[string]interface{},
	_ string,
) (map[string]interface{}, error) {
	exec, err := approvalExecutionFromNode(
		triggered.Node,
		nodeOutputs,
		workflowInputs,
		e.workflowID,
		triggered.Event.WorkflowName,
		e.enclosingIterMap(),
		nil,
		e.execContext,
		e.chatID,
		e.loopNodeID,
		e.loopIteration,
		joinNodePath(e.nodePath(), triggered.Node.GetId()),
		e.logger,
	)
	if err != nil {
		return nil, err
	}
	return executeApprovalSignalFlow(e.ctx, exec)
}

// executeAskQuestion handles ask_question nodes inline using a signal-based wait pattern
// (matching the approval pattern). It creates a question record via the QuestionCreate
// activity, then waits for a Temporal signal from the gRPC question service.
func (e *InlineWorkflowExecutor) executeAskQuestion(
	triggered *core.TriggeredNode,
	nodeOutputs map[string]interface{},
	workflowInputs map[string]interface{},
	_ string,
) (map[string]interface{}, error) {
	node := triggered.Node
	event := triggered.Event
	iterCtx := e.enclosingIterMap()
	evalResult, err := EvaluateNodeConfig(
		node,
		nodeOutputs,
		e.workflowID,
		event.WorkflowName,
		workflowInputs,
		iterCtx,
		nil,
		e.execContext,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate ask_question node config: %w", err)
	}

	threadID := ""
	if e.execContext != nil {
		threadID = e.execContext.Thread
	}

	return executeAskQuestionSignalFlow(e.ctx, askQuestionExecutionArgs(askQuestionExecution{
		ChatID:         e.chatID,
		WorkflowID:     e.workflowID,
		ThreadID:       threadID,
		StepID:         node.GetId(),
		LoopNodeID:     e.loopNodeID,
		LoopIteration:  e.loopIteration,
		NodePath:       joinNodePath(e.nodePath(), node.GetId()),
		Unattended:     IsUnattended(workflowInputs),
		ActingIdentity: ActingIdentity(workflowInputs),
		Automation:     automationName(workflowInputs),
		Logger:         e.logger,
	}, evalResult))
}

// parseQuestionResponse converts the raw question response data into a map with has_feedback/response keys.
func parseQuestionResponse(responseData string) map[string]interface{} {
	result := map[string]interface{}{
		"has_feedback": false,
		"response":     "",
	}
	if responseData == "" {
		return result
	}
	// Parse the answer to check if user provided feedback
	var answer struct {
		Answers []struct {
			Question string   `json:"question"`
			Selected []string `json:"selected"`
			Freetext string   `json:"freetext"`
		} `json:"answers"`
	}
	if err := json.Unmarshal([]byte(responseData), &answer); err == nil && len(answer.Answers) > 0 {
		first := answer.Answers[0]
		// If user selected "Continue" with no freetext, no feedback
		hasContinue := false
		for _, s := range first.Selected {
			if s == "Continue" {
				hasContinue = true
			}
		}
		if hasContinue && first.Freetext == "" {
			result["has_feedback"] = false
		} else {
			result["has_feedback"] = true
			if first.Freetext != "" {
				result["response"] = first.Freetext
			} else {
				result["response"] = strings.Join(first.Selected, ", ")
			}
		}
	}
	return result
}

// executeNestedWorkflow handles workflow: or agent: nodes within the sub-workflow
func (e *InlineWorkflowExecutor) executeNestedWorkflow(
	triggered *core.TriggeredNode,
	subNodeOutputs map[string]interface{},
	subInputs map[string]interface{},
	uniqueActivityIDBase string,
) (map[string]interface{}, error) {
	node := triggered.Node
	nid := node.GetId()

	// Use helpers for consistent context building
	iterCtx := e.enclosingIterMap()

	// Evaluate node config
	evalResult, err := EvaluateNodeConfig(
		node,
		subNodeOutputs,
		e.workflowID,
		e.subWorkflowName,
		subInputs,
		iterCtx,
		nil, // loopOutputs - not in a loop
		e.execContext,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate nested workflow config for %s: %w", nid, err)
	}

	contract, err := e.subWorkflowSemantics.RequireContractForNode(nid, node.GetType())
	if err != nil {
		return nil, err
	}
	if contract.WorkflowIdentity == "" {
		return nil, fmt.Errorf("missing workflow identity in core semantics contract for nested node %q", nid)
	}

	// Determine workflow name from core semantic contract
	nestedWorkflowName := contract.WorkflowIdentity

	// Create nested executor
	nestedExecutor, err := NewInlineWorkflowExecutor(
		e.ctx,
		e.workflowID,
		e.chatID,
		e.subWorkflowName,
		subInputs,
		subNodeOutputs,
		e.childTracker,
		node,
		evalResult,
		e.loopNodeID,
		e.loopIteration,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create nested executor for %s: %w", nid, err)
	}

	// Pass thread tracker, exec context, and spawn config to nested executor
	nestedExecutor = nestedExecutor.WithThreadTracker(e.threadTracker).
		WithNodePathPrefix(e.nodePath()).
		WithInvocationContract(contract)
	if e.execContext != nil {
		childExecCtx := workflowNodeContext(e.ctx, e.childTracker, e.execContext, node, joinNodePath(e.nodePath(), nid), model.NodeThreadMode(evalResult), nestedWorkflowName, true)

		// Create child thread and optionally save inject message
		// For non-inherit modes, this creates the thread with proper fork metadata
		if model.NodeThreadMode(evalResult) != model.ThreadModeInherit {
			injectMsg := buildInjectMessageConfig(model.NodeInjectConfig(evalResult), e.logger)

			parentWorkflowID := ""
			if e.execContext.Parent != nil {
				parentWorkflowID = e.execContext.Parent.WorkflowID
			}

			var loopIter *int64
			if e.loopIteration >= 0 {
				iter := int64(e.loopIteration)
				loopIter = &iter
			}

			if initErr := initChildWorkflow(ChildWorkflowInitOpts{
				Ctx:                  e.ctx,
				ChatID:               e.chatID,
				ParentWorkflowID:     parentWorkflowID,
				ChildWorkflowID:      e.workflowID, // Inline workflows use parent's workflow ID
				ChildThreadID:        childExecCtx.Thread,
				ExcludeAmbientMemory: childExecCtx.ExcludeAmbientMemory || model.NodeThreadConfig(evalResult).GetExcludeAmbientMemory(),
				WorkflowName:         nestedWorkflowName,
				ThreadMode:           model.NodeThreadMode(evalResult),
				ForkFromThread:       childExecCtx.ForkedFrom,
				ParentThread:         e.execContext.Thread, // Current execution's thread
				SpawnedByNodeID:      nid,
				LoopIteration:        loopIter,
				InjectMessage:        injectMsg,
				Logger:               e.logger,
			}); initErr != nil {
				e.logger.Error("[InlineWorkflow] Failed to initialize nested workflow thread",
					"nodeID", nid,
					"error", initErr,
				)
				return nil, fmt.Errorf("failed to initialize nested workflow thread for node %s: %w", nid, initErr)
			}
		} else if flatInput := buildInjectSaveMessageInput(e.chatID, childExecCtx.Thread, e.workflowID, model.NodeInjectConfig(evalResult), e.logger); flatInput != nil {
			// For inherit mode, just save the inject message (thread already exists)
			activityCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
				StartToCloseTimeout: 30 * time.Second,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    time.Second,
					BackoffCoefficient: 2.0,
					MaximumInterval:    10 * time.Second,
					MaximumAttempts:    3,
				},
			})
			rtx := types.RuntimeContext{
				ChatID:      e.chatID,
				Thread:      childExecCtx.Thread,
				WorkflowID:  e.workflowID,
				Attribution: runAttributionFrom(e.ctx),
			}
			saveInput := types.ActivityInput{Runtime: rtx, Node: buildSaveMessageNode(flatInput)}
			_ = workflow.ExecuteActivity(activityCtx, "SaveMessage", saveInput).Get(e.ctx, nil)
			e.logger.Debug("[InlineWorkflow] Pre-saved inject message to inherited thread",
				"nodeID", nid,
				"thread", childExecCtx.Thread,
			)
		}

		nestedExecutor = nestedExecutor.WithExecContext(childExecCtx)
	}
	if e.projectPath != "" {
		nestedExecutor = nestedExecutor.WithProjectPath(e.projectPath)
	}
	nestedExecutor = nestedExecutor.WithPauseController(e.pauseCtrl).
		WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
		WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, nestedExecutor.GetThread())).
		WithMakeThreadInterrupt(e.makeThreadInterrupt)

	// Override the sub-workflow name for the nested execution
	nestedExecutor.subWorkflowName = nestedWorkflowName

	return nestedExecutor.Execute()
}

// executeNestedRouter handles router nodes within a sub-workflow.
func (e *InlineWorkflowExecutor) executeNestedRouter(
	triggered *core.TriggeredNode,
	subNodeOutputs map[string]interface{},
	subInputs map[string]interface{},
	uniqueActivityIDBase string,
) (map[string]interface{}, error) {
	node := triggered.Node
	nid := node.GetId()

	// Evaluate node config
	iterCtx := e.enclosingIterMap()
	evalResult, err := EvaluateNodeConfig(
		node,
		subNodeOutputs,
		e.workflowID,
		e.subWorkflowName,
		subInputs,
		iterCtx,
		nil, // loopOutputs
		e.execContext,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate nested router config for %s: %w", nid, err)
	}

	// Create router executor
	routerExec := NewRouterExecutor(
		e.ctx,
		e.workflowID,
		e.chatID,
		e.subWorkflowName,
		subInputs,
		subNodeOutputs,
		e.childTracker,
		node,
		evalResult,
	)

	// Wire up context
	if e.execContext != nil {
		routerExec = routerExec.WithExecContext(e.execContext)
	}
	if e.projectPath != "" {
		routerExec = routerExec.WithProjectPath(e.projectPath)
	}
	routerExec = routerExec.
		WithThreadTracker(e.threadTracker).
		WithNodePathPrefix(e.nodePath()).
		WithPauseController(e.pauseCtrl).
		WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
		WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, routerExec.GetThread())).
		WithMakeThreadInterrupt(e.makeThreadInterrupt)

	return routerExec.Execute()
}

// evaluateOutputs evaluates the sub-workflow's declared outputs exactly like
// every other declared-output site (root workflow, loop iteration): through
// EvaluateDeclaredOutputs, i.e. a NodeResolutionContext over the sub-workflow's
// completed nodes, its inputs, `workflow`, and the enclosing loop's iter (read
// from the inputs the loop published). A failing expression fails the node.
func (e *InlineWorkflowExecutor) evaluateOutputs(nodeOutputs, inputs map[string]interface{}) (map[string]interface{}, error) {
	workflowContext := buildWorkflowContext(e.workflowID, e.subWorkflowName, e.chatID, inputs, e.execContext)
	if iterMap := e.enclosingIterMap(); iterMap != nil {
		workflowContext["iter"] = iterMap
	}
	return EvaluateDeclaredOutputs(e.subWorkflow.GetOutputs(), nodeOutputs, workflowContext, e.subWorkflow, e.logger)
}

// enclosingIterMap is the `iter` of the loop this sub-workflow node runs in —
// the full context (item/key included) the loop published into the inputs it
// handed this node — or nil outside a loop. Every expression in the sub-workflow
// body (node config, conditions, edges, declared outputs) sees this one iter.
func (e *InlineWorkflowExecutor) enclosingIterMap() map[string]interface{} {
	if e.loopNodeID == "" {
		return nil
	}
	if iterMap, ok := e.workflowInputs["iter"].(map[string]interface{}); ok {
		return iterMap
	}
	return model.BuildIterContext(e.loopIteration)
}

func (e *InlineWorkflowExecutor) enclosingIter() *model.IterContext {
	return iterContextFromMap(e.enclosingIterMap())
}

// emitThreadCreated emits a thread_created event for threads owned by this node.
// Only emits for own and fork modes - inherit doesn't create a new thread.
func (e *InlineWorkflowExecutor) emitThreadCreated() {
	if e.execContext == nil || e.execContext.Thread == "" {
		return
	}

	// Only emit for own and fork modes (inherit doesn't create a new thread)
	if e.execContext.ThreadMode == model.ThreadModeInherit {
		e.logger.Debug("[InlineWorkflow] Thread inherited (no creation event)",
			"nodeID", e.nodeID,
			"thread", e.execContext.Thread,
		)
		return
	}

	e.logger.Debug("[InlineWorkflow] Thread created",
		"nodeID", e.nodeID,
		"thread", e.execContext.Thread,
		"mode", e.execContext.ThreadMode,
		"forkedFrom", e.execContext.ForkedFrom,
	)

	// Let Temporal auto-generate ActivityID for deterministic replay
	activityCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    3,
		},
	})

	// Thread title: use execContext.ThreadTitle if set, otherwise the node ID.
	threadTitle := e.execContext.ThreadTitle
	if threadTitle == "" {
		threadTitle = e.nodeID
	}

	// A fork is self-describing through its fork metadata; anything else this
	// executor creates was created by a graph node.
	//
	// EXCEPT when the thread was not created here. A spawned sub-agent's thread
	// is created by the spawn path, which announces it with origin "spawn", and
	// then runs its workflow through this executor -- which announced the SAME
	// thread again ~30ms later with an origin derived from ThreadMode. The
	// second update won, the UI saw "node", isSpawn went false, and the whole
	// sub-agent transcript rendered inline in the parent chat. Observed on the
	// wire: thread b823f9da got origin="spawn" at 17:35:57.837 and origin="node"
	// at 17:35:57.867.
	//
	// Origin is a property of how a thread came to exist, so only the code that
	// brought it into existence may state it. Sending it empty here means this
	// executor asserts nothing; the ThreadStatus activity then fills the field
	// in from threads.origin, which is what the creating code already wrote.
	// That keeps the earlier announcement authoritative AND keeps origin
	// present on every update -- the snapshot path reads one update in
	// isolation, so a field left off here is a field the UI never sees.
	//
	// A fork is the one case this executor genuinely creates, so it still says
	// so; every other mode is either a thread it made via a graph node -- which
	// the persisted threads.origin already records -- or someone else's thread
	// it is merely running.
	origin := ""
	if e.execContext.ThreadMode == model.ThreadModeFork {
		origin = model.ThreadOriginFork
	}

	input := map[string]interface{}{
		"chat_id":      e.chatID,
		"thread_id":    e.execContext.Thread,
		"status":       "started",
		"workflow_id":  e.workflowID,
		"node_id":      e.nodeID,
		"thread_title": threadTitle,
		"origin":       origin,
	}

	// Add router decision metadata if this thread was created by a router node
	if e.execContext.RouterDecision != nil {
		input["router_decision"] = map[string]string{
			"workflow": e.execContext.RouterDecision.Workflow,
			"preset":   e.execContext.RouterDecision.Preset,
		}
	}

	// Fire-and-forget: don't block waiting for the result.
	// This is critical for parallel execution - blocking here causes
	// "trying to block on coroutine which is already blocked" errors
	// when multiple inline workflows run concurrently.
	_ = workflow.ExecuteActivity(activityCtx, "ThreadStatus", input)
}

// emitThreadCompleted emits a thread_completed event for threads owned by this node.
func (e *InlineWorkflowExecutor) emitThreadCompleted() {
	if e.execContext == nil || e.execContext.Thread == "" {
		return
	}

	// Only emit for own and fork modes (inherit doesn't own the thread)
	if e.execContext.ThreadMode == model.ThreadModeInherit {
		return
	}

	e.logger.Debug("[InlineWorkflow] Thread completed",
		"nodeID", e.nodeID,
		"thread", e.execContext.Thread,
		"mode", e.execContext.ThreadMode,
	)

	// Let Temporal auto-generate ActivityID for deterministic replay
	activityCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    3,
		},
	})

	input := map[string]interface{}{
		"chat_id":     e.chatID,
		"thread_id":   e.execContext.Thread,
		"status":      "completed",
		"workflow_id": e.workflowID,
		"node_id":     e.nodeID,
	}

	// Fire-and-forget: don't block waiting for the result.
	// This is critical for parallel execution.
	_ = workflow.ExecuteActivity(activityCtx, "ThreadStatus", input)
}
