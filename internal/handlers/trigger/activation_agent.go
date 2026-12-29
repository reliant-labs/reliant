// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// canonicalProto removes protojson's deliberately unstable formatting from
// the approval fingerprint. JSON object keys are sorted by encoding/json.
func canonicalProto(message proto.Message) string {
	raw, _ := protojson.Marshal(message)
	var value any
	_ = json.Unmarshal(raw, &value)
	stable, _ := json.Marshal(value)
	return string(stable)
}

// refused is an InvalidArgument whose fixed message is also its safe
// classification (tools.ActivationRefusal).
func refused(msg string) error { return tools.RefuseActivation(msg, svcerr.InvalidArgument(msg)) }

// refusedPrecondition is refused for a FailedPrecondition.
func refusedPrecondition(msg string) error {
	return tools.RefuseActivation(msg, svcerr.FailedPrecondition(msg))
}

// PrepareActivation uses the same definition, setup, access and match-scope
// validation as the app. It writes no activation and grants no authority.
func (s *Service) PrepareActivation(ctx context.Context, user, operation string, p tools.ActivationParams) (tools.ActivationPreview, error) {
	_, preview, _, err := s.prepareAgentActivation(ctx, user, operation, p)
	return preview, err
}

// savedDefinition is a saved activation as the definition an edit starts from.
func savedDefinition(existing *core.Trigger) (*pb.TriggerDefinition, error) {
	rendered, err := renderTrigger(existing, nil, nil, nil)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return &pb.TriggerDefinition{Name: rendered.Name, ProjectId: rendered.ProjectId, WorktreeId: rendered.WorktreeId, Enabled: proto.Bool(rendered.Enabled), Workflow: rendered.Workflow, Presets: rendered.Presets, Params: rendered.Params, Message: rendered.Message, DaemonId: rendered.DaemonId, NoMachine: rendered.NoMachine, MachinePoolId: rendered.MachinePoolId, PlacementPriority: rendered.PlacementPriority, Concurrency: rendered.Concurrency, NotifyOnComplete: rendered.NotifyOnComplete, ConnectionId: rendered.ConnectionId, ActingIdentity: rendered.ActingIdentity, Source: &pb.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: rendered.GetWorkflowTrigger()}}, nil
}

// agentConcurrency is the agent's max_running / max_running_per_key /
// per_member as a TriggerConcurrency patch: an omitted one stays unset (keeps
// the saved value), 0 clears, above 0 sets. nil when it names none.
func agentConcurrency(p tools.ActivationParams) (*pb.TriggerConcurrency, error) {
	if p.MaxRunning == nil && p.MaxRunningPerKey == nil && p.PerMember == nil {
		return nil, nil
	}
	out := &pb.TriggerConcurrency{}
	for _, f := range []struct {
		name string
		v    *int
		dst  **uint32
	}{
		{"max_running", p.MaxRunning, &out.MaxRunning},
		{"max_running_per_key", p.MaxRunningPerKey, &out.MaxRunningPerKey},
		{"per_member", p.PerMember, &out.PerMember},
	} {
		if f.v == nil {
			continue
		}
		if *f.v < 0 || *f.v > triggers.MaxConcurrencyOverride {
			return nil, fmt.Errorf("%s must be between 0 (the workflow's) and %d", f.name, triggers.MaxConcurrencyOverride)
		}
		*f.dst = proto.Uint32(uint32(*f.v))
	}
	return out, nil
}

// activationConcurrencySummary is a stored activation's overrides for the
// agent's summary: nil when it sets none.
func activationConcurrencySummary(c *pb.TriggerConcurrency) *tools.ActivationConcurrency {
	if c == nil {
		return nil
	}
	return &tools.ActivationConcurrency{MaxRunning: c.MaxRunning, MaxRunningPerKey: c.MaxRunningPerKey, PerMember: c.PerMember}
}

// approvalMode is the owner's automation-approvals setting for a change to
// project (and, when an update moves the activation, the stricter of the two
// projects' settings), raised to the floor of the orgs the activation belongs
// to (activationOrgs: row's, and existing's when it is another, resolved by
// the caller with orgsErr), never lowered by it.
func (s *Service) approvalMode(ctx context.Context, user, project string, existing *core.Trigger, orgs []string, orgsErr error) (automationpolicy.ApprovalMode, error) {
	settings, err := s.deps.Repo.ListSettingsByKey(ctx, user, automationpolicy.ApprovalSettingKey)
	if err != nil {
		return "", tools.RefuseActivation("automation approval settings could not be read", svcerr.Wrap(err))
	}
	projects := []string{project}
	if existing != nil && existing.ProjectID != project {
		projects = append(projects, existing.ProjectID)
	}
	mode := automationpolicy.ResolveApprovalMode(settings, projects...)
	if orgsErr != nil {
		return "", tools.RefuseActivation("the activation's organization could not be resolved, so its approval floor is unknown; try again", orgsErr)
	}
	return automationpolicy.WithOrgFloor(ctx, mode, orgs...), nil
}

// activationOrgs are the orgs whose approval floor governs a change: the
// activation's (row's, existing's when that differs). A new activation has no
// org yet, which its write decides (triggerOrg: the project's, else the
// caller's default); it is decided the same way here, and a lookup that fails
// is an error, never "no org": a floor must not be skipped because one lookup
// failed and the write's succeeded.
func (s *Service) activationOrgs(ctx context.Context, user, project string, row, existing *core.Trigger) ([]string, error) {
	var orgs []string
	add := func(org *string) {
		if org != nil && *org != "" && (len(orgs) == 0 || orgs[0] != *org) {
			orgs = append(orgs, *org)
		}
	}
	for _, t := range []*core.Trigger{row, existing} {
		if t != nil {
			add(t.OrgID)
		}
	}
	if len(orgs) > 0 || project == "" {
		return orgs, nil
	}
	p, err := s.deps.Projects.GetProjectWithUserCheck(ctx, project, user)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	org, err := s.triggerOrg(ctx, user, "", p)
	if err != nil {
		return nil, err
	}
	add(org)
	if len(orgs) == 0 && s.deps.Orgs != nil {
		// triggerOrg leaves a trigger with no org when the default cannot be
		// resolved (the write stamps it later); the floor cannot wait.
		def, err := s.deps.Orgs.DefaultOrg(ctx, user)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Unavailable("the default organization could not be resolved"))
		}
		add(&def)
	}
	return orgs, nil
}

// savedCapabilities are the powers a saved activation holds now: its own
// configuration resolved against the current workflows, presets and
// connections. Workflow edits are live for an activation's future runs, so
// this, not the state at its last approval, is the baseline a change widens.
// nil when the saved configuration no longer resolves.
func (s *Service) savedCapabilities(ctx context.Context, user string, existing *core.Trigger) automationpolicy.Capabilities {
	def, err := savedDefinition(existing)
	if err != nil {
		return nil
	}
	wf, err := launch.ResolveValidatedRunWorkflowOn(ctx, s.deps.Repo, launch.AutomationScope(user, def.ProjectId, s.workflowMachine(ctx, user, def)), def.Workflow)
	if err != nil {
		return nil
	}
	closure, err := s.activationSnapshot(ctx, user, def, wf, func() ([]string, error) {
		return s.activationOrgs(ctx, user, def.ProjectId, existing, nil)
	})
	if err != nil {
		return nil
	}
	caps := closure.Capabilities
	caps.Add(rowCapabilities(existing)...)
	return caps
}

func (s *Service) prepareAgentActivation(ctx context.Context, user, operation string, p tools.ActivationParams) (*pb.TriggerDefinition, tools.ActivationPreview, automationpolicy.ApprovalDecision, error) {
	def, preview, decision, err := s.prepareAgentActivationDecided(ctx, user, operation, p)
	preview.CardRequired = decision.CardRequired
	preview.Reason = decision.Reason
	return def, preview, decision, err
}

func (s *Service) prepareAgentActivationDecided(ctx context.Context, user, operation string, p tools.ActivationParams) (*pb.TriggerDefinition, tools.ActivationPreview, automationpolicy.ApprovalDecision, error) {
	none := automationpolicy.ApprovalDecision{}
	ctx = context.WithValue(ctx, auth.UserIDContextKey, user)
	var existing *core.Trigger
	var err error
	// Unspecified: the server default (the Reliant bot) applies on create.
	def := &pb.TriggerDefinition{}
	if operation != tools.ToolCreateTriggerActivation {
		if p.TriggerID == "" {
			return nil, tools.ActivationPreview{}, none, refused("trigger_id is required")
		}
		existing, err = s.ownedTrigger(ctx, p.TriggerID)
		if err != nil {
			return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("activation not found", err)
		}
		if existing.WorkflowTrigger == nil {
			return nil, tools.ActivationPreview{}, none, refused("only declared workflow activations can be managed by these tools")
		}
		if def, err = savedDefinition(existing); err != nil {
			return nil, tools.ActivationPreview{}, none, err
		}
	}
	if p.Name != "" {
		def.Name = p.Name
	}
	if p.Workflow != "" {
		def.Workflow = p.Workflow
	}
	if p.ProjectID != "" {
		def.ProjectId = p.ProjectID
	}
	if p.WorkflowTrigger != "" {
		def.Source = &pb.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: p.WorkflowTrigger}
	}
	if def.GetWorkflowTrigger() == "" || def.Workflow == "" {
		return nil, tools.ActivationPreview{}, none, refused("workflow and workflow_trigger are required")
	}
	if p.MachineID != nil && *p.MachineID != "" && p.NoMachine != nil && *p.NoMachine {
		return nil, tools.ActivationPreview{}, none, refused("machine_id and no_machine are mutually exclusive")
	}
	// The pool the call names, resolved among the caller's own pools; set
	// is false when it names none.
	poolID, poolSet, err := s.agentPoolChoice(ctx, user, p)
	if err != nil {
		return nil, tools.ActivationPreview{}, none, err
	}
	namesMachine := (p.MachineID != nil && *p.MachineID != "") || (p.NoMachine != nil && *p.NoMachine)
	if poolID != "" && namesMachine {
		return nil, tools.ActivationPreview{}, none, refused("machine_pool (or machine_pool_id), machine_id and no_machine are mutually exclusive: runs execute on a pool's members, one machine, or none")
	}
	if p.MachineID != nil {
		def.DaemonId = *p.MachineID
		if *p.MachineID != "" {
			def.NoMachine = false
		}
	}
	if p.NoMachine != nil {
		def.NoMachine = *p.NoMachine
		if *p.NoMachine {
			def.DaemonId = ""
		}
	}
	// One machine, or none, replaces a pool the activation ran on; a pool
	// replaces either (trigger.go holds the three mutually exclusive).
	if namesMachine {
		def.MachinePoolId = ""
	}
	if poolSet {
		def.MachinePoolId = poolID
		if poolID != "" {
			def.DaemonId, def.NoMachine = "", false
		} else if def.DaemonId == "" && !def.NoMachine {
			return nil, tools.ActivationPreview{}, none, refused("an empty machine_pool unbinds the pool, so the activation needs machine_id or no_machine: true in the same call")
		}
	}
	if p.PlacementPriority != nil {
		if *p.PlacementPriority < math.MinInt32 || *p.PlacementPriority > math.MaxInt32 {
			return nil, tools.ActivationPreview{}, none, refused(fmt.Sprintf("placement_priority must be between %d and %d", math.MinInt32, math.MaxInt32))
		}
		def.PlacementPriority = proto.Int32(int32(*p.PlacementPriority))
	}
	concurrency, err := agentConcurrency(p)
	if err != nil {
		return nil, tools.ActivationPreview{}, none, refused(err.Error())
	}
	def.Concurrency = triggers.MergeConcurrency(def.Concurrency, concurrency)
	if p.ConnectionID != nil {
		def.ConnectionId = p.ConnectionID
	}
	if p.Message != nil {
		def.Message = *p.Message
	}
	if p.Params != nil {
		def.Params = map[string]*structpb.Value{}
		for k, v := range p.Params {
			value, e := structpb.NewValue(v)
			if e != nil {
				return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("params."+k+" is not a JSON value", svcerr.InvalidArgument(e.Error()))
			}
			def.Params[k] = value
		}
	}
	if p.Presets != nil {
		def.Presets = p.Presets
	}
	if p.OwnSchedule != nil {
		def.OwnSchedule = &pb.ActivationSchedule{Cron: p.OwnSchedule.Cron, Timezone: p.OwnSchedule.Timezone}
		if p.OwnSchedule.Interval != "" {
			def.OwnSchedule.Interval = proto.String(p.OwnSchedule.Interval)
		}
	}
	def.ClearOwnSchedule = p.ClearOwnSchedule
	if p.ActingIdentity != nil {
		switch *p.ActingIdentity {
		case "owner":
			def.ActingIdentity = pb.ActingIdentity_ACTING_IDENTITY_OWNER
		case "app":
			def.ActingIdentity = pb.ActingIdentity_ACTING_IDENTITY_APP
		default:
			return nil, tools.ActivationPreview{}, none, refused("acting_identity must be owner or app")
		}
	}
	switch operation {
	case tools.ToolEnableTrigger:
		def.Enabled = proto.Bool(true)
	case tools.ToolPauseTrigger:
		def.Enabled = proto.Bool(false)
	case tools.ToolCreateTriggerActivation:
		def.Enabled = proto.Bool(true)
	}
	// Pausing must remain possible even if the workflow was deleted or its
	// setup broke. Like the app's pause RPC, it needs ownership, not setup.
	if operation == tools.ToolPauseTrigger {
		if hasEdits(p) {
			return nil, tools.ActivationPreview{}, none, refused("pause_trigger only accepts trigger_id")
		}
		copy := *existing
		copy.ProjectName = ""
		copy.DaemonName = ""
		saved, _ := json.Marshal(copy) // memory-only digest material
		safe, _ := automationpolicy.SafeJSON(&copy)
		machineName := existing.DaemonName
		if machine, e := s.deps.Repo.GetDaemon(ctx, existing.DaemonID); e == nil && machine != nil {
			if machine.Name != "" {
				machineName = machine.Name
			}
		}
		title := fmt.Sprintf("Pause activation %s (%s). Owner: %s. Machine: %s (id %s). No future scheduled/event runs until enabled. Saved configuration: %s", "(name withheld)", existing.ID, user, machineName, existing.DaemonID, safe)
		hash := sha256.Sum256(append([]byte(title), saved...))
		revision := time.Time{}
		if existing != nil {
			revision = existing.UpdatedAt
		}
		if len(title) > automationpolicy.MaxDisplayBytes {
			return nil, tools.ActivationPreview{}, none, refusedPrecondition("Activation approval display size limit exceeded")
		}
		// Pausing only reduces power: never a card, whatever the setting.
		decision := automationpolicy.Decide(automationpolicy.ApprovalAlways, automationpolicy.OperationPause, nil, nil)
		return def, tools.ActivationPreview{Title: title, Hash: fmt.Sprintf("%x", hash), Revision: revision}, decision, nil
	}
	// Deleting, like pausing, needs ownership, not setup: an activation whose
	// workflow was deleted or broke must still be removable. It cannot be
	// undone, so it always needs an approval (automationpolicy.Decide): a
	// card, or the owner's standing one under skip_all, which this
	// activation's own project and org must allow too.
	if operation == tools.ToolDeleteTrigger {
		if hasEdits(p) {
			return nil, tools.ActivationPreview{}, none, refused("delete_trigger only accepts trigger_id")
		}
		copy := *existing
		copy.ProjectName = ""
		copy.DaemonName = ""
		saved, _ := json.Marshal(copy) // memory-only digest material
		safe, _ := automationpolicy.SafeJSON(&copy)
		machineName := existing.DaemonName
		if machine, e := s.deps.Repo.GetDaemon(ctx, existing.DaemonID); e == nil && machine != nil {
			if machine.Name != "" {
				machineName = machine.Name
			}
		}
		decision := automationpolicy.Decide(automationpolicy.ApprovalAlways, automationpolicy.OperationDelete, nil, nil)
		title := fmt.Sprintf("Delete activation %s (%s) of workflow %s. Owner: %s. Machine: %s (id %s). Approval needed: %s Saved configuration: %s", "(name withheld)", existing.ID, discloseScope(existing.Workflow), user, machineName, existing.DaemonID, decision.Reason, safe)
		if len(title) > automationpolicy.MaxDisplayBytes {
			return nil, tools.ActivationPreview{}, none, refusedPrecondition("Activation approval display size limit exceeded")
		}
		// The saved row (with its revision) is in the hash: an activation
		// edited after the card was raised needs a new one.
		hash := sha256.Sum256(append([]byte(title), saved...))
		return def, tools.ActivationPreview{Title: title, Hash: fmt.Sprintf("%x", hash), Revision: existing.UpdatedAt, Projects: []string{existing.ProjectID}, Orgs: []string{ptr.From(existing.OrgID)}}, decision, nil
	}
	if operation == tools.ToolEnableTrigger && hasEdits(p) {
		return nil, tools.ActivationPreview{}, none, refused("enable_trigger only accepts trigger_id; use update_trigger_activation to edit")
	}
	if operation != tools.ToolCreateTriggerActivation && operation != tools.ToolUpdateTriggerActivation && operation != tools.ToolEnableTrigger {
		return nil, tools.ActivationPreview{}, none, refused("unknown activation operation")
	}
	row, err := s.activationRow(ctx, user, def, existing)
	if err != nil {
		return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("activation settings rejected ("+svcerr.Code(err).String()+")", err)
	}
	row.Enabled = def.Enabled == nil || *def.Enabled
	if operation != tools.ToolPauseTrigger {
		if err = s.refreshTriggerAccess(ctx, row); err != nil {
			return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("integration access could not be refreshed ("+svcerr.Code(err).String()+")", err)
		}
	}
	wf, err := launch.ResolveValidatedRunWorkflowOn(ctx, s.deps.Repo, launch.AutomationScope(user, def.ProjectId, s.workflowMachine(ctx, user, def)), def.Workflow)
	if err != nil {
		return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("workflow not found in this project, or it does not validate", err)
	}
	wt := triggers.FindDeclaredTrigger(wf, def.GetWorkflowTrigger())
	if wt == nil {
		return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("workflow does not declare that trigger", svcerr.NotFound("declared trigger"))
	}
	if operation != tools.ToolPauseTrigger {
		_, err = s.checkReachability(ctx, user, wf, wt, &pb.EnableWorkflowRequest{ConnectionIds: map[string]string{wt.GetIntegration().GetIntegration(): def.GetConnectionId()}, ActingIdentity: def.ActingIdentity}, row)
		if err != nil {
			return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("an integration input's values are not reachable with the connected account", err)
		}
	}
	// Include the full resolved graph: tools, permissions, sources and inputs.
	// A workflow or activation changed while waiting must be approved again.
	machineName := "No machine (server-only)"
	var pool *agentPool
	if row.MachinePoolID != "" {
		// Its runs go to the pool's members, which must all be the
		// caller's: that is what keeps a re-point to the pool from
		// widening the activation's power (rowCapabilities).
		if pool, err = s.ownAgentPool(ctx, user, row.MachinePoolID); err != nil {
			return nil, tools.ActivationPreview{}, none, err
		}
		machineName = pool.disclosure()
	} else if !row.NoMachine {
		machine, e := s.deps.Repo.GetDaemon(ctx, row.DaemonID)
		if e != nil {
			return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("machine not found", e)
		}
		machineName = machine.Name
		if machineName == "" && machine.Hostname != nil {
			machineName = *machine.Hostname
		}
	}
	// Resolve the default connection before approval, so a changed default
	// cannot silently redirect a previously approved activation.
	// An org GitHub App installation is carried too: it has no ConnectionID,
	// and dropping it would apply the activation unbound.
	def.ConnectionId = effectiveConnectionID(row)
	// The orgs the activation belongs to (the row's, and the existing
	// trigger's when it is another): a gated tool is named only to an owner
	// entitled in all of them, and a set that cannot be resolved names none.
	orgs, orgsErr := s.activationOrgs(ctx, user, def.ProjectId, row, existing)
	closure, err := s.activationSnapshot(ctx, user, def, wf, func() ([]string, error) { return orgs, orgsErr })
	if err != nil {
		return nil, tools.ActivationPreview{}, none, tools.RefuseActivation("workflow dependencies could not be resolved for approval ("+svcerr.Code(err).String()+")", err)
	}
	definition := canonicalProto(def)
	// Volatile names/health are not authorization inputs; configuration and its
	// revision are. Holding the saved revision in the hash detects an edit.
	var previous any
	if existing != nil {
		copy := *existing
		copy.ProjectName = ""
		copy.DaemonName = ""
		previous = struct {
			Definition *core.Trigger
			UpdatedAt  time.Time
		}{Definition: &copy, UpdatedAt: existing.UpdatedAt}
	}
	before, _ := json.Marshal(previous)
	// The owner's approval setting decides whether this change needs a card:
	// under on_capability_change, only one that widens what the activation
	// can do (automationpolicy.Decide). The decision is recomputed inside the
	// apply transaction, so it binds as tightly as the card's hash.
	mode, err := s.approvalMode(ctx, user, def.ProjectId, existing, orgs, orgsErr)
	if err != nil {
		return nil, tools.ActivationPreview{}, none, err
	}
	next := automationpolicy.Capabilities{}
	next.Add(closure.Capabilities.Sorted()...)
	next.Add(rowCapabilities(row)...)
	var base automationpolicy.Capabilities
	if existing != nil {
		base = s.savedCapabilities(ctx, user, existing)
		next.Add(frequencyCapability(existing, row))
	}
	decision := automationpolicy.Decide(mode, approvalOperation(operation), base, next)
	// No raw configuration is ever a card title. Hash the full canonical
	// dependency closure in memory, display only the allowlisted projection.
	raw, err := activationApprovalRaw(definition, string(before), closure)
	if err != nil || len(raw) > maxApprovalSnapshotBytes {
		return nil, tools.ActivationPreview{}, none, refusedPrecondition("Activation approval snapshot size limit exceeded")
	}
	safe, _ := automationpolicy.SafeJSON(row)
	connection, _ := closure.Connection.(*core.Connection)
	workflowTitle := wf.GetTitle()
	if strings.TrimSpace(workflowTitle) == "" {
		workflowTitle = def.Workflow
	}
	title := activationCard{
		Operation:    operation,
		Workflow:     workflowTitle,
		Reason:       decision.Reason,
		Row:          row,
		Inputs:       closure.EffectiveInputs,
		Connection:   connection,
		MachineName:  machineName,
		Pool:         pool,
		Capabilities: next.Sorted(),
		Summary:      closure.Summary,
		SafeRow:      safe,
	}.String()
	if len(title) > automationpolicy.MaxDisplayBytes {
		return nil, tools.ActivationPreview{}, none, refusedPrecondition("Activation approval display size limit exceeded")
	}
	revision := time.Time{}
	if existing != nil {
		revision = existing.UpdatedAt
	}
	return def, tools.ActivationPreview{Title: title, Hash: activationApprovalHash(raw, title), Revision: revision}, decision, nil
}

// activationApprovalRaw is the canonical, memory-only form of what a card
// approves: the definition, the row it replaces, and the full dependency
// closure (including the org set its gated tools were judged in).
func activationApprovalRaw(definition, previous string, closure *activationSnapshot) ([]byte, error) {
	return json.Marshal(struct {
		Definition string
		Previous   string
		Closure    *activationSnapshot
	}{definition, previous, closure})
}

// activationApprovalHash is the card's hash: the approval binds to it.
func activationApprovalHash(raw []byte, title string) string {
	hash := sha256.Sum256(append(raw, []byte(title)...))
	return fmt.Sprintf("%x", hash)
}

// ManageActivation always revalidates the preview before calling the app RPC.
//
// Whether it needs an approved card is the owner's automation-approvals
// setting, decided again here under the dependency locks: a change the policy
// approves applies without one, from an attended or an unattended run, and is
// recorded in the activation's audit log with the policy and the capabilities
// it added and removed. Pausing never needs one.
func (s *Service) ManageActivation(ctx context.Context, user, operation string, p tools.ActivationParams, approvedHash string) (tools.TriggerSummary, error) {
	// Serializable snapshot + dependency locks bind all app re-resolutions
	// to the approved dependency set. A row revision
	// check alone does not protect mutable workflows, presets or connections.
	// Deleting and pausing read none of those, and run lock-based at READ
	// COMMITTED instead (activationTxPolicy).
	var result tools.TriggerSummary
	var effects *activationEffects
	// Preparing refreshes the owner's provider access, and so does the app
	// RPC it then calls (CreateTrigger, UpdateTrigger, SetTriggerEnabled):
	// one refresh per activation is as fresh as it needs, so the RPC reuses
	// the first, and so do the transaction's retries.
	ctx = withAccessRefreshMemo(ctx)
	ownRow := ownRowOperation(operation)
	err := s.deps.Repo.RunTx(ctx, activationTxPolicy(operation), func(txCtx context.Context) error {
		project := p.ProjectID
		if p.TriggerID != "" {
			existing, err := s.ownedTrigger(context.WithValue(txCtx, auth.UserIDContextKey, user), p.TriggerID)
			if err != nil {
				return err
			}
			if project == "" {
				project = existing.ProjectID
			}
		}
		if err := s.deps.TriggerWrites.LockActivationDependencies(txCtx, user, project); err != nil {
			return svcerr.Wrap(err)
		}
		if ownRow && p.TriggerID != "" {
			// After the dependency locks, in the order every trigger writer
			// takes them (projects, then the trigger row). A missing
			// trigger_id is refused by prepareAgentActivation below.
			if err := s.deps.Triggers.LockTrigger(txCtx, p.TriggerID); err != nil {
				return triggerDBError("lock trigger", err)
			}
		}
		effects = &activationEffects{}
		txCtx = context.WithValue(txCtx, activationEffectsKey{}, effects)
		var err error
		result, err = s.manageActivationAtomic(txCtx, user, operation, p, approvedHash)
		return err
	})
	if err != nil {
		return tools.TriggerSummary{}, err
	}
	for _, effect := range effects.pending {
		if err := effect(ctx); err != nil {
			return tools.TriggerSummary{}, svcerr.FailedPrecondition("Activation configuration committed, but external reconciliation failed; inspect the activation before retrying")
		}
	}
	return result, nil
}

// ownRowOperation reports whether operation decides on the activation's own
// row alone: deleting and pausing need ownership, not setup
// (prepareAgentActivationDecided), so their card covers the saved row and the
// name of its machine, never the workflow, presets or connections an edit
// re-resolves.
func ownRowOperation(operation string) bool {
	return operation == tools.ToolDeleteTrigger || operation == tools.ToolPauseTrigger
}

// activationTxPolicy is the isolation ManageActivation applies operation at.
//
// Creating, updating and enabling re-resolve a dependency closure (workflow
// drafts, presets, connections, settings) that the card's hash binds, and run
// SERIALIZABLE so the closure they read is the one they commit against.
//
// Deleting and pausing run at READ COMMITTED. One turn makes many of them at
// once, each on a different activation of one owner (prod chat 4d6e6e12 made
// 14 delete_trigger calls), and under SERIALIZABLE the overlapping reads of
// the owner's rows and the deletes' cascades aborted each other with 40001
// for all seven attempts. Snapshot isolation buys them nothing, because every
// input of their decision is row-locked before it is read:
//   - the dependency rows by LockActivationDependencies (FOR SHARE, so
//     concurrent activations of one owner never wait on each other);
//   - the activation's row by LockTrigger (FOR UPDATE), taken before the
//     card's hash is recomputed. Each statement after it sees the latest
//     committed row, which no one can change until this commits: a card
//     approved for a revision that has since changed fails the hash check,
//     and none can change between the check and the delete or pause.
//
// Different activations take different trigger locks, so parallel deletes
// and pauses never wait on, or abort, each other. The full attempt budget
// keeps the Repo ladder for a deadlock (40P01).
func activationTxPolicy(operation string) orm.TxPolicy {
	if ownRowOperation(operation) {
		return orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted)
	}
	return orm.Serializable.WithRetryOn(store.RetryTxAborted)
}

func (s *Service) manageActivationAtomic(ctx context.Context, user, operation string, p tools.ActivationParams, approvedHash string) (tools.TriggerSummary, error) {
	def, preview, decision, err := s.prepareAgentActivation(ctx, user, operation, p)
	if err != nil {
		return tools.TriggerSummary{}, err
	}
	if decision.CardRequired {
		if automationpolicy.From(ctx).Unattended {
			return tools.TriggerSummary{}, svcerr.PermissionDenied(automationpolicy.Refusal())
		}
		if approvedHash == "" {
			if operation == tools.ToolDeleteTrigger {
				return tools.TriggerSummary{}, svcerr.PermissionDenied(tools.DeleteApprovalRequiredMessage)
			}
			return tools.TriggerSummary{}, svcerr.PermissionDenied(tools.ApprovalRequiredMessage)
		}
		if approvedHash != preview.Hash {
			return tools.TriggerSummary{}, svcerr.FailedPrecondition("The activation or workflow changed after approval. Request a new approval; nothing was changed.")
		}
	}
	notice := ""
	if operation != tools.ToolDeleteTrigger {
		var existing *core.Trigger
		if operation != tools.ToolCreateTriggerActivation {
			if existing, err = s.ownedTrigger(context.WithValue(ctx, auth.UserIDContextKey, user), p.TriggerID); err != nil {
				return tools.TriggerSummary{}, err
			}
		}
		if operation == tools.ToolPauseTrigger {
			notice = s.pauseNotice(ctx, user, existing)
		} else if err := s.refuseBeyondSession(ctx, user, existing, def); err != nil {
			return tools.TriggerSummary{}, err
		}
	}
	ctx = automationpolicy.WithApproval(ctx, automationpolicy.Approval{How: decision.AuditHow(approvalOperation(operation)), Added: decision.Added, Removed: decision.Removed})
	ctx = context.WithValue(ctx, auth.UserIDContextKey, user)
	if !preview.Revision.IsZero() {
		ctx = automationpolicy.WithRevision(ctx, preview.Revision)
	}
	if operation == tools.ToolDeleteTrigger {
		// The same RPC `reliant trigger delete` calls. It drops the schedule
		// before the row; should this transaction then roll back, the row
		// survives without a schedule, which only stops it firing until the
		// next Sync (DeleteTrigger's own ordering argument).
		if _, err := s.DeleteTrigger(ctx, connect.NewRequest(&pb.DeleteTriggerRequest{Id: p.TriggerID})); err != nil {
			return tools.TriggerSummary{}, err
		}
		return tools.TriggerSummary{ID: p.TriggerID, Name: def.GetName(), Workflow: def.GetWorkflow(), WorkflowTrigger: def.GetWorkflowTrigger(), ProjectID: def.GetProjectId(), DaemonID: def.GetDaemonId(), ConnectionID: def.GetConnectionId()}, nil
	}
	var out *pb.Trigger
	switch operation {
	case tools.ToolCreateTriggerActivation:
		response, e := s.CreateTrigger(ctx, connect.NewRequest(&pb.CreateTriggerRequest{Trigger: def}))
		err = e
		if e == nil {
			out = response.Msg.Trigger
		}
	case tools.ToolUpdateTriggerActivation:
		response, e := s.UpdateTrigger(ctx, connect.NewRequest(&pb.UpdateTriggerRequest{Id: p.TriggerID, Trigger: def}))
		err = e
		if e == nil {
			out = response.Msg.Trigger
		}
	case tools.ToolEnableTrigger, tools.ToolPauseTrigger:
		response, e := s.SetTriggerEnabled(ctx, connect.NewRequest(&pb.SetTriggerEnabledRequest{Id: p.TriggerID, Enabled: operation == tools.ToolEnableTrigger}))
		err = e
		if e == nil {
			out = response.Msg.Trigger
		}
	default:
		return tools.TriggerSummary{}, svcerr.InvalidArgument("unknown activation operation")
	}
	if err != nil {
		return tools.TriggerSummary{}, err
	}
	summary := tools.TriggerSummary{ID: out.Id, Name: out.Name, Workflow: out.Workflow, WorkflowTrigger: out.GetWorkflowTrigger(), Enabled: out.Enabled, ProjectID: out.ProjectId, DaemonID: out.DaemonId, NoMachine: out.NoMachine, MachinePoolID: out.GetMachinePoolId(), MachinePoolName: out.GetMachinePoolName(), PlacementPriority: out.PlacementPriority, Concurrency: activationConcurrencySummary(out.GetConcurrency()), ConnectionID: out.GetConnectionId(), Params: tools.TriggerParams(out.GetParams())}
	summary.Notice = notice
	summary.SetSchedule(out)
	if summary.MachinePoolID != "" {
		if pool, e := s.ownAgentPool(ctx, user, summary.MachinePoolID); e == nil {
			summary.MachinePoolName = pool.Name
			members := len(pool.Members)
			summary.MachinePoolMembers = &members
		}
		return summary, nil
	}
	machineName := out.DaemonName
	if out.DaemonId != "" {
		if machine, e := s.deps.Repo.GetDaemon(ctx, out.DaemonId); e == nil {
			machineName = machine.Name
			if machineName == "" && machine.Hostname != nil {
				machineName = *machine.Hostname
			}
		}
	}
	summary.DaemonName = machineName
	return summary, nil
}
