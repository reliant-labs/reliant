// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runstateproto"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// Conversion between the wire shape and the stored row lives here rather than
// in the handler so the fire path, the CLI and the handler all agree on one
// mapping — in particular on what an unset overlap or timezone means.

// ScheduleConfigFromProto reads a ScheduleSource into the stored config shape.
func ScheduleConfigFromProto(src *reliantv1.ScheduleSource) core.ScheduleConfig {
	return triggerspec.ScheduleConfigFromProto(src)
}

// scheduleConfigToProto is the reverse. It renders the DEFAULTS explicitly
// rather than echoing the empty strings that were stored: a client showing a
// trigger should see "UTC" and "skip", which is what the trigger actually
// does, not blanks it has to know how to interpret. The zone "owner" is
// returned as stored: it follows the person, and a client says so.
func scheduleConfigToProto(cfg core.ScheduleConfig) *reliantv1.ScheduleSource {
	src := &reliantv1.ScheduleSource{
		Cron:     cfg.Cron,
		Timezone: cfg.Timezone,
		Overlap:  overlapToProto(cfg.Overlap),
	}
	if src.Timezone == "" {
		src.Timezone = "UTC"
	}
	if cfg.Interval != "" {
		interval := cfg.Interval
		src.Interval = &interval
	}
	catchup := cfg.CatchupWindow
	if catchup == "" {
		catchup = DefaultCatchupWindow.String()
	}
	src.CatchupWindow = &catchup
	return src
}

func ownScheduleToProto(own core.OwnSchedule) *reliantv1.ActivationSchedule {
	out := &reliantv1.ActivationSchedule{Cron: own.Cron, Timezone: own.Timezone}
	if own.Interval != "" {
		interval := own.Interval
		out.Interval = &interval
	}
	return out
}

func overlapToProto(overlap string) reliantv1.TriggerOverlapPolicy {
	if overlap == core.ScheduleOverlapAllow {
		return reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_ALLOW
	}
	return reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_SKIP
}

// ToProto renders a stored trigger. nextFireAt, firings and reg are the
// read-only projections the caller resolved; any may be empty.
//
// firings is the trigger's recent window, newest first; the newest becomes
// last_event and the whole window yields health. reg is a polled trigger's
// source state, or an alerting webhook's alert connection, folded into health
// (WithSource, WithAlertConnection).
func ToProto(t *core.Trigger, nextFireAt *time.Time, firings []*core.TriggerEventWithRun, reg *core.TriggerRegistration) (*reliantv1.Trigger, error) {
	params, err := paramsToProto(t.Params)
	if err != nil {
		return nil, fmt.Errorf("trigger %s params: %w", t.ID, err)
	}

	out := &reliantv1.Trigger{
		Id:                t.ID,
		Name:              t.Name,
		ProjectId:         t.ProjectID,
		OrgId:             t.OrgID,
		WorktreeId:        t.WorktreeID,
		Enabled:           t.Enabled,
		PausedReason:      pausedReason(t),
		Workflow:          t.Workflow,
		Presets:           t.Presets,
		Params:            params,
		Message:           t.Message,
		DaemonId:          t.DaemonID,
		NoMachine:         t.NoMachine,
		MachinePoolId:     t.MachinePoolID,
		MachinePoolName:   t.MachinePoolName,
		PlacementPriority: t.PlacementPriority,
		Concurrency:       ConcurrencyToProto(t.Concurrency),
		ActingIdentity:    ActingIdentityToProto(t.ActingIdentity),
		// Always the stored value: a trigger with no stamp reads ANY.
		UnattendedFunding: UnattendedFundingToProto(t.UnattendedFunding),
		NotifyOnComplete:  t.NotifyOnComplete,
		ProjectName:       t.ProjectName,
		DaemonName:        t.DaemonName,
		MachineState:      t.MachineState,
		Health:            WithAlertConnection(WithSource(ComputeHealth(firings), reg, time.Now()), t, reg),
		Filter:            t.Filter,
		ConnectionId:      t.ConnectionID,
		WorkflowTrigger:   t.WorkflowTrigger,
		CreatedAt:         t.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:         t.UpdatedAt.UTC().Format(time.RFC3339),
	}

	if err := sourceToProto(t, out); err != nil {
		return nil, err
	}

	if nextFireAt != nil {
		next := nextFireAt.UTC().Format(time.RFC3339)
		out.NextFireAt = &next
	}
	if len(firings) > 0 {
		ev, err := EventWithRunToProto(firings[0])
		if err != nil {
			return nil, err
		}
		out.LastEvent = ev
	}
	return out, nil
}

// EventToProto renders one firing.
func EventToProto(ev *core.TriggerEvent) (*reliantv1.TriggerEvent, error) {
	payload, err := structpb.NewStruct(ev.Payload)
	if err != nil {
		// The payload is recorded verbatim at fire time and is informational,
		// so a value that will not round-trip must not make the whole event
		// unreadable — that would hide the outcome, which is the part that
		// matters.
		payload = nil
	}
	fireID := ""
	switch ev.Kind {
	case core.TriggerEventKindSchedule:
		fireID = ev.DedupeKey
	case core.TriggerEventKindWebhook, core.TriggerEventKindIntegration, core.TriggerEventKindWorkflowEvent,
		core.TriggerEventKindRecordDue:
		fireID = EventFireWorkflowID(ev.ID)
	}
	return &reliantv1.TriggerEvent{
		FireWorkflowId:    fireID,
		Id:                ev.ID,
		TriggerId:         ev.TriggerID,
		Kind:              eventKindToProto(ev.Kind),
		OccurredAt:        ev.OccurredAt.UTC().Format(time.RFC3339),
		Outcome:           outcomeToProto(ev.Outcome),
		OutcomeDetail:     ev.OutcomeDetail,
		ChatId:            ev.ChatID,
		Payload:           payload,
		Sender:            senderToProto(ev.Sender),
		Definition:        DefinitionToProto(ev.Definition),
		PlacementPriority: ev.PlacementPriority,
	}, nil
}

// DefinitionToProto renders the definition a firing resolved; nil stays unset.
func DefinitionToProto(d *core.TriggerEventDefinition) *reliantv1.TriggerEventDefinition {
	if d == nil {
		return nil
	}
	return &reliantv1.TriggerEventDefinition{
		Workflow: d.Workflow, Source: d.Source, Path: d.Path,
		DaemonId: d.DaemonID, DaemonName: d.Machine,
		Repo: d.Repo, Branch: d.Branch, Commit: d.Commit, Dirty: d.Dirty,
		ContentHash: d.ContentHash, Error: d.Error, Summary: d.Describe(), CatalogPin: d.CatalogPin,
	}
}

// senderToProto renders trigger.sender; nil stays unset.
func senderToProto(s *core.TriggerSender) *reliantv1.TriggerSender {
	if s == nil {
		return nil
	}
	return &reliantv1.TriggerSender{Kind: string(s.Kind), Id: s.ID, DisplayName: s.DisplayName, Verified: s.Verified}
}

// EventWithRunToProto renders one firing together with the run it launched.
func EventWithRunToProto(ev *core.TriggerEventWithRun) (*reliantv1.TriggerEvent, error) {
	out, err := EventToProto(ev.Event)
	if err != nil {
		return nil, err
	}
	if ev.Run != nil {
		out.Run = &reliantv1.TriggerEventRun{
			DisplayState: reliantv1.RunDisplayState(ev.Run.DisplayState),
			Title:        ev.Run.Title,
			State:        reliantv1.WorkflowState(ev.Run.RootStatus.State),
			StopReason:   reliantv1.WorkflowStopReason(ev.Run.RootStatus.StopReason),
			RunOutcome:   runstateproto.Outcome(ev.Event.RunOutcome),
		}
	}
	return out, nil
}

func eventKindToProto(kind core.TriggerEventKind) reliantv1.TriggerEventKind {
	switch kind {
	case core.TriggerEventKindChatStart:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_CHAT_START
	case core.TriggerEventKindSchedule:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_SCHEDULE
	case core.TriggerEventKindAgentStartRun:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_AGENT_START_RUN
	case core.TriggerEventKindBuilderTest:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_BUILDER_TEST
	case core.TriggerEventKindWebhook:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_WEBHOOK
	case core.TriggerEventKindIntegration:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_INTEGRATION
	case core.TriggerEventKindWorkflowEvent:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_WORKFLOW_EVENT
	case core.TriggerEventKindManualRun:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_MANUAL_RUN
	case core.TriggerEventKindCLIRun:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_CLI_RUN
	case core.TriggerEventKindRecordDue:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_RECORD_DUE
	default:
		return reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_UNSPECIFIED
	}
}

func outcomeToProto(outcome core.TriggerEventOutcome) reliantv1.TriggerEventOutcome {
	switch outcome {
	case core.TriggerEventLaunched:
		return reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED
	case core.TriggerEventSkipped:
		return reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_SKIPPED
	case core.TriggerEventFailed:
		return reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_FAILED
	case core.TriggerEventPending:
		return reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_PENDING
	default:
		return reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_UNSPECIFIED
	}
}

// ParamsFromProto converts wire params to the stored shape.
func ParamsFromProto(params map[string]*structpb.Value) map[string]any {
	if len(params) == 0 {
		return nil
	}
	out := make(map[string]any, len(params))
	for k, v := range params {
		out[k] = v.AsInterface()
	}
	return out
}

// ActingIdentityToProto maps a stored identity onto the wire. A stored row is
// never empty, but an unset value (a fixture, a row read through a path that
// predates the column) reads as the owner, which is what it has always meant.
func ActingIdentityToProto(i core.ActingIdentity) reliantv1.ActingIdentity {
	if i.OrOwner() == core.ActingIdentityApp {
		return reliantv1.ActingIdentity_ACTING_IDENTITY_APP
	}
	return reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER
}

// ActingIdentityFromProto maps the wire value onto a stored identity.
// UNSPECIFIED is "not chosen", reported as ok=false so a caller can apply its
// own default (the owner on create, unchanged on update).
func ActingIdentityFromProto(i reliantv1.ActingIdentity) (core.ActingIdentity, bool) {
	switch i {
	case reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER:
		return core.ActingIdentityOwner, true
	case reliantv1.ActingIdentity_ACTING_IDENTITY_APP:
		return core.ActingIdentityApp, true
	default:
		return "", false
	}
}

// UnattendedFundingToProto maps a stored stamp onto the wire: always ANY or
// ORG_ONLY, and ANY for a trigger that predates the stamp (NULL) or has no
// org, which is how it runs (org-provider-accounts §11.3, I4).
func UnattendedFundingToProto(f core.UnattendedFunding) reliantv1.UnattendedFunding {
	if f.OrgOnly() {
		return reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ORG_ONLY
	}
	return reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ANY
}

// UnattendedFundingFromProto reads a requested stamp; chosen is false for
// UNSPECIFIED, the default rule.
func UnattendedFundingFromProto(f reliantv1.UnattendedFunding) (core.UnattendedFunding, bool) {
	switch f {
	case reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ORG_ONLY:
		return core.UnattendedFundingOrgOnly, true
	case reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ANY:
		return core.UnattendedFundingAny, true
	default:
		return "", false
	}
}

// StoredDefinition is the definition t (a read of the trigger) has now, to
// send back in an update that changes one field: UpdateTrigger replaces the
// whole row. `reliant trigger update <t> --org-accounts-only` sends it with
// only the funding stamp changed.
// Enabled is left unset (unchanged), an activation names its declaration
// rather than a source, and its filter is the declaration's, not the row's.
// The write-only webhook secret is left unset, which keeps the stored one
// (Service.writeWebhookCredentials changes it only when the definition sets
// one, or turns signatures off), and an update never re-issues the webhook
// token.
func StoredDefinition(t *reliantv1.Trigger) *reliantv1.TriggerDefinition {
	def := &reliantv1.TriggerDefinition{
		Name:             t.GetName(),
		ProjectId:        t.GetProjectId(),
		WorktreeId:       t.WorktreeId,
		Workflow:         t.GetWorkflow(),
		Presets:          t.GetPresets(),
		Params:           t.GetParams(),
		Message:          t.GetMessage(),
		DaemonId:         t.GetDaemonId(),
		NoMachine:        t.GetNoMachine(),
		MachinePoolId:    t.GetMachinePoolId(),
		NotifyOnComplete: t.GetNotifyOnComplete(),
		ConnectionId:     t.ConnectionId,
		ActingIdentity:   t.GetActingIdentity(),
	}
	if name := t.GetWorkflowTrigger(); name != "" {
		def.Source = &reliantv1.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: name}
		return def
	}
	def.Filter = t.GetFilter()
	switch src := t.GetSource().(type) {
	case *reliantv1.Trigger_Schedule:
		def.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: src.Schedule}
	case *reliantv1.Trigger_Webhook:
		def.Source = &reliantv1.TriggerDefinition_Webhook{Webhook: src.Webhook}
	case *reliantv1.Trigger_Integration:
		def.Source = &reliantv1.TriggerDefinition_Integration{Integration: src.Integration}
	case *reliantv1.Trigger_WorkflowEvent:
		def.Source = &reliantv1.TriggerDefinition_WorkflowEvent{WorkflowEvent: src.WorkflowEvent}
	case *reliantv1.Trigger_RecordDue:
		def.Source = &reliantv1.TriggerDefinition_RecordDue{RecordDue: src.RecordDue}
	}
	return def
}
