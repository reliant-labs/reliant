// Copyright (c) 2025 Reliant Labs

// Workflow and preset resolution for the start path.
//
// These were ChatService methods. They moved here because a scheduled trigger
// fires on the worker, which does not import the handlers under internal/handlers — so the
// code that resolves, builds and validates a run's inputs has to live in a
// package both tiers can reach. The behavior is unchanged; the one real
// difference is that the owner's userID is now an explicit argument everywhere
// (validateWorkflowInputs used to read auth.MustGetUserID off the request
// context, which cannot work on the worker).
package launch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/preset"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// ValidateWorkflowParamStructure rejects dotted param keys, which silently
// never reach the workflow: inputs are nested objects, so "agent.model" is a
// top-level key named "agent.model" rather than a path into "agent". The
// refusal is an svcerr.InvalidArgument naming the key.
func ValidateWorkflowParamStructure(params map[string]*structpb.Value) error {
	for key, value := range params {
		if key == "__reset_keys" {
			return svcerr.InvalidArgument("__reset_keys is reserved for runtime reset metadata")
		}
		if strings.Contains(key, ".") {
			return svcerr.InvalidArgument(fmt.Sprintf("workflow_params contains dotted key %q; use nested objects instead (for example {\"agent\": {\"model\": ...}})", key))
		}
		if err := validateWorkflowParamKeyPath(key, value); err != nil {
			return err
		}
	}
	return nil
}

func validateWorkflowParamKeyPath(keyPath string, value *structpb.Value) error {
	if value == nil {
		return nil
	}
	structValue, ok := value.AsInterface().(map[string]interface{})
	if !ok {
		return nil
	}
	for nestedKey, nestedValue := range structValue {
		nestedPath := nestedKey
		if keyPath != "" {
			nestedPath = keyPath + "." + nestedKey
		}
		if strings.Contains(nestedKey, ".") {
			return svcerr.InvalidArgument(fmt.Sprintf("workflow_params contains dotted key %q; use nested objects instead (for example {\"agent\": {\"model\": ...}})", nestedPath))
		}
		nestedProtoValue, err := structpb.NewValue(nestedValue)
		if err != nil {
			continue
		}
		if err := validateWorkflowParamKeyPath(nestedPath, nestedProtoValue); err != nil {
			return err
		}
	}
	return nil
}

// ResolveDefaultWorkflow resolves the workflow to use when not explicitly provided.
// Priority: request > user setting > system default (builtin://agent)
func (l *Launcher) ResolveDefaultWorkflow(ctx context.Context, userID string, reqWorkflow string) string {
	// Priority 1: Explicit request
	if reqWorkflow != "" {
		return reqWorkflow
	}

	// Priority 2: User default setting
	if setting, err := l.repo.GetSetting(ctx, userID, nil, "config.default_workflow"); err == nil && setting.Value != "" {
		return setting.Value
	}

	// Priority 3: System default
	return workflow.DefaultWorkflow
}

// ProvidesWorkflow reports, per machine, whether a launch of spec by an event
// of kind would find its definitions there: a run reads its workflow, every
// workflow and preset that one reaches, and the presets selected for the chat
// from its own machine's synced catalog, so the launch refuses a machine that is
// missing any of them. These are the launch's own checks (validateWorkflowTree,
// applyPresets), for a builtin too: what a builtin reaches can be the project's.
// nil when every machine provides them: a published version is stored with its
// presets.
//
// Only a verdict on the definitions counts against a machine. A failed read says
// nothing about it: the machine stays eligible, and the launch reads again and
// reports what it finds.
func (l *Launcher) ProvidesWorkflow(ctx context.Context, kind core.TriggerEventKind, spec Spec) func(ctx context.Context, daemonID string) bool {
	if db.IsPublishedPin(spec.CatalogPin) {
		return nil
	}
	userID, projectID := spec.OwnerUserID, spec.ProjectID
	name := l.ResolveDefaultWorkflow(ctx, userID, spec.Workflow)
	projectFirst := core.ChatOriginOf(kind) == core.ChatOriginAutomation
	l = l.forOneLaunch() // what every machine shares is read once
	return func(ctx context.Context, daemonID string) bool {
		err := l.validateWorkflowTree(ctx, userID, name, projectID, daemonID, spec.CatalogPin, Event{Kind: kind}, projectFirst)
		if err == nil {
			_, err = l.applyPresets(ctx, userID, projectID, daemonID, spec.CatalogPin, map[string]interface{}{}, spec.Presets)
		}
		var refused *ValidationError
		return !errors.As(err, &refused)
	}
}

// BuildWorkflowInputs constructs a run's inputs from presets, the send's params
// and the workflow's schema defaults, with no stored chat selection under the
// send. Order: presets (base), then params (override), then schema defaults for
// anything still missing. A chat's own runs go through BuildChatWorkflowInputs.
func (l *Launcher) BuildWorkflowInputs(
	ctx context.Context,
	userID string,
	checkout Checkout,
	projectID string,
	workflowName string,
	selectedPresets map[string]string,
	userParams map[string]*structpb.Value,
) (map[string]interface{}, error) {
	return l.buildWorkflowInputs(ctx, Scope{UserID: userID, ProjectID: projectID}, checkout, workflowName, selectedPresets, nil, paramValues(userParams))
}

// BuildChatWorkflowInputs is BuildWorkflowInputs for a chat's run, with the
// chat's stored selection layered between the presets and the send's params:
// presets -> chat selection -> this send -> schema defaults.
//
// The selection is what the composer chose and the server kept, so a run built
// from a send that carries no params (another device, a restart, a branch, an
// API message) still runs the model and mode the chat was set to.
//
// A selected preset that does not resolve (not synced on the chat's machine,
// or not parseable) is an error, never a run on schema defaults without it.
func (l *Launcher) BuildChatWorkflowInputs(
	ctx context.Context,
	userID string,
	chat *db.Chat,
	workflowName string,
	selectedPresets map[string]string,
	userParams map[string]*structpb.Value,
) (map[string]interface{}, error) {
	return l.buildChatWorkflowInputs(ctx, userID, chat, workflowName, selectedPresets, paramValues(userParams))
}

func (l *Launcher) buildChatWorkflowInputs(
	ctx context.Context,
	userID string,
	chat *db.Chat,
	workflowName string,
	selectedPresets map[string]string,
	send map[string]interface{},
) (map[string]interface{}, error) {
	return l.buildChatWorkflowInputsAt(ctx, userID, chat, workflowName, "", selectedPresets, send)
}

// buildChatWorkflowInputsAt is buildChatWorkflowInputs against the catalog
// snapshot pin ("" for the live catalog).
func (l *Launcher) buildChatWorkflowInputsAt(
	ctx context.Context,
	userID string,
	chat *db.Chat,
	workflowName, pin string,
	selectedPresets map[string]string,
	send map[string]interface{},
) (map[string]interface{}, error) {
	inputs, err := l.buildWorkflowInputs(ctx, chatScopeAt(userID, chat, workflowName, pin), l.GetEffectiveCheckout(ctx, chat), workflowName,
		selectedPresets, l.ChatSelectionParams(ctx, chat.ID, workflowName), send)
	if err != nil {
		return nil, err
	}
	l.injectProviderPolicy(ctx, userID, chat, inputs)
	applyChatModeFloor(ctx, chat, inputs)
	return inputs, nil
}

// ChatSelectionParams is the chat's stored selection params for workflowName,
// nil when it has none, was made for another workflow, or cannot be read. A
// failed read must not fail the send: the run then builds from presets and the
// send, which is what every send did before the selection existed.
func (l *Launcher) ChatSelectionParams(ctx context.Context, chatID, workflowName string) map[string]interface{} {
	if chatID == "" {
		return nil
	}
	sel, err := l.selections.GetChatSelection(ctx, chatID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read the chat's selection; building the run without it", "chatID", chatID, "error", err)
		return nil
	}
	if sel == nil || sel.WorkflowName != workflowName || len(sel.Params) == 0 {
		return nil
	}
	return sel.Params
}

// SelectionPatch is a request's params as the patch to store on the chat's
// selection: plain values, engine-injected keys dropped, model selectors
// normalized to {id, ...} the way a run's inputs are, so the composer reads
// back the shape it sends.
func (l *Launcher) SelectionPatch(ctx context.Context, userID, projectID, workflowName string, params map[string]*structpb.Value) map[string]interface{} {
	patch := make(map[string]interface{}, len(params))
	for key, value := range paramValues(params) {
		if workflow.RuntimeInjectedInputs[key] {
			continue
		}
		patch[key] = value
	}
	if len(patch) > 0 {
		if protoInputs := l.LoadWorkflowInputsForBuild(ctx, userID, workflowName, projectID); len(protoInputs) > 0 {
			NormalizeModelInputs(patch, protoInputs)
		}
	}
	return patch
}

// paramValues is a request's params as plain values.
func paramValues(params map[string]*structpb.Value) map[string]interface{} {
	out := make(map[string]interface{}, len(params))
	for key, value := range params {
		out[key] = value.AsInterface()
	}
	return out
}

// buildWorkflowInputs is the one precedence function: presets, then the chat's
// selection, then the send, then schema defaults. The selection and the send
// combine first, the send replacing the selection key by key and whole (a model
// selector is a value, not a bag of fields to merge), and only then go over the
// presets, which is where a group's params merge with the preset's. scope
// says where the presets and the workflow's input schema are read from: the
// run's machine's synced catalog (scope.DaemonID), or the union of every
// machine's when it is empty, and with which precedence (see chatScope). A
// selected preset that does not resolve there fails the build (applyPresets).
func (l *Launcher) buildWorkflowInputs(
	ctx context.Context,
	scope Scope,
	checkout Checkout,
	workflowName string,
	selectedPresets map[string]string,
	selection map[string]interface{},
	send map[string]interface{},
) (map[string]interface{}, error) {
	userID, projectID := scope.UserID, scope.ProjectID
	initialData := make(map[string]interface{})

	userParamKeys := make([]string, 0, len(send))
	for k := range send {
		userParamKeys = append(userParamKeys, k)
	}
	logging.DebugContext(ctx, "[buildWorkflowInputs] Starting", "workflow", workflowName, "selectedPresets", selectedPresets, "userParamKeys", userParamKeys, "selectionKeys", len(selection))
	if len(selectedPresets) > 0 {
		var err error
		if initialData, err = l.applyPresets(ctx, userID, projectID, scope.DaemonID, scope.CatalogPin, initialData, selectedPresets); err != nil {
			return nil, err
		}
	} else {
		logging.DebugContext(ctx, "[buildWorkflowInputs] No presets selected")
	}

	// The chat's selection and the send's params override preset values.
	// Params must use nested structure (e.g., {"agent": {"model": "..."}}).
	// Flat keys like "agent.model" are rejected by validation.
	layered := make(map[string]interface{}, len(selection)+len(send))
	for key, value := range selection {
		layered[key] = value
	}
	for key, value := range send {
		// Null removes the stored override, exposing the preset/schema baseline.
		// Omission is deliberately different: it retains the stored selection.
		if value == nil {
			delete(layered, key)
		} else {
			layered[key] = value
		}
	}
	for key, v := range layered {
		// An engine-injected input is the engine's to set: validation skips
		// these keys precisely because the engine writes them, so taking one
		// from a request would let a client claim a session daemon, a trigger
		// event, or that nobody is watching its run.
		if workflow.RuntimeInjectedInputs[key] {
			logging.WarnContext(ctx, "[buildWorkflowInputs] Ignoring a client param that names an engine-injected input", "key", key)
			continue
		}

		// If value is a map, merge it with existing group map.
		if mapVal, ok := v.(map[string]interface{}); ok {
			if existing, ok := initialData[key].(map[string]interface{}); ok {
				for nestedKey, nestedValue := range mapVal {
					existing[nestedKey] = nestedValue
				}
			} else {
				initialData[key] = cloneMap(mapVal)
			}
		} else {
			initialData[key] = v
		}
	}

	// Apply workflow schema defaults (e.g. model: { id: gpt-4o }) so validation and execution
	// see the same inputs the workflow defines. Required inputs without defaults remain absent
	// so ValidateChatWorkflowInputs can reject missing required params before a chat starts.
	protoInputs := l.loadWorkflowInputs(ctx, scope, workflowName)
	if len(protoInputs) > 0 {
		initialData = v2.ApplyDefaults(initialData, protoInputs)
	}
	for key, value := range send {
		if value == nil && initialData[key] == nil && !workflow.RuntimeInjectedInputs[key] {
			return nil, svcerr.FailedPrecondition(fmt.Sprintf("Cannot reset %q: this workflow has no default value for it. Choose an explicit value instead.", key))
		}
	}

	// Normalize model inputs: convert any remaining string model values to {id: string} objects.
	// This is the ONE place where string-to-object conversion happens — at the gRPC ingestion boundary.
	// Everything downstream rejects strings.
	if len(protoInputs) > 0 {
		NormalizeModelInputs(initialData, protoInputs)
		coerceSingleValuesToLists(ctx, workflowName, initialData, protoInputs)
	}

	logging.DebugContext(ctx, "[buildWorkflowInputs] Final resolved", "tools", initialData["tools"])

	// Add project_path to workflow inputs so spawned workflows can load presets
	// This flows through: workflow.go -> StepExecutor -> executeSpawnInline -> InlineWorkflowExecutor
	// It is also workflow.path; worktree_path and worktree_branch are
	// workflow.worktree_path and workflow.branch (runtime addScopeEnvironment).
	if checkout.Path != "" {
		initialData["project_path"] = checkout.Path
	}
	if checkout.WorktreePath != "" {
		initialData["worktree_path"] = checkout.WorktreePath
		initialData["worktree_branch"] = checkout.Branch
	}

	return initialData, nil
}

// applyPresets applies each selected preset's params onto data, in place of
// the map it returns. Project presets come from daemonID's catalog (see
// buildWorkflowInputs).
//
// A selected preset that does not resolve fails closed: running on schema
// defaults would silently drop the tools, prompt and provider policy the
// preset was chosen for. With machine-scoped catalogs that is a real case,
// not a typo: a preset synced only by another machine is not this run's.
func (l *Launcher) applyPresets(ctx context.Context, userID, projectID, daemonID, pin string, data map[string]interface{}, selectedPresets map[string]string) (map[string]interface{}, error) {
	loadPreset := l.createDBPresetLoaderFull(ctx, userID, projectID, daemonID, pin)
	groups := make([]string, 0, len(selectedPresets))
	for groupName := range selectedPresets {
		groups = append(groups, groupName)
	}
	sort.Strings(groups)
	for _, groupName := range groups {
		presetName := selectedPresets[groupName]
		if presetName == "" {
			continue
		}
		p, err := loadPreset(presetName)
		if err != nil {
			return nil, presetUnavailable(groupName, presetName, daemonID, err)
		}
		data = preset.ApplyToInputs(p, data, groupName)
		logging.DebugContext(ctx, "[buildWorkflowInputs] Applied preset", "preset", presetName, "group", groupName, "tools_after_preset", data["tools"])
	}
	return data, nil
}

// presetUnavailable is the error for a selected preset that did not resolve:
// a store failure is internal, anything else (not found, not parseable) a
// precondition the person can fix by syncing the preset or choosing another.
func presetUnavailable(group, name, daemonID string, err error) error {
	var store *workflowsource.StoreError
	if errors.As(err, &store) {
		return &InternalError{Reason: "failed to read the project's presets", Err: err}
	}
	where := "this project"
	if daemonID != "" {
		where = "the machine this chat runs on"
	}
	return &ValidationError{
		Kind:   ValidationFailedPrecondition,
		Reason: fmt.Sprintf("the selected %s preset %q is not available on %s; sync it there or choose another preset", group, name, where),
		Err:    err,
	}
}

// cloneMap copies a param map one level deep, so the group-merge above writes
// into the run's inputs and never into the stored selection it came from.
func cloneMap(in map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// BuildStateUpdateForActiveWorkflow builds the update to signal onto a chat's
// already-running workflow: exactly the keys the request sent, normalized — and
// a preset's own params underneath them only when the request CHANGED the
// chat's presets (changedPresets non-empty).
//
// It is an edit, not a launch. A key the client did not send is unchanged to
// the run, never "fill from preset and schema default": the old expansion
// turned a Mode toggle into a reset of the live run's model to the preset's
// tier, and a sub-agent's edit into an overwrite of its tools and skills with
// the root's preset.
//
// The runtime replaces a signalled key whole, so a value here is the key's
// complete new value.
func (l *Launcher) BuildStateUpdateForActiveWorkflow(
	ctx context.Context,
	userID string,
	chat *db.Chat,
	workflowName string,
	changedPresets map[string]string,
	requestParams map[string]*structpb.Value,
) (map[string]interface{}, error) {
	if chat == nil {
		return map[string]interface{}{}, nil
	}
	update := make(map[string]interface{})
	if len(changedPresets) > 0 {
		var err error
		if update, err = l.applyPresets(ctx, userID, chat.ProjectID, RunMachine(chat), "", update, changedPresets); err != nil {
			return nil, err
		}
	}
	for key, value := range paramValues(requestParams) {
		if workflow.RuntimeInjectedInputs[key] {
			logging.WarnContext(ctx, "[buildStateUpdate] Ignoring a client param that names an engine-injected input", "key", key)
			continue
		}
		update[key] = value
	}
	// Resolve deletion sentinels separately from the raw selection patch. A live
	// run needs a concrete value; nil is not a request to reapply its defaults.
	if err := l.ResolveInputResets(ctx, userID, chat, workflowName, chat.SelectedPresets, update); err != nil {
		return nil, err
	}
	if protoInputs := l.loadWorkflowInputs(ctx, chatScope(userID, chat, workflowName), workflowName); len(protoInputs) > 0 {
		NormalizeModelInputs(update, protoInputs)
		coerceSingleValuesToLists(ctx, workflowName, update, protoInputs)
	}
	// A mode a later message sends is held to the org's floor too.
	applyChatModeFloor(ctx, chat, update)
	return update, nil
}

// coerceSingleValuesToLists is the launch boundary's one reading of a single
// value as a list (validation.CoerceSingleToList): `repos=acme/web` from
// `reliant workflow run -i`, start_run or a hand-written client becomes
// [acme/web] for a list-of-repositories input, instead of a refused start.
// Each wrap is logged, so a caller sending the wrong shape is visible without
// failing anyone's run over it.
func coerceSingleValuesToLists(ctx context.Context, workflowName string, inputs map[string]interface{}, protoInputs map[string]*reliantv1.Input) {
	for _, c := range validation.CoerceSingleToList(inputs, protoInputs, nil) {
		logging.InfoContext(ctx, "Coerced a single workflow input value to a one-item list",
			"workflow", workflowName, "input", c.Input, "item_type", c.Type)
	}
}

// ValidateStateUpdate validates what a run would hold after update lands: the
// chat's presets, its selection and the update over them, with schema defaults.
// The update alone cannot be validated — a required input the chat set earlier
// is not in it — so the signal carries the delta and the check the whole.
func (l *Launcher) ValidateStateUpdate(ctx context.Context, userID string, chat *db.Chat, workflowName string, presets map[string]string, update map[string]interface{}) []error {
	effective, err := l.buildChatWorkflowInputs(ctx, userID, chat, workflowName, presets, update)
	if err != nil {
		return []error{err}
	}
	return l.ValidateChatWorkflowInputs(ctx, userID, chat, workflowName, effective)
}

// LoadWorkflowInputsForBuild loads workflow input schemas as proto types for ApplyDefaults.
// It resolves the workflow as a run does (workflowsource), except that the
// user's own workflow of that name counts complete or not: defaults are read
// for whatever they are about to start.
func (l *Launcher) LoadWorkflowInputsForBuild(ctx context.Context, userID, workflowName, projectID string) map[string]*reliantv1.Input {
	return l.loadWorkflowInputs(ctx, Scope{UserID: userID, ProjectID: projectID, draftRoot: workflowName, draftOptional: true}, workflowName)
}

// chatScope is the scope chat's runs resolve workflowName in, exactly as the
// run's own load resolves it (the runtime's LoadWorkflow): the machine the
// chat is pinned to (RunMachine), an automation's precedence for a run its
// trigger started (project first), and an unfinished draft only for a
// builder test run's root. So a run's input schema, defaults and validation
// come from the definition that runs.
//
// It used to read the user's draft of that name even when the run would not
// (any draft, complete or not, ahead of the project's): admission then
// checked the inputs against one definition and the run executed another,
// which failed at its first step on inputs admission had passed.
func chatScope(userID string, chat *db.Chat, workflowName string) Scope {
	return chatScopeAt(userID, chat, workflowName, "")
}

// chatScopeAt is chatScope against the catalog snapshot pin ("" for live).
func chatScopeAt(userID string, chat *db.Chat, workflowName, pin string) Scope {
	scope := Scope{UserID: userID, DaemonID: RunMachine(chat), CatalogPin: pin}
	if chat != nil {
		scope.ProjectID = chat.ProjectID
		scope.ProjectFirst = AutomationPrecedence(chat)
		if chat.LaunchKind == string(core.TriggerEventKindBuilderTest) {
			scope.draftRoot = workflowName
		}
	}
	return scope
}

// AutomationPrecedence reports whether chat's runs resolve workflows with an
// automation's precedence (Scope.ProjectFirst): a stored trigger started it.
// Read from the chat's origin, written once at launch: deleting the trigger
// clears the chat's trigger id (ON DELETE SET NULL) but not its origin, so a
// running or paused automation keeps loading the project's definitions.
func AutomationPrecedence(chat *db.Chat) bool {
	return chat != nil && chat.Origin == core.ChatOriginAutomation
}

func (l *Launcher) loadWorkflowInputs(ctx context.Context, scope Scope, workflowName string) map[string]*reliantv1.Input {
	resolved, err := workflowsource.Resolve(ctx, l.workflowReads(), scope.sourceOptions(), workflowName)
	if err != nil {
		logging.WarnContext(ctx, "Could not load workflow inputs for build", "workflow", workflowName, "error", err)
		return nil
	}
	return resolved.Workflow.GetInputs()
}

// ValidateChatWorkflowInputs loads a workflow and validates the provided inputs against its schema.
// Returns validation errors if inputs are missing or invalid, nil if valid.
// This enables early validation (400 error) before starting the workflow.
//
// userID is the OWNER of the run, passed explicitly. It used to be read from
// the request context, which a scheduled fire on the worker does not have.
//
// chat decides where the definition is read from and with which precedence
// (chatScope): its machine's catalog, project first for an automation's run,
// as its runs read it.
//
// It is a person's send: model inputs are checked in the chat's accounts and
// org policy as a person's run uses them (AccountScope), and a model the
// org's policy refuses where the send moves it onto an allowed provider
// (SubstituteUnservableModels) is left to that move.
func (l *Launcher) ValidateChatWorkflowInputs(ctx context.Context, userID string, chat *db.Chat, workflowName string, inputs map[string]interface{}) []error {
	return l.validateChatWorkflowInputsAt(ctx, userID, chat, AccountScope(userID, chat), workflowName, "", inputs, true)
}

// validateChatWorkflowInputsAt is ValidateChatWorkflowInputs against the
// catalog snapshot pin ("" for the live catalog), with model inputs checked
// in accounts, the scope of the run (AccountScope, launchAccountScope). A
// model input the org's policy refuses is a *PolicyRefusedError, unless send
// and the send moves it onto a provider the policy allows.
func (l *Launcher) validateChatWorkflowInputsAt(ctx context.Context, userID string, chat *db.Chat, accounts drivers.Scope, workflowName, pin string, inputs map[string]interface{}, send bool) []error {
	// Validate against the definition that will run: the one workflowsource
	// resolves in the chat's scope.
	//
	// A workflow that does not resolve fails the validation: passing inputs
	// nobody checked is how a run was admitted and then failed at its first
	// step on them.
	resolved, err := workflowsource.Resolve(ctx, l.workflowReads(), chatScopeAt(userID, chat, workflowName, pin).sourceOptions(), workflowName)
	if err != nil {
		var storeErr *workflowsource.StoreError
		if errors.As(err, &storeErr) {
			return []error{&WorkflowLookupError{Err: fmt.Errorf("failed to look up workflow '%s' to validate its inputs: %w", workflowName, err)}}
		}
		return []error{fmt.Errorf("workflow '%s': %w", workflowName, err)}
	}
	wf := resolved.Workflow

	// Filter out runtime-injected inputs before validation
	// These are internal values that shouldn't be validated against the workflow schema
	filteredInputs := make(map[string]interface{})
	for key, value := range inputs {
		if !workflow.RuntimeInjectedInputs[key] {
			filteredInputs[key] = value
		}
	}

	// Apply explicit defaults before validation so optional schema defaults are included.
	// Required inputs without defaults intentionally remain absent and are rejected below.
	// The schema is the workflow just resolved: LoadWorkflowInputsForBuild would
	// resolve the same ref with the same options a second time.
	protoInputs := wf.GetInputs()
	inputsWithDefaults := v2.ApplyDefaults(filteredInputs, protoInputs)

	// Filter again after ApplyDefaults to ensure runtime-injected inputs aren't reintroduced
	// (ApplyDefaults should not add them, but this is a safety measure)
	finalInputs := make(map[string]interface{})
	for key, value := range inputsWithDefaults {
		if !workflow.RuntimeInjectedInputs[key] {
			finalInputs[key] = value
		}
	}

	// Normalize model inputs: convert any remaining string model values to {id: string} objects
	// before validation. This mirrors the normalization in BuildWorkflowInputs.
	if protoInputs != nil {
		NormalizeModelInputs(filteredInputs, protoInputs)
		NormalizeModelInputs(finalInputs, protoInputs)
		// Admission accepts what the run will: the runtime wraps a single
		// valid item for a list input too (validation.CoerceSingleToList).
		validation.CoerceSingleToList(finalInputs, protoInputs, nil)
	}

	// Validate inputs against schema
	var errs []error
	if result := validation.ValidateInputs(wf, finalInputs); result.HasErrors() {
		errs = append(errs, result.AsError())
	}

	// Validate model inputs: an unknown model, a malformed selector or a user
	// with no provider at all is a bad input and is rejected here.
	//
	// A model no connected provider can serve right now is NOT: availability
	// is a property of the user's providers at call time, not of the input,
	// and it changes on its own (a provider recovers, the user reconnects).
	// Rejecting it refused the user's message outright — prod chat 66a045ce,
	// pinned to gpt-5.6-sol@codex after its owner disconnected Codex, had
	// "continue" answered with "invalid_argument: ... none of required
	// providers [codex] available". A send first moves such a model onto a
	// connected provider (SubstituteUnservableModels); whatever remains is
	// left to the run, whose resolution fails it terminally with the
	// explained error in the chat (models.ProviderUnavailableError.Explain).
	modelSelectors := ExtractModelSelectors(finalInputs, wf.GetInputs(), "")
	for inputPath, selector := range modelSelectors {
		if err := drivers.ValidateModelSelector(ctx, accounts, selector); err != nil {
			if errors.Is(err, drivererrors.ErrNoServableProvider) {
				logging.InfoContext(ctx, "Model input has no servable provider now; leaving it to the run to explain",
					"input", inputPath, "workflow", workflowName, "reason", err.Error())
				continue
			}
			if refusal, ok := orgpolicy.RefusalOf(err); ok {
				if send && l.policyAllowsSubstitute(ctx, accounts, selector) {
					logging.InfoContext(ctx, "Model input is refused by the org's policy; the send moves it onto an allowed provider",
						"input", inputPath, "workflow", workflowName, "orgID", accounts.OrgID, "reason", refusal.Reason)
					continue
				}
				errs = append(errs, &PolicyRefusedError{Input: inputPath, Refusal: refusal})
				continue
			}
			errs = append(errs, fmt.Errorf("input '%s': %w", inputPath, err))
		}
	}

	return errs
}

// ModelSubstitution is one model input a send moved off a provider that
// cannot serve the user (see SubstituteUnservableModels).
type ModelSubstitution struct {
	// Input is the input's path, e.g. "model" or "<group>.model".
	Input string
	drivers.ModelSubstitution
}

// SubstituteUnservableModels applies the send-time model policy to the inputs
// a send is about to hand a run, in place: every model input naming a model
// none of the user's servable providers can serve is replaced by what those
// providers offer in its place — the same model on another provider, else the
// same tier (drivers.SubstituteUnservableModel). It returns one substitution
// per replaced input, whose Notice the caller must show in the chat: the
// switch is the user's to see, never silent.
//
// Only sends call this. A run that meets an unservable pin on its own (a
// trigger, a sub-agent, a resumed step) is not rerouted; it fails with the
// explained error, because no user is there to be told.
func (l *Launcher) SubstituteUnservableModels(ctx context.Context, userID string, chat *db.Chat, workflowName string, inputs map[string]interface{}) []ModelSubstitution {
	if len(inputs) == 0 {
		return nil
	}
	resolved, err := workflowsource.Resolve(ctx, l.workflowReads(), chatScope(userID, chat, workflowName).sourceOptions(), workflowName)
	if err != nil {
		return nil
	}
	available, err := drivers.LookupAvailableDrivers(ctx, AccountScope(userID, chat))
	if err != nil {
		// Validation reports the failed settings read.
		return nil
	}
	return substituteModelInputs(inputs, resolved.Workflow.GetInputs(), available, "")
}

// substituteModelInputs walks inputs against their schema, as
// ExtractModelSelectors does, replacing each unservable model selector in the
// map that holds it so the caller's inputs carry the replacement.
func substituteModelInputs(inputs map[string]interface{}, schemas map[string]*reliantv1.Input, available models.AvailableDrivers, prefix string) []ModelSubstitution {
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	sort.Strings(names)

	var out []ModelSubstitution
	for _, name := range names {
		schema := schemas[name]
		if schema == nil {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		switch model.GetInputType(schema) {
		case "model":
			value, ok := inputs[name]
			if !ok || value == nil {
				continue
			}
			if sub, ok := drivers.SubstituteUnservableModel(value, available); ok {
				inputs[name] = sub.Selector
				out = append(out, ModelSubstitution{Input: path, ModelSubstitution: sub})
			}
		case "group":
			if group, ok := inputs[name].(map[string]interface{}); ok {
				out = append(out, substituteModelInputs(group, model.GetGroupInputs(schema), available, path)...)
			}
		}
	}
	return out
}

// LoadWorkflowForValidation loads a builtin or project workflow by ref — not
// one of the user's own — resolved by the one rule (workflowref).
func (l *Launcher) LoadWorkflowForValidation(ctx context.Context, workflowName, projectID string) (*reliantv1.Workflow, error) {
	resolved, err := workflowsource.Resolve(ctx, l.workflowReads(), workflowsource.Options{ProjectID: projectID}, workflowName)
	if err != nil {
		return nil, fmt.Errorf("workflow '%s': %w", workflowName, err)
	}
	return resolved.Workflow, nil
}

// WorkflowLookupError marks a failure to READ a workflow, as opposed to a
// workflow that is absent or malformed. The first is a store problem and
// retryable; only the second can never launch. It is an Internal, with Err the
// withheld cause.
type WorkflowLookupError struct{ Err error }

func (e *WorkflowLookupError) Error() string { return e.Err.Error() }
func (e *WorkflowLookupError) Unwrap() error {
	return svcerr.WithCause(svcerr.Internal("failed to look up workflow"), e.Err)
}

// draftRootFor names the workflow whose saved draft may run without being
// marked complete: the root of a builder test run, and nothing else. A test run
// runs what the builder just saved, which is the point of Run; every other
// launch, and every workflow nested under the root, still needs a complete one.
func draftRootFor(ev Event, workflowName string) string {
	if ev.Kind == core.TriggerEventKindBuilderTest {
		return workflowName
	}
	return ""
}

// ResolveRunWorkflow loads the workflow a run of workflowName by userID in
// projectID executes, exactly as run start resolves it: builtin:// from the
// embedded catalog, else the owner's COMPLETE workflow of that slug, else the
// project's synced workflow. A draft that is not marked complete is a
// *db.WorkflowDraftNotRunnableError; a store failure is a
// *WorkflowLookupError (retryable); anything else means the workflow does
// not resolve.
//
// It is what a trigger reads its declaration from, so an activation fires
// against the same definition the run it starts will execute.
//
// It resolves with an interactive run's precedence (the owner's own workflow
// first): a manual run and its replay preview. An automation's resolution
// says so with ResolveRunWorkflowOn and Scope.ProjectFirst.
func ResolveRunWorkflow(ctx context.Context, repo WorkflowResolver, userID, workflowName, projectID string) (*reliantv1.Workflow, error) {
	return resolveRunWorkflow(ctx, repo, Scope{UserID: userID, ProjectID: projectID}, workflowName)
}

// ResolveRunWorkflowOn is ResolveRunWorkflow in an explicit scope: a machine,
// and the precedence (an automation's is Scope.ProjectFirst).
func ResolveRunWorkflowOn(ctx context.Context, repo WorkflowResolver, scope Scope, workflowName string) (*reliantv1.Workflow, error) {
	return resolveRunWorkflow(ctx, repo, scope, workflowName)
}

// A trigger's resolution on its target machine reads that machine's catalog
// and, on a miss, the diagnostic naming where the workflow is provided.
var (
	_ workflowsource.MachineStore      = WorkflowResolver(nil)
	_ workflowsource.SourceDiagnostics = WorkflowResolver(nil)
)

// Scope is where a ref resolves: whose workflows, in which project, and on
// which machine. DaemonID set resolves against that machine's own synced
// catalog (workflowsource.Options.DaemonID); empty, against the union of
// every machine's.
//
// ProjectFirst is an automation's precedence: a name resolves to the
// project's workflow before the owner's own account workflow of that name
// (workflowsource.Options.ProjectFirst), so an account draft can never
// silently replace what a trigger runs. Every run a trigger starts resolves
// this way, at admission and in the runtime.
type Scope struct {
	UserID, ProjectID, DaemonID string
	ProjectFirst                bool
	// CatalogPin resolves against a catalog snapshot (catalogpin.Service.PinProjectCatalog)
	// instead of the live one: the catalog a trigger's firing was decided
	// against, so its admission reads exactly what it recorded and runs.
	CatalogPin string
	draftRoot  string
	// draftOptional: see workflowsource.Options.DraftRootOptional.
	draftOptional bool
}

// ResolveValidatedRunWorkflowOn is ResolveValidatedRunWorkflow for a run that
// executes on one machine: the workflow, its children and its presets are
// read from what that machine synced. A trigger targets a machine, so its
// activation resolves here: a workflow only another machine provides is a
// verdict naming that machine and the file's path.
func ResolveValidatedRunWorkflowOn(ctx context.Context, repo WorkflowResolver, scope Scope, workflowName string) (*reliantv1.Workflow, error) {
	wf, err := resolveRunWorkflow(ctx, repo, scope, workflowName)
	if err != nil {
		return nil, err
	}
	if err := validateResolvedWorkflowTree(ctx, repo, scope, workflowName, wf); err != nil {
		return nil, err
	}
	return wf, nil
}

// ResolveValidatedRunWorkflow admits an automation's current definition using
// the same whole-tree gate as launch. It is not a cross-worker version check:
// parsing and validation use this process's compiled runtime contract.
func ResolveValidatedRunWorkflow(ctx context.Context, repo WorkflowResolver, userID, workflowName, projectID string) (*reliantv1.Workflow, error) {
	return ResolveValidatedRunWorkflowOn(ctx, repo, Scope{UserID: userID, ProjectID: projectID}, workflowName)
}

// AutomationScope is where an activation's runs resolve their workflow: on
// its machine (daemonID; "" for none), with the automation precedence.
func AutomationScope(userID, projectID, daemonID string) Scope {
	return Scope{UserID: userID, ProjectID: projectID, DaemonID: daemonID, ProjectFirst: true}
}

// DescribeRunWorkflow says where a run in scope reads workflowName from: the
// kind of workflow, the file and machine catalog, and the definition of the
// same name its precedence passed over (Resolved.Shadowed). It resolves as
// the run does, without validating the tree.
func DescribeRunWorkflow(ctx context.Context, repo WorkflowResolver, scope Scope, workflowName string) (*workflowsource.Description, error) {
	return workflowsource.Describe(ctx, repo, scope.sourceOptions(), workflowName)
}

func (s Scope) sourceOptions() workflowsource.Options {
	return workflowsource.Options{
		UserID: s.UserID, ProjectID: s.ProjectID, DaemonID: s.DaemonID, ProjectFirst: s.ProjectFirst,
		DraftRoot: s.draftRoot, DraftRootOptional: s.draftOptional, CatalogPin: s.CatalogPin,
	}
}

func (l *Launcher) loadCreateChatWorkflowForValidation(ctx context.Context, scope Scope, workflowName string) (*reliantv1.Workflow, error) {
	return resolveRunWorkflow(ctx, l.workflowReads(), scope, workflowName)
}

func resolveRunWorkflow(ctx context.Context, repo WorkflowResolver, scope Scope, workflowName string) (*reliantv1.Workflow, error) {
	resolved, err := workflowsource.Resolve(ctx, repo, scope.sourceOptions(), workflowName)
	if err != nil {
		var notRunnable *db.WorkflowDraftNotRunnableError
		if errors.As(err, &notRunnable) {
			// A verdict about the draft (it is not marked complete), not a
			// store failure: final, and the message names the remedy.
			return nil, err
		}
		var storeErr *workflowsource.StoreError
		if errors.As(err, &storeErr) {
			return nil, &WorkflowLookupError{Err: fmt.Errorf("failed to look up workflow '%s': %w", workflowName, err)}
		}
		return nil, fmt.Errorf("workflow '%s': %w", workflowName, err)
	}
	return resolved.Workflow, nil
}

func (l *Launcher) createChatWorkflowLoader(ctx context.Context, scope Scope) validation.WorkflowLoader {
	return func(workflowName string) (*reliantv1.Workflow, error) {
		return l.loadCreateChatWorkflowForValidation(ctx, scope, workflowName)
	}
}

// ValidateCreateChatWorkflowTree statically analyses the whole workflow tree
// before a chat is created, so a graph that cannot run fails the request rather
// than leaving an orphaned chat behind.
//
// A workflow that cannot be LOADED is an invalid argument; one that loads but
// does not validate is a failed precondition.
func (l *Launcher) ValidateCreateChatWorkflowTree(ctx context.Context, userID, workflowName, projectID string) error {
	return l.validateWorkflowTree(ctx, userID, workflowName, projectID, "", "", Event{Kind: core.TriggerEventKindChatStart}, false)
}

// admissionScope is what a launch of ev admits workflowName against: the
// run's machine's catalog (the union when daemonID is empty), the draft ev may
// run (draftRootFor), and projectFirst: the chat's AutomationPrecedence, the
// same rule its activation was read by and its runtime loads use. Every
// admission check of one launch (the tree, the no-machine check, the inputs)
// reads the same workflow through it.
func admissionScope(userID, projectID, daemonID, pin, workflowName string, ev Event, projectFirst bool) Scope {
	return Scope{UserID: userID, ProjectID: projectID, DaemonID: daemonID, CatalogPin: pin, ProjectFirst: projectFirst, draftRoot: draftRootFor(ev, workflowName)}
}

// validateWorkflowTree is ValidateCreateChatWorkflowTree for the launch of ev:
// its kind decides which workflow may be a draft (see draftRootFor) and
// whether the workflow's Chat trigger must be on. daemonID is the machine the
// run will execute on: the tree is admitted against that machine's synced
// catalog, the one the run's own loads read (the union when it is empty).
func (l *Launcher) validateWorkflowTree(ctx context.Context, userID, workflowName, projectID, daemonID, pin string, ev Event, projectFirst bool) error {
	ctx, span := otel.Tracer("reliant.launch").Start(ctx, "launch.validateWorkflowTree")
	defer span.End()
	scope := admissionScope(userID, projectID, daemonID, pin, workflowName, ev, projectFirst)
	wf, err := l.loadCreateChatWorkflowForValidation(ctx, scope, workflowName)
	if err != nil {
		var lookupErr *WorkflowLookupError
		if errors.As(err, &lookupErr) {
			// The store failed; the workflow may well exist. Retryable.
			return &InternalError{Reason: "failed to look up workflow", Err: err}
		}
		return &ValidationError{Kind: ValidationInvalidArgument, Reason: err.Error()}
	}
	if err := refuseChatStart(ev.Kind, workflowName, wf); err != nil {
		return err
	}

	return validateResolvedWorkflowTree(ctx, l.workflowReads(), scope, workflowName, wf)
}

// validateResolvedWorkflowTree validates wf and every workflow and preset it
// reaches, as a run of it in scope would load them. The verdict is memoized
// (treeVerdicts): a tree whose root and every dependency are unchanged is not
// analysed again.
func validateResolvedWorkflowTree(ctx context.Context, repo WorkflowResolver, scope Scope, workflowName string, wf *reliantv1.Workflow) error {
	loadChild := func(ref string) (*reliantv1.Workflow, error) {
		return resolveRunWorkflow(ctx, repo, scope, ref)
	}
	var loadPreset func(name string) (map[string]interface{}, error)
	if scope.ProjectID != "" {
		// Reuse launch's preset resolution, without constructing its unrelated
		// runtime collaborators or changing the validation source precedence.
		loadPreset = func(name string) (map[string]interface{}, error) {
			p, err := loadPresetFromDB(ctx, repo, "", scope.ProjectID, scope.DaemonID, scope.CatalogPin, name)
			if err != nil {
				return nil, err
			}
			return p.Params, nil
		}
	}

	opts := validation.ValidationOptions{
		WorkflowLoader:       loadChild,
		PresetLoader:         loadPreset,
		CanonicalWorkflowRef: workflowName,
	}
	var verdict *treeVerdict
	if key, keyed := runVerdictKey(scope, workflowName, wf); keyed {
		var err error
		if verdict, err = treeVerdicts.analyze(ctx, key, wf, opts); err != nil {
			// The call ended before there was a verdict, which says nothing
			// about the definition.
			return &WorkflowLookupError{Err: fmt.Errorf("validate workflow '%s': %w", workflowName, err)}
		}
	} else {
		verdict = analyzeRecorded(wf, opts)
	}
	if verdict.lookupErr != nil {
		// A store outage is not a permanent verdict on the definition.
		var lookupErr *WorkflowLookupError
		if errors.As(verdict.lookupErr, &lookupErr) {
			return lookupErr
		}
		return &WorkflowLookupError{Err: fmt.Errorf("validate workflow '%s': %w", workflowName, verdict.lookupErr)}
	}
	return verdict.err(workflowName)
}

// refuseChatStart refuses a chat start of a workflow whose Chat trigger is
// off (Workflow.automation_only). Only an interactive chat start is refused:
// its triggers, an agent's start_run and a builder test run still start it.
// Chat pickers leave such a workflow out, so this is the backstop for a
// client that did not, or for a workflow switched off since it was picked.
func refuseChatStart(kind core.TriggerEventKind, workflowName string, wf *reliantv1.Workflow) error {
	if kind != core.TriggerEventKindChatStart || !wf.GetAutomationOnly() {
		return nil
	}
	return &ValidationError{
		Kind: ValidationFailedPrecondition,
		Reason: fmt.Sprintf("workflow '%s' cannot be started from a chat: its Chat trigger is off (automation_only), so only its triggers start it. "+
			"Turn its Chat trigger back on in the builder to start it here", workflowName),
	}
}

// ValidateNoMachine reports whether workflowName can run in a chat with no
// machine, by the same rule a no-machine launch applies. It lets a caller that
// creates a no-machine chat without launching it (a "Continue without machine"
// branch) refuse up front rather than leave a chat whose first send must fail.
func (l *Launcher) ValidateNoMachine(ctx context.Context, userID, workflowName, projectID string) error {
	return l.validateNoMachine(ctx, Scope{UserID: userID, ProjectID: projectID}, workflowName)
}

// validateNoMachine refuses a no-machine launch of a workflow with a node that
// cannot run without one. Only HARD reasons refuse here: an attended chat
// whose agent was given tag:coding:default still starts, and is simply offered
// the subset that runs without a machine. The trigger write path is stricter
// (see TriggerService), because an unattended run's silent downgrade has no one
// watching it.
func (l *Launcher) validateNoMachine(ctx context.Context, scope Scope, workflowName string) error {
	wf, err := l.loadCreateChatWorkflowForValidation(ctx, scope, workflowName)
	if err != nil {
		// validateWorkflowTree already reported a load failure; nothing new.
		return nil
	}
	loader := l.createChatWorkflowLoader(ctx, scope)
	req := v2.MachineRequirements(wf, nil, v2.WorkflowRefLoader(loader), tools.PreflightConfig())
	if len(req.Hard) > 0 {
		return &ValidationError{
			Kind:   ValidationFailedPrecondition,
			Reason: fmt.Sprintf("workflow '%s' needs a machine (%s), so it cannot run with no machine", workflowName, strings.Join(req.Hard, "; ")),
		}
	}
	return nil
}

// validateNeedsNoMachine refuses a launch of a run started from an end user's
// run whose workflow asks for a machine at all, a tool list included, as a
// trigger with no_machine is refused when saved: a tool left out would go
// unnoticed. For the same reason a workflow that cannot be read, a sub-workflow
// included, fails the launch, to be retried.
func (l *Launcher) validateNeedsNoMachine(ctx context.Context, scope Scope, workflowName string, inputs map[string]any) error {
	wf, err := l.loadCreateChatWorkflowForValidation(ctx, scope, workflowName)
	if err != nil {
		return &InternalError{Reason: "failed to look up workflow", Err: err}
	}
	var unread error
	loader := l.createChatWorkflowLoader(ctx, scope)
	req := v2.MachineRequirements(wf, inputs, func(ref string) (*reliantv1.Workflow, error) {
		sub, err := loader(ref)
		if err != nil {
			unread = err
		}
		return sub, err
	}, tools.PreflightConfig())
	if unread != nil {
		return &InternalError{Reason: "failed to look up workflow", Err: unread}
	}
	if req.None() {
		return nil
	}
	return runevents.FixedText(&ValidationError{
		Kind:   ValidationFailedPrecondition,
		Reason: fmt.Sprintf("a run started from an end user's run has no machine, and workflow '%s' needs one (%s)", workflowName, req.Summary()),
	})
}

// createDBPresetLoaderFull returns a function that loads full preset objects from all runtime sources.
// Used by BuildWorkflowInputs where the full preset is needed for ApplyToInputs.
func (l *Launcher) createDBPresetLoaderFull(ctx context.Context, userID, projectID, daemonID, pin string) func(name string) (*preset.Preset, error) {
	return func(name string) (*preset.Preset, error) {
		return loadPresetFromDB(ctx, l.workflowReads(), userID, projectID, daemonID, pin, name)
	}
}

// RunMachine is the machine a chat's runs execute on, whose synced catalog
// their workflows and presets resolve against: the chat's pin, or "" (the
// union of every machine's) for a chat with no machine or none pinned yet.
func RunMachine(chat *db.Chat) string {
	if chat == nil || chat.NoMachine || chat.ActiveDaemonID == nil {
		return ""
	}
	return *chat.ActiveDaemonID
}

// LoadPresetFromDB loads a preset by name. Priority: user presets > stored project presets > builtins.
func (l *Launcher) LoadPresetFromDB(ctx context.Context, userID, projectID, name string) (*preset.Preset, error) {
	return loadPresetFromDB(ctx, l.workflowReads(), userID, projectID, "", "", name)
}

// ResolveRunPreset uses the launcher's exact user/project/builtin precedence.
func ResolveRunPreset(ctx context.Context, repo WorkflowResolver, userID, projectID, name string) (*preset.Preset, error) {
	return loadPresetFromDB(ctx, repo, userID, projectID, "", "", name)
}

// loadPresetFromDB resolves a preset: the user's project-scoped one, then the
// user's own, then the project's synced presets (the catalog snapshot pin's
// when set, else daemonID's catalog when set, see
// workflowsource.ProjectPresets), then the builtins.
func loadPresetFromDB(ctx context.Context, repo WorkflowResolver, userID, projectID, daemonID, pin, name string) (*preset.Preset, error) {
	slug := strings.ToLower(strings.ReplaceAll(name, " ", "-"))

	// A published version is a closed bundle: its presets, then the
	// builtins. Its owner's own presets never shadow what was published.
	if db.IsPublishedPin(pin) {
		if repo == nil {
			return nil, &workflowsource.StoreError{Err: fmt.Errorf("no store to read the published workflow's presets")}
		}
		presets, err := workflowsource.PinnedPresets(ctx, repo, pin)
		if err != nil {
			// A read failure is already a *StoreError (retryable); a
			// version that is gone is final.
			return nil, fmt.Errorf("read the published workflow's presets: %w", err)
		}
		if sp := cfg.FindStoredPresetByName(presets, name); sp != nil {
			p, err := preset.ParsePreset([]byte(sp.YAMLContent), name)
			if err != nil {
				return nil, fmt.Errorf("published preset %s (%s) does not parse: %w", name, sp.RelativePath, err)
			}
			p.Source = "published"
			return p, nil
		}
		repo = nil // straight to the builtins
	}

	if repo != nil {
		// Try project-scoped user preset first.
		if projectID != "" {
			dbPreset, err := repo.GetPresetBySlugAndProject(ctx, userID, slug, projectID)
			if err == nil && dbPreset != nil {
				return dbPresetToRuntimePreset(dbPreset), nil
			}
		}

		// Fall back to global user preset.
		dbPreset, err := repo.GetPresetBySlug(ctx, userID, slug)
		if err == nil && dbPreset != nil {
			return dbPresetToRuntimePreset(dbPreset), nil
		}

		// Try stored project presets from daemon config sync.
		// A project preset that cannot be read or parsed is an error, not a
		// fall-through to a builtin of the same name: that would run a
		// definition other than the one the project declares.
		if projectID != "" {
			var presets []cfg.StoredPreset
			var err error
			if pin != "" {
				presets, err = workflowsource.PinnedPresets(ctx, repo, pin)
			} else {
				presets, err = workflowsource.ProjectPresets(ctx, repo, projectID, daemonID)
			}
			if err != nil {
				return nil, &workflowsource.StoreError{Err: fmt.Errorf("read the project's presets: %w", err)}
			}
			if sp := cfg.FindStoredPresetByName(presets, name); sp != nil {
				p, err := preset.ParsePreset([]byte(sp.YAMLContent), name)
				if err != nil {
					return nil, fmt.Errorf("project preset %s (%s) does not parse: %w", name, sp.RelativePath, err)
				}
				p.Source = "project"
				return p, nil
			}
		}
	}

	// Fall back to builtin presets.
	builtinPath := "presets/" + name + ".yaml"
	data, err := builtin.BuiltinPresetsFS.ReadFile(builtinPath)
	if err == nil {
		p, err := preset.ParsePreset(data, name)
		if err == nil {
			p.Source = "builtin"
			return p, nil
		}
	}

	return nil, fmt.Errorf("preset not found: %s", name)
}

// ProjectWorkflowLoader is the one repository read LoadProjectWorkflowBySlugFromDB
// needs. Declared at the consumer so both ChatService and WorkflowService can
// call the function with their own rowreads.Repo.
type ProjectWorkflowLoader interface {
	GetProjectWorkflowsJSON(ctx context.Context, projectID string) (*string, error)
}

// LoadProjectWorkflowBySlugFromDB loads the project workflow NAMED slug from
// the stored config record, through the same index the CLI builds from disk
// (workflowsource.ProjectIndex). Returns the workflow, its YAML content, and
// error; nil, "", nil if no project workflow has that name. Two files that
// share the name are an error, not a pick.
func LoadProjectWorkflowBySlugFromDB(repo ProjectWorkflowLoader, ctx context.Context, projectID string, slug string) (*reliantv1.Workflow, string, error) {
	if projectID == "" || slug == "" {
		return nil, "", nil
	}
	index, err := workflowsource.ProjectIndex(ctx, repo, projectID)
	if err != nil || index == nil {
		return nil, "", err
	}
	entry, err := index.Lookup(slug)
	if errors.Is(err, workflowref.ErrNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	protoWf, err := wfyaml.ParseWorkflow(entry.Content)
	if err != nil {
		return nil, "", fmt.Errorf("failed to parse project workflow %s: %w", entry.Location(), err)
	}
	return protoWf, string(entry.Content), nil
}
