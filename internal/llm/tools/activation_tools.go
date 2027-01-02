// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

const (
	ToolCreateTriggerActivation = "create_trigger_activation"
	ToolUpdateTriggerActivation = "update_trigger_activation"
	ToolEnableTrigger           = "enable_trigger"
	ToolPauseTrigger            = "pause_trigger"
	ToolDeleteTrigger           = "delete_trigger"
)

func IsActivationManagementTool(name string) bool {
	switch name {
	case ToolCreateTriggerActivation, ToolUpdateTriggerActivation, ToolEnableTrigger, ToolPauseTrigger, ToolDeleteTrigger:
		return true
	}
	return false
}

// ActivationScheduleParams is an activation's own schedule.
type ActivationScheduleParams struct {
	Cron     []string `json:"cron,omitempty" jsonschema:"description=5-field cron expressions (minute hour day-of-month month day-of-week); it runs whenever any of them matches. Weekdays at 7am is 0 7 * * 1-5; Mondays at 7am is 0 7 * * 1."`
	Interval string   `json:"interval,omitempty" jsonschema:"description=Run every this long instead of (or besides) cron\\, as a Go duration (6h); at least 1m."`
	Timezone string   `json:"timezone,omitempty" jsonschema:"description=IANA zone the cron is read in\\, or owner for the owner's time zone setting. Omit to keep the zone it runs in now."`
}

type ActivationParams struct {
	TriggerID       string  `json:"trigger_id,omitempty" jsonschema:"description=Existing activation ID. Required except for create."`
	Name            string  `json:"name,omitempty" jsonschema:"description=Activation display name. Required on create; omitted update fields are kept."`
	Workflow        string  `json:"workflow,omitempty" jsonschema:"description=Workflow slug or builtin:// ref. Required on create."`
	WorkflowTrigger string  `json:"workflow_trigger,omitempty" jsonschema:"description=Declared trigger name. Required on create."`
	ProjectID       string  `json:"project_id,omitempty" jsonschema:"description=Project ID. Required on create; may re-point on update."`
	MachineID       *string `json:"machine_id,omitempty" jsonschema:"description=Daemon ID of the machine to pin. Explicit empty string requires no_machine true."`
	NoMachine       *bool   `json:"no_machine,omitempty" jsonschema:"description=Explicitly run without a machine."`
	// MachinePoolID and MachinePool bind the activation to one of the
	// owner's machine pools (TriggerDefinition.machine_pool_id), by id or by
	// name: give at most one. A pool replaces machine_id/no_machine, and
	// either of those set on an update replaces the pool.
	MachinePoolID *string `json:"machine_pool_id,omitempty" jsonschema:"description=Id of one of the owner's machine pools to run on instead of one machine (list_machines lists pools). Each run goes to the pool's least-loaded member\\, so machines can be added or swapped without editing the activation. Cannot be combined with machine_id or no_machine. On update an explicit empty string unbinds the pool; then give machine_id or no_machine."`
	MachinePool   *string `json:"machine_pool,omitempty" jsonschema:"description=Name of one of the owner's machine pools (e.g. pipeline): the same as machine_pool_id\\, by name. Give machine_pool or machine_pool_id\\, not both."`
	// PlacementPriority is TriggerDefinition.placement_priority: nil keeps
	// the saved value on update (none on create).
	PlacementPriority *int `json:"placement_priority,omitempty" jsonschema:"description=Orders this activation's runs against every other run waiting for the same machine pool: higher places first\\, and a pool's reserved slots go only to runs at or above its reserved_min_priority. Overrides the workflow's placement.priority (default 0). Omitted keeps the saved value on update."`
	// MaxRunning, MaxRunningPerKey and PerMember are
	// TriggerDefinition.concurrency: this activation's own caps over its
	// workflow's concurrency block. nil keeps the saved value, 0 clears it
	// (back to the workflow's), above 0 sets it.
	MaxRunning       *int `json:"max_running,omitempty" jsonschema:"description=This activation's own cap on its running runs\\, over its workflow's concurrency.max_running. Setting any of max_running / max_running_per_key / per_member gives the activation its own capacity pool\\, separate from the workflow's shared one. 0 clears it back to the workflow's; omitted keeps the saved value."`
	MaxRunningPerKey *int `json:"max_running_per_key,omitempty" jsonschema:"description=This activation's own cap on the running runs of one concurrency key\\, over its workflow's concurrency.max_running_per_key. Needs the workflow's concurrency.key (ignored without one); with its cancel_running only 1 applies. 0 clears it; omitted keeps the saved value."`
	PerMember        *int `json:"per_member,omitempty" jsonschema:"description=This activation's own runs per member of its machine pool that can take work\\, over its workflow's concurrency.per_member (max_running then caps it). 0 clears it; omitted keeps the saved value."`
	// OwnSchedule and ClearOwnSchedule are TriggerDefinition.own_schedule and
	// clear_own_schedule.
	OwnSchedule      *ActivationScheduleParams `json:"own_schedule,omitempty" jsonschema:"description=When a schedule activation runs\\, in place of the schedule its workflow declares. Replaces the whole own schedule: give every cron expression (or the interval) it should have. A later edit of the workflow's schedule does not move it. Omitted keeps the saved value on update; only for a declared schedule trigger."`
	ClearOwnSchedule bool                      `json:"clear_own_schedule,omitempty" jsonschema:"description=Remove the activation's own schedule so it runs on the workflow's declared one again. Not together with own_schedule."`
	ConnectionID     *string                   `json:"connection_id,omitempty" jsonschema:"description=Connection ID; empty selects the default connection."`
	Params           map[string]any            `json:"params,omitempty" jsonschema:"description=Typed workflow inputs; replaces the params map when supplied."`
	Presets          map[string]string         `json:"presets,omitempty" jsonschema:"description=Workflow preset assignments."`
	Message          *string                   `json:"message,omitempty" jsonschema:"description=Seed prompt; omitted uses declaration prompt on create."`
	ActingIdentity   *string                   `json:"acting_identity,omitempty" jsonschema:"description=Who GitHub writes speak as: app (the Reliant GitHub bot) or owner. Defaults to app on create and to unchanged on update; choose owner only to write under the owner's own account."`
}

// ActivationPreview is a validated, immutable approval description, never a grant.
type ActivationPreview struct {
	Title    string    `json:"title"`
	Hash     string    `json:"hash"`
	Revision time.Time `json:"revision,omitempty"`
	// CardRequired: the owner's automation-approvals setting needs a card for
	// this change. False means it applies without one (and is recorded);
	// execution decides again, so this is advice, never a grant.
	CardRequired bool `json:"card_required,omitempty"`
	// Reason says why, in one display-safe line.
	Reason string `json:"reason,omitempty"`
	// Kind is PreviewKindConnectionProposal for a propose_connection card,
	// "" for any other. The runtime settles a card by its kind.
	Kind string `json:"kind,omitempty"`
	// Connection is set for a propose_connection card: what it asks the
	// person to connect. Its approval is decided by making the connection.
	Connection *core.ConnectionProposal `json:"connection,omitempty"`
	// SecretUse is set for a run_with_secrets card (Kind
	// PreviewKindSecretUse): the command, machine and secrets it asks to
	// run with. Names only, never a value.
	SecretUse *core.SecretUse `json:"secret_use,omitempty"`
	// Body is the card's markdown body, when it has one beyond its title.
	Body string `json:"body,omitempty"`
	// ChangeApproval is set for a manage_change card in an environment that
	// needs a person's approval: the action the Reliant app asks the control
	// plane to grant before it approves the card.
	ChangeApproval *core.ChangeApprovalCard `json:"change_approval,omitempty"`
	// StatusNotice is set for a manage_status_notice card: what it shows and
	// what the app asks the control plane to grant.
	StatusNotice *core.StatusNoticeCard `json:"status_notice,omitempty"`
	// AlwaysAsk: this card is shown whatever the owner's approvals setting,
	// skip_all included.
	AlwaysAsk bool `json:"always_ask,omitempty"`
	// Projects and Orgs are those of what the call acts on, when it may not
	// be the calling chat's: their approvals setting and floor govern a
	// standing approval as well as the chat's. An empty org is one that
	// could not be told, so the card is shown.
	Projects []string `json:"projects,omitempty"`
	Orgs     []string `json:"orgs,omitempty"`
}

// ApprovalRequiredMessage is the refusal when a change needs a card and none
// was approved.
const ApprovalRequiredMessage = "This activation change widens its power and needs the owner's approval card in an interactive chat. It was not run."

// DeleteApprovalRequiredMessage is the refusal of a delete_trigger call with
// no approval: a delete always needs one.
const DeleteApprovalRequiredMessage = "Deleting an activation cannot be undone and needs the owner's approval card in an interactive chat. It was not deleted."

// ActivationOutdatedMessage refuses a change because a connected account
// changed while it was checked. The check was already repeated as often as it
// may be, or the change came after it; nothing repeats after this answer, so it
// also tells the agent when to stop.
const ActivationOutdatedMessage = "The activation was not changed: a connected account was updated while this activation was being checked. Make the same call once more; if the change needs an approval, the owner gets a new card. If you get this answer again, stop and tell the owner."

// ActivationRefusal is a failure to prepare an activation whose Reason may be
// shown to the agent and the owner: a fixed classification that names at most
// fields, input names and declared names, never an input, preset or graph
// value. Err is the full cause, for server logs only. It unwraps to Err, so
// a classified error keeps its svcerr code.
type ActivationRefusal struct {
	Reason string
	Err    error
}

func (e *ActivationRefusal) Error() string { return e.Reason + ": " + e.Err.Error() }
func (e *ActivationRefusal) Unwrap() error { return e.Err }

// RefuseActivation classifies err under reason. A classification already on
// err is more specific than the caller's, so it is kept.
func RefuseActivation(reason string, err error) error {
	if err == nil {
		return nil
	}
	var refusal *ActivationRefusal
	if errors.As(err, &refusal) {
		return err
	}
	return &ActivationRefusal{Reason: reason, Err: err}
}

// ActivationOutcome is a change that was committed and then not finished. Text
// says what became of the activation, in full, and is what the agent reads: it
// is not a refusal, which leaves everything as it was.
type ActivationOutcome struct {
	Text string
	Err  error
}

func (e *ActivationOutcome) Error() string { return e.Text }
func (e *ActivationOutcome) Unwrap() error { return e.Err }

// ActivationRefusalReason is err's safe classification, or "" when it has none.
func ActivationRefusalReason(err error) string {
	var refusal *ActivationRefusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return ""
}

// ActivationManager adapts the app's service; no second validation implementation.
type ActivationManager interface {
	PrepareActivation(context.Context, string, string, ActivationParams) (ActivationPreview, error)
	ManageActivation(context.Context, string, string, ActivationParams, string) (TriggerSummary, error)
}

// AutomationApprovalTool is consumed by the workflow approval activity.
type AutomationApprovalTool interface {
	PrepareAutomation(*rctx.ToolContext, ToolCall, bool) (ActivationPreview, bool, error)
}

type activationTool struct {
	Tool
	name    string
	repo    runCallerStore
	manager ActivationManager
}

// Preserve the approval hook when a workflow/global setting binds parameters.
func (t *activationTool) Bindings() Bindings { return t.Tool.(BindableTool).Bindings() }
func (t *activationTool) WithBindings(bindings Bindings) (Tool, error) {
	bound, err := t.Tool.(BindableTool).WithBindings(bindings)
	if err != nil {
		return t, err
	}
	clone := *t
	clone.Tool = bound
	return &clone, nil
}

type activationTypedTool struct{ outer *activationTool }

func (t *activationTypedTool) Name() string { return t.outer.name }
func (t *activationTypedTool) Description() string {
	if t.outer.name == ToolDeleteTrigger {
		return "Permanently delete a declared workflow trigger activation (delete_trigger): its schedule stops and the activation and its configuration history are removed, the same as `reliant trigger delete`. Accepts only trigger_id, from list_triggers; never guess IDs. Deleting cannot be undone, so it needs the owner's approval card in an interactive chat, unless their automation-approvals setting is skip all, and is refused in an unattended run. To stop an activation without losing it, use pause_trigger."
	}
	return "Manage a declared workflow trigger activation (" + t.outer.name + "). Uses the app's validation. The owner's automation-approvals setting decides whether a change needs their approval card: by default only a change that widens the activation's power (a new connection or scope, a different acting identity, a new machine, new secrets, or a production deploy step) does, and pausing never does. A change that needs a card is refused in an unattended run. Use machine_id to pin or re-point to a machine from list_triggers/project context, or machine_pool (a pool name) / machine_pool_id to run on one of the owner's machine pools (list_machines lists them) so machines can be swapped without editing the activation; never guess IDs. Re-pointing to the owner's own pool does not widen power; moving from a pool to one machine is a new machine. To change when a declared schedule activation runs, pass own_schedule (days and time), or clear_own_schedule to go back to the workflow's; a new time or different days needs no card, but running more often than now and more than once a day does. Every change is audit logged."
}
func (t *activationTypedTool) RequiresPermission(ActivationParams) (bool, error) { return true, nil }
func NewActivationTool(repo runCallerStore, manager ActivationManager, name string) Tool {
	t := &activationTool{name: name, repo: repo, manager: manager}
	t.Tool = NewToolWrapper[ActivationParams, ToolResponse](&activationTypedTool{outer: t})
	return t
}
func (t *activationTool) PrepareAutomation(ctx *rctx.ToolContext, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	caller, failure := resolveRunCaller(ctx, t.repo)
	if failure != nil {
		return ActivationPreview{}, false, RefuseActivation("the calling chat could not be resolved", fmt.Errorf("%s", failure.Content))
	}
	if t.manager == nil {
		return ActivationPreview{}, false, RefuseActivation("activation management is unavailable on this server", errors.New("no activation manager"))
	}
	// Decode exactly as Run will: a model that stringified params (common
	// for an open object) is repaired here too, or the preview refuses a
	// call its execution would have accepted.
	input := normalizeModelInput(call.Input, t.ParamSchema())
	if bindings := t.Bindings(); len(bindings) > 0 {
		var err error
		input, err = ApplyBindings(t.name, input, bindings)
		if err != nil {
			return ActivationPreview{}, false, RefuseActivation("tool bindings could not be applied", err)
		}
	}
	var p ActivationParams
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		reason := "tool input is not a valid " + t.name + " call"
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			reason = fmt.Sprintf("tool input field %s must be a JSON %s", typeErr.Field, jsonKind(typeErr.Type))
		}
		return ActivationPreview{}, false, RefuseActivation(reason, err)
	}
	preview, err := t.manager.PrepareActivation(ctx.Context, caller.userID, t.name, p)
	if err != nil {
		return ActivationPreview{}, false, err
	}
	// The approval setting allows this change without a card: no card, and
	// an unattended run may make it. Execution decides again.
	if !preview.CardRequired {
		return preview, false, nil
	}
	if unattended {
		return ActivationPreview{}, false, RefuseActivation(automationpolicy.Refusal(), errors.New("unattended: "+preview.Reason))
	}
	return preview, true, nil
}

// activationFailureMessage says why an activation change was not made. The
// reason is the refusal's safe classification, or the client-safe message of
// a classified service error (what the app itself shows for the same RPC);
// an internal error keeps only the generic sentence, never its cause. A pause
// never needs a card, so its failure never mentions approval; a delete always
// does, and its failure never suggests the change widened anything.
func activationFailureMessage(tool string, err error) string {
	var outcome *ActivationOutcome
	if errors.As(err, &outcome) {
		return outcome.Text
	}
	reason := ActivationRefusalReason(err)
	if reason == ActivationOutdatedMessage {
		return reason
	}
	if reason == "" && svcerr.IsUserError(err) {
		if ce := svcerr.ToConnect(err); ce != nil {
			reason = ce.Message()
		}
	}
	if tool == ToolDeleteTrigger {
		if reason == "" || reason == svcerr.InternalMessage {
			return "Deleting the activation could not be completed. Inspect it with list_triggers before retrying."
		}
		return "Deleting the activation was not completed: " + strings.TrimSuffix(strings.TrimSpace(reason), ".") + ". Inspect it with list_triggers before retrying."
	}
	if tool == ToolPauseTrigger {
		if reason == "" || reason == svcerr.InternalMessage {
			return "Pausing the activation could not be completed. Inspect its current state in the app before retrying."
		}
		return "Pausing the activation was not completed: " + strings.TrimSuffix(strings.TrimSpace(reason), ".") + ". Inspect its current state in the app before retrying."
	}
	if reason == "" || reason == svcerr.InternalMessage {
		return "The activation change could not be completed. Inspect its current state and setup in the app before retrying; a change that widens the activation's power needs a new approval."
	}
	reason = strings.TrimSuffix(strings.TrimSpace(reason), ".")
	return "The activation change was not completed: " + reason + ". Fix that before retrying; a change that widens the activation's power needs a new approval."
}

// jsonKind names the JSON type a Go value decodes from.
func jsonKind(t reflect.Type) string {
	if t == nil {
		return "value"
	}
	switch t.Kind() {
	case reflect.Map, reflect.Struct:
		return "object"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Pointer:
		return jsonKind(t.Elem())
	default:
		return "number"
	}
}

func (t *activationTypedTool) Execute(ctx *rctx.ToolContext, p ActivationParams) (ToolResponse, error) {
	o := t.outer
	caller, failure := resolveRunCaller(ctx, o.repo)
	if failure != nil {
		return *failure, nil
	}
	exec := automationpolicy.From(ctx.Context)
	callID := ""
	if call, ok := ctx.Value(ctxkeys.ToolCallContextKey).(*ctxkeys.ToolCallContext); ok && call != nil {
		callID = call.CurrentToolCallID
	}
	if o.manager == nil {
		return NewTextErrorResponse("Activation management is unavailable."), nil
	}
	// The manager decides whether this change needs an approved card (the
	// owner's automation-approvals setting) and refuses one that does
	// without a matching approval. An empty approval is a change the
	// preview judged card-free.
	actorCtx := automationpolicy.WithActor(ctx.Context, automationpolicy.Actor{ChatID: ctx.ChatID, RunID: ctx.Thread, ToolCallID: callID})
	summary, err := o.manager.ManageActivation(actorCtx, caller.userID, o.name, p, exec.Approvals[callID])
	if err != nil {
		if exec.Unattended && strings.Contains(err.Error(), automationpolicy.Refusal()) {
			return NewTextErrorResponse(automationpolicy.Refusal()), nil
		}
		if strings.Contains(err.Error(), ApprovalRequiredMessage) {
			return NewTextErrorResponse(ApprovalRequiredMessage), nil
		}
		if strings.Contains(err.Error(), DeleteApprovalRequiredMessage) {
			return NewTextErrorResponse(DeleteApprovalRequiredMessage), nil
		}
		return NewTextErrorResponse(activationFailureMessage(o.name, err)), nil
	}
	if o.name == ToolDeleteTrigger {
		return WithResponseMetadata(NewTextResponse(fmt.Sprintf("%s: deleted activation %s (id %s) of project %s; its schedule and configuration history are gone", o.name, summary.Name, summary.ID, summary.ProjectID)), summary), nil
	}
	text := fmt.Sprintf("%s: %s (id %s), enabled=%t, %s, project=%s", o.name, summary.Name, summary.ID, summary.Enabled, summary.Placement(), summary.ProjectID)
	if when := summary.ScheduleLine(); when != "" {
		text += ", " + when
	}
	if summary.Notice != "" {
		text += ". " + summary.Notice
	}
	response := NewTextResponse(text)
	if isNodeCall(ctx.Context) {
		return WithResponseMetadata(response, triggerNodeOutput(summary)), nil
	}
	return WithResponseMetadata(response, summary), nil
}
