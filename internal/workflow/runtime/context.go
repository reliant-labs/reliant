// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ExecutionContext is the single source of truth for workflow execution state.
// It replaces scattered context maps and provides unified access via thread.* namespace
// with explicit, typed fields.
//
// Key design principles:
// - Thread is a first-class field, not derived from maps
// - Passed to all executors and activities
// - Child contexts derived via ForChild() and ForIteration()
// - Config (model, temperature) is separate from execution state
type ExecutionContext struct {
	// Identity
	WorkflowID   string
	ChatID       string
	WorkflowName string
	// RunID is the Temporal run executing this context (workflow.run_id). Set
	// by DynamicWorkflow from workflow info; inline children inherit it.
	RunID string

	// Continuation marks a run SendMessage started because a person replied
	// in a chat whose previous run had closed (workflow.continuation). Set
	// on the root's context by SendMessage only, so it rides that context
	// across continue-as-new; every context derived inside the run (a loop
	// iteration, an inline or ref child, a clone) inherits it, because it
	// describes how the run started, not where in the graph it is.
	Continuation bool `json:",omitempty"`

	// Thread - THE authoritative thread for this execution
	// This is the single source of truth - no lookups needed
	Thread      string
	ThreadMode  string // "new", "inherit", "fork" — uses model.ThreadMode* constants
	ThreadTitle string // Human-readable title for the thread (e.g., preset name or node ID)
	// ExcludeAmbientMemory is monotonic within this execution and descendants.
	ExcludeAmbientMemory bool   `json:",omitempty"`
	ForkedFrom           string // If mode=fork, the parent thread we copied context from
	ParentThread         string // The parent's thread (used for mode=inherit and mode=fork resolution)

	// RouterDecision is set when this context was created by a router node.
	// Contains the routing decision metadata for display in the UI.
	RouterDecision *RouterDecisionMeta

	// ProjectPath is the working directory for this execution.
	// All tools, preset loading, and nested child workflows operate within this directory.
	// Set via the project.path configuration on workflow/loop nodes.
	// Empty string means "use default" (typically the repository root).
	ProjectPath string

	// DaemonSelector specifies which daemon should execute tools for this workflow.
	// Set from the workflow-level daemon field. Can be overridden per-node.
	// nil means use default daemon resolution (local → cloud → wake).
	DaemonSelector *DaemonSelectorValue

	// WorkflowPlacement is where the workflow-level `daemon: {pool:}` or
	// labels-only selector was placed (run_placement.go), once per run. It
	// rides the root's context across continue-as-new, so a successor routes
	// to the same machine without asking again. nil: not placed.
	WorkflowPlacement *RunPlacement `json:",omitempty"`

	// Loop context - set when executing inside a loop
	// nil if not in a loop
	Loop *ExecLoopContext

	// LoopPath is the iteration of every loop enclosing this context,
	// outermost first ("rounds#1/fixes#0"); empty outside any loop. Loop is
	// only the innermost one, so two iterations of an outer loop look alike
	// there. Identity only: a review node's session is derived from it
	// (reviewSession), so no two executions of one review node share a
	// thread, however deeply its loops nest.
	LoopPath string `json:",omitempty"`

	// Spawn depth - tracks how deep in the spawn chain this workflow is.
	// 0 = top-level (not spawned), 1 = spawned child, 2 = grandchild, etc.
	SpawnDepth int

	// ParentPermission is the permission level of the parent workflow that spawned this one.
	// The child's resolved permission is capped to be at most this permissive.
	// Empty means no constraint (root workflow).
	ParentPermission string

	// Parent context - set for child workflows
	// nil if this is a root workflow
	Parent *ParentContext

	// UserJWT is the user's bearer token captured at workflow start. Propagated
	// into activity inputs so worker processes can hydrate auth.SetUserJWT and
	// resolve the Reliant driver. See activities/types/runtime_context.go for
	// the lifecycle/security trade-off.
	UserJWT string

	// CatalogPin is the project workflow catalog the run started with (the
	// root load's, catalogpin.Service.PinProjectCatalog). It rides the root's context
	// across continue-as-new and a position-resume, so the successor of a
	// long run keeps loading the definitions it started with; a fresh run
	// (a late wake) pins anew. Every load reads it from the workflow
	// context (catalogPinFrom), not from here.
	CatalogPin string `json:",omitempty"`

	// Telemetry is the run's identity on its spans (run_telemetry.go): set
	// for the root by DynamicWorkflow and for a spawned sub-agent at its
	// spawn, inherited by every context derived from it. Shared, never
	// mutated in place: a context that changes it sets a copy. It rides the
	// root's context across continue-as-new, which is how the run id
	// survives the boundary.
	Telemetry *types.RunTelemetry `json:",omitempty"`

	// NodeExecutions counts, for a run metered as an Engine run
	// (node_metering.go), how many times the run has executed the node at
	// each position: the ordinal its next execution is reported under. Set on
	// the root's context only (shared by its clones, never copied into a
	// child's) and carried across continue-as-new, so a successor never
	// reports an ordinal its predecessor already reported. Nil for a run that
	// is not metered.
	NodeExecutions map[string]int `json:",omitempty"`

	// Reviewer marks a review node's session (model.IsLoweredReviewNode):
	// every call_llm in it, at any depth, is narrowed to the reviewer's tool
	// allowlist (model.ClampReviewerTools), whatever the definition it runs
	// declares. Set where the review node's context is derived
	// (reviewSession), before its thread exists or its body is built, and
	// inherited by every context derived from it; never cleared below it.
	Reviewer bool `json:",omitempty"`

	// CPUWeight is the run's cpu.weight (placement.cpu_weight of its root
	// workflow, run_cpu_weight.go), carried into an execution that has a
	// parent; 0 for none. Activities read the workflow context's
	// (runCPUWeightFrom), which every context of the run is derived from.
	CPUWeight int `json:",omitempty"`

	// CPUTier is the run's CPU tier (run_cpu_weight.go, withRunCPUTier),
	// carried into an execution that has a parent like CPUWeight; "" for
	// none.
	CPUTier string `json:",omitempty"`
}

// DaemonSelectorValue holds a resolved daemon selector for runtime routing.
type DaemonSelectorValue struct {
	ID     string            `json:"id,omitempty"`
	Name   string            `json:"name,omitempty"`
	Type   string            `json:"type,omitempty"` // "local", "cloud", "any"
	Labels map[string]string `json:"labels,omitempty"`
	// Pool names one of the owner's machine pools. The run (or node) is
	// placed on a member once (see NeedsPlacement); exclusive with the rest.
	Pool string `json:"pool,omitempty"`
	// Placed marks the machine a pool placement chose (RunPlacement.selector):
	// the run wakes it, and checks its requirements on it, as a machine of
	// its own rather than the run's inherited one. In-memory only: it is
	// rebuilt from the placement on replay, and a context serialized without
	// it routes to the same machine.
	Placed bool `json:"-"`
	// PlacedPool is the pool a Placed machine is a member of, "" when it is
	// not known. In-memory only, as Placed: a node's preflight reads it to
	// move a node off an unhealthy member (node_preflight.go).
	PlacedPool string `json:"-"`
	// Session marks the chat's pin (session_daemon_id) rather than a
	// selector the workflow or node configures. A pin can go stale while the
	// run lives (its chat moves to the workspace's machine); configured
	// routing cannot.
	Session bool `json:"session,omitempty"`
}

// RouterDecisionMeta holds routing decision metadata for display in the UI.
type RouterDecisionMeta struct {
	Workflow string `json:"workflow"` // Selected workflow ref (e.g., "agent")
	Preset   string `json:"preset"`   // Selected preset (e.g., "code-review")
}

// ExecLoopContext tracks loop execution state at runtime.
type ExecLoopContext struct {
	NodeID    string // The loop node ID (e.g., "agent_loop")
	Iteration int    // Current iteration (0-indexed)
}

// ParentContext tracks parent workflow information for child workflows.
type ParentContext struct {
	WorkflowID string // Parent's workflow ID
	StepPath   string // Which step spawned this child (e.g., "agent_loop")
}

// NewExecutionContext creates a root execution context for a new workflow.
func NewExecutionContext(workflowID, chatID, workflowName, thread string) *ExecutionContext {
	return &ExecutionContext{
		WorkflowID:   workflowID,
		ChatID:       chatID,
		WorkflowName: workflowName,
		Thread:       thread,
		ThreadMode:   model.ThreadModeNew,
	}
}

// WithThreadMode sets the thread mode and optional forked-from thread.
func (ctx *ExecutionContext) WithThreadMode(mode string, forkedFrom string) *ExecutionContext {
	ctx.ThreadMode = mode
	ctx.ForkedFrom = forkedFrom
	return ctx
}

// WithThreadTitle sets the human-readable title for the thread.
func (ctx *ExecutionContext) WithThreadTitle(title string) *ExecutionContext {
	ctx.ThreadTitle = title
	return ctx
}

// WithParent sets the parent workflow context.
func (ctx *ExecutionContext) WithParent(parentWorkflowID, stepPath string) *ExecutionContext {
	ctx.Parent = &ParentContext{
		WorkflowID: parentWorkflowID,
		StepPath:   stepPath,
	}
	return ctx
}

// WithLoop enters iteration of loop nodeID: it sets the loop context and
// extends LoopPath. Called once, on the context ForIteration derived from the
// loop node's own (which carries the enclosing loops' path).
func (ctx *ExecutionContext) WithLoop(nodeID string, iteration int) *ExecutionContext {
	ctx.Loop = &ExecLoopContext{
		NodeID:    nodeID,
		Iteration: iteration,
	}
	step := fmt.Sprintf("%s#%d", nodeID, iteration)
	if ctx.LoopPath == "" {
		ctx.LoopPath = step
	} else {
		ctx.LoopPath += "/" + step
	}
	return ctx
}

// WithProjectPath sets the project path for this execution context.
// When set, all tools and preset loading use this directory.
func (ctx *ExecutionContext) WithProjectPath(projectPath string) *ExecutionContext {
	ctx.ProjectPath = projectPath
	return ctx
}

// WithDaemonSelector sets the daemon selector for this execution context.
// When set, tool execution routes to the specified daemon.
func (ctx *ExecutionContext) WithDaemonSelector(ds *DaemonSelectorValue) *ExecutionContext {
	ctx.DaemonSelector = ds
	return ctx
}

// HasDaemonSelector returns true if this context has a daemon selector set.
func (ctx *ExecutionContext) HasDaemonSelector() bool {
	return ctx.DaemonSelector != nil
}

// ResolveDaemonSelectorProto converts a proto DaemonSelectorProto to a runtime DaemonSelectorValue.
func ResolveDaemonSelectorProto(ds *reliantv1.DaemonSelectorProto) *DaemonSelectorValue {
	if ds == nil {
		return nil
	}
	return &DaemonSelectorValue{
		ID:     ds.GetId(),
		Name:   ds.GetName(),
		Type:   ds.GetType(),
		Labels: ds.GetLabels(),
		Pool:   ds.GetPool(),
	}
}

// NeedsPlacement reports whether this selector is placed once on a machine
// (run_placement.go) rather than routed by as it is: only an explicit pool.
// Labels, alone or beside an id, name or type, keep their v1 meaning — a
// per-call filter on the labels connected daemons advertise — and are never
// placed.
func (ds *DaemonSelectorValue) NeedsPlacement() bool {
	return ds != nil && ds.Pool != ""
}

// ResolveCelDaemonSelector evaluates a CelDaemonSelector and returns a DaemonSelectorValue.
// For literal values, returns directly. For CEL expressions, evaluates against
// the scope of the workflow or node that declares the selector.
func ResolveCelDaemonSelector(cds *reliantv1.CelDaemonSelector, scope *wfcel.NodeResolutionContext) (*DaemonSelectorValue, error) {
	if cds == nil {
		return nil, nil
	}
	switch v := cds.Value.(type) {
	case *reliantv1.CelDaemonSelector_Literal:
		return ResolveDaemonSelectorProto(v.Literal), nil
	case *reliantv1.CelDaemonSelector_Expr:
		result, err := wfcel.EvaluateTemplate(v.Expr, scope)
		if err != nil {
			return nil, fmt.Errorf("evaluating daemon selector expression: %w", err)
		}
		return daemonSelectorFromCELResult(result)
	default:
		return nil, nil
	}
}

// workflowDaemonScope is the scope of a WORKFLOW-level daemon selector,
// evaluated before any node has run: inputs and workflow, with no completed
// nodes and no loop.
func workflowDaemonScope(workflowID, workflowName, chatID string, inputs map[string]interface{}, execCtx *ExecutionContext) *wfcel.NodeResolutionContext {
	return &wfcel.NodeResolutionContext{
		Inputs:   inputs,
		Nodes:    map[string]interface{}{},
		Workflow: workflowContextToTyped(buildWorkflowContext(workflowID, workflowName, chatID, inputs, execCtx)),
	}
}

// daemonSelectorFromCELResult converts a CEL evaluation result to a DaemonSelectorValue.
// Supports string results (shorthand) and map results (structured).
func daemonSelectorFromCELResult(result interface{}) (*DaemonSelectorValue, error) {
	if result == nil {
		return nil, nil
	}
	switch v := result.(type) {
	case string:
		if v == "" {
			return nil, nil
		}
		// String shorthand: known types map to type field, others to name,
		// which resolution tries as an exact machine id first, then as a name
		// (toolexec.DaemonSelector).
		switch v {
		case "local", "cloud", "any":
			return &DaemonSelectorValue{Type: v}, nil
		default:
			return &DaemonSelectorValue{Name: v}, nil
		}
	case map[string]interface{}:
		ds := &DaemonSelectorValue{}
		if id, ok := v["id"].(string); ok {
			ds.ID = id
		}
		if name, ok := v["name"].(string); ok {
			ds.Name = name
		}
		if typ, ok := v["type"].(string); ok {
			ds.Type = typ
		}
		if pool, ok := v["pool"].(string); ok {
			ds.Pool = pool
		}
		if labels, ok := v["labels"].(map[string]interface{}); ok {
			ds.Labels = make(map[string]string)
			for k, lv := range labels {
				if s, ok := lv.(string); ok {
					ds.Labels[k] = s
				}
			}
		}
		return ds, nil
	default:
		return nil, fmt.Errorf("daemon selector CEL expression must return string or map, got %T", result)
	}
}

// ForIteration creates a derived context for a loop iteration.
// When reuseThread is true, all iterations share the parent's thread.
// When reuseThread is false, each iteration gets a unique deterministic thread.
func (ctx *ExecutionContext) ForIteration(iteration int, reuseThread bool) *ExecutionContext {
	child := &ExecutionContext{
		WorkflowID:           ctx.WorkflowID,
		ChatID:               ctx.ChatID,
		WorkflowName:         ctx.WorkflowName,
		ThreadMode:           ctx.ThreadMode,
		ForkedFrom:           ctx.ForkedFrom,
		ParentThread:         ctx.ParentThread,     // Preserve parent thread chain
		ProjectPath:          ctx.ProjectPath,      // Inherit project path (can be overridden by loop's project config)
		DaemonSelector:       ctx.DaemonSelector,   // Inherit daemon selector
		SpawnDepth:           ctx.SpawnDepth,       // Inherit spawn depth (iterations don't increase depth)
		ParentPermission:     ctx.ParentPermission, // Inherit parent permission cap
		Parent:               ctx.Parent,
		ExcludeAmbientMemory: ctx.ExcludeAmbientMemory,
		UserJWT:              ctx.UserJWT, // Reliant provider is JWT-gated; dropping it here would exclude it from availableProviders inside the loop.
		Telemetry:            ctx.Telemetry,
		Reviewer:             ctx.Reviewer, // A loop inside a reviewer session is still the reviewer's.
		CPUWeight:            ctx.CPUWeight,
		CPUTier:              ctx.CPUTier,
		LoopPath:             ctx.LoopPath, // The enclosing loops; WithLoop adds this one.
		Continuation:         ctx.Continuation,
	}

	if reuseThread {
		child.Thread = ctx.Thread
	} else {
		child.Thread = DeterministicThread(ctx.WorkflowID, fmt.Sprintf("%s:iter:%d", ctx.Thread, iteration))
	}

	// Set loop context
	if ctx.Loop != nil {
		child.Loop = &ExecLoopContext{
			NodeID:    ctx.Loop.NodeID,
			Iteration: iteration,
		}
	}

	return child
}

// ForChild creates a derived context for a child workflow/inline execution.
// Thread resolution:
// - mode: inherit → use parent's thread
// - mode: own → new deterministic thread
// - mode: fork → new deterministic thread (caller should copy context from ForkedFrom)
func (ctx *ExecutionContext) ForChild(stepID string, mode string, workflowName string, memo bool) *ExecutionContext {
	child := &ExecutionContext{
		WorkflowID:           ctx.WorkflowID, // Same workflow ID for inline execution
		ChatID:               ctx.ChatID,
		WorkflowName:         workflowName,
		ThreadMode:           mode,
		ParentThread:         ctx.Thread,           // Always track parent's thread for save_message
		ProjectPath:          ctx.ProjectPath,      // Inherit project path (can be overridden by node's project config)
		DaemonSelector:       ctx.DaemonSelector,   // Inherit daemon selector (can be overridden by node's daemon field)
		SpawnDepth:           ctx.SpawnDepth,       // Inherit spawn depth (inline children don't increase depth)
		ParentPermission:     ctx.ParentPermission, // Inherit parent permission cap
		Loop:                 ctx.Loop,             // Inherit loop context
		ExcludeAmbientMemory: ctx.ExcludeAmbientMemory,
		UserJWT:              ctx.UserJWT,   // Reliant provider is JWT-gated; child contexts must carry it.
		Telemetry:            ctx.Telemetry, // An inline child is part of the same run.
		Reviewer:             ctx.Reviewer,  // Nothing below a reviewer session can widen its tools.
		CPUWeight:            ctx.CPUWeight,
		CPUTier:              ctx.CPUTier,
		LoopPath:             ctx.LoopPath, // An inline child runs in its parent's iteration.
		Continuation:         ctx.Continuation,
		Parent: &ParentContext{
			WorkflowID: ctx.WorkflowID,
			StepPath:   stepID,
		},
	}

	// Resolve thread based on mode
	switch mode {
	case model.ThreadModeInherit:
		child.Thread = ctx.Thread
	case model.ThreadModeFork:
		key := fmt.Sprintf("%s:fork:%s", stepID, ctx.Thread)
		if !memo && ctx.Loop != nil {
			key = fmt.Sprintf("%s:fork:%s:iter:%d", stepID, ctx.Thread, ctx.Loop.Iteration)
		}
		child.Thread = DeterministicThread(ctx.WorkflowID, key)
		child.ForkedFrom = ctx.Thread
	case model.ThreadModeNew:
		key := fmt.Sprintf("%s:own", stepID)
		if !memo && ctx.Loop != nil {
			key = fmt.Sprintf("%s:own:iter:%d", stepID, ctx.Loop.Iteration)
		}
		child.Thread = DeterministicThread(ctx.WorkflowID, key)
	default:
		// Default to inherit
		child.Thread = ctx.Thread
	}

	return child
}

// ForChildWorkflow creates a context for a spawned child workflow (separate workflow ID).
func (ctx *ExecutionContext) ForChildWorkflow(childWorkflowID, stepID string, mode string, workflowName string, memo bool) *ExecutionContext {
	child := ctx.ForChild(stepID, mode, workflowName, memo)
	child.WorkflowID = childWorkflowID
	child.Parent = &ParentContext{
		WorkflowID: ctx.WorkflowID,
		StepPath:   stepID,
	}
	return child
}

// IsInLoop returns true if this context is executing inside a loop.
func (ctx *ExecutionContext) IsInLoop() bool {
	return ctx.Loop != nil
}

// IsChildWorkflow returns true if this is a child workflow (has a parent).
func (ctx *ExecutionContext) IsChildWorkflow() bool {
	return ctx.Parent != nil
}

// HasProjectPath returns true if this context has a project path set.
func (ctx *ExecutionContext) HasProjectPath() bool {
	return ctx.ProjectPath != ""
}

// Clone creates a deep copy of the execution context.
func (ctx *ExecutionContext) Clone() *ExecutionContext {
	clone := &ExecutionContext{
		WorkflowID:           ctx.WorkflowID,
		ChatID:               ctx.ChatID,
		WorkflowName:         ctx.WorkflowName,
		RunID:                ctx.RunID,
		Thread:               ctx.Thread,
		ThreadMode:           ctx.ThreadMode,
		ThreadTitle:          ctx.ThreadTitle,
		ForkedFrom:           ctx.ForkedFrom,
		ParentThread:         ctx.ParentThread,
		ProjectPath:          ctx.ProjectPath,
		DaemonSelector:       ctx.DaemonSelector,
		WorkflowPlacement:    ctx.WorkflowPlacement,
		UserJWT:              ctx.UserJWT, // Reliant provider is JWT-gated; cloned contexts must carry it.
		CatalogPin:           ctx.CatalogPin,
		ExcludeAmbientMemory: ctx.ExcludeAmbientMemory,
		Telemetry:            ctx.Telemetry,
		Reviewer:             ctx.Reviewer,
		LoopPath:             ctx.LoopPath,
		CPUWeight:            ctx.CPUWeight,
		CPUTier:              ctx.CPUTier,
		NodeExecutions:       ctx.NodeExecutions, // Shared: a clone counts into the root's.
		Continuation:         ctx.Continuation,
	}

	if ctx.Loop != nil {
		clone.Loop = &ExecLoopContext{
			NodeID:    ctx.Loop.NodeID,
			Iteration: ctx.Loop.Iteration,
		}
	}

	if ctx.Parent != nil {
		clone.Parent = &ParentContext{
			WorkflowID: ctx.Parent.WorkflowID,
			StepPath:   ctx.Parent.StepPath,
		}
	}

	return clone
}
