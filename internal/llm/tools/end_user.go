// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// What an end user's run may do is a closed list: every registered tool has
// one of the classes below, and one that has none is not available to such a
// run (TestEveryToolIsDecidedForEndUsers fails for it). A run without an end
// user is not affected by any of it.

// endUserAccess is one tool's class in an end user's run.
type endUserAccess int

const (
	// endUserUndecided: nobody has decided. Withheld.
	endUserUndecided endUserAccess = iota
	// endUserOpen: given as to any run, within the node's declaration.
	endUserOpen
	// endUserMachine: reads or changes a machine.
	endUserMachine
	// endUserNamed: only when the workflow writes the tool's exact name. A
	// tag, a glob, "*" and load_tool alone never reach it.
	endUserNamed
	// endUserStep: a workflow step may run it; an agent never has it.
	endUserStep
	// endUserNever: not available, however it is named.
	endUserNever
)

// endUserToolClasses is the class of every registry tool that is not an
// integration's (those are classed by integration, below).
var endUserToolClasses = buildEndUserToolClasses(map[endUserAccess][]string{
	// The thread tree's own plans, questions and sub-agents, static
	// reference, the public web, and the run's own attachments.
	endUserOpen: {
		ToolAddTask, ToolCreatePlan, ToolCreateSubtask, ToolGetPlan, ToolListReadyTasks, ToolListTasks,
		ToolUpdatePlan, ToolUpdateTask, ToolAddDependency, ToolRemoveDependency,
		ToolCELEval, ToolGetCELReference, ToolGetPreset, ToolGetSchema, ToolGetWorkflowSuggestions, ToolListPresets,
		ToolAskUser, ToolListPendingQuestions, ToolWithdrawQuestion,
		ToolFetch, ToolSourcegraph, ToolWebSearch,
		ToolSpawn, ToolSpawnSend, ToolSpawnStatus, ToolSpawnStop,
		ToolLoadTool, ToolSkill,
		ToolGenerateImage, ToolGenerateVideo, ToolReadAttachment,
	},
	endUserMachine: {
		ToolCodeContext, ToolComponentLibrary, ToolEdit, ToolFindReplace, ToolMetadataWriter, ToolMoveCode,
		ToolProjectAnalyzer, ToolProveTest, ShellToolName, ToolShellKill, ToolShellList, ToolShellOutput,
		ToolShellWait, ToolView, ToolWaitForMachine, ToolWrite,
		ToolAttachFile, ToolPresentImage, ToolSaveAttachment,
	},
	// list_runs and get_run answer with this end user's runs only; notify
	// writes into the Inbox.
	endUserNamed: {ToolGetRun, ToolListRuns, ToolNotify},
	// The model would pick the new run's workflow and inputs. A step may,
	// when the workflow wrote which workflow it starts (endUserStepTargets).
	endUserStep: {ToolStartRun},
	endUserNever: {
		// Go-to-market.
		ToolAckGtmCrmSync, ToolAttachGtmAsset, ToolCheckGtmClaims, ToolClaimGtmWork, ToolCreateGtmShareLink,
		ToolFilterNewGtmProspects, ToolFilterNewGtmSignals, ToolFinishGtmWork, ToolGetGtmCampaignBrief,
		ToolGetGtmDraftingBrief, ToolGetGtmEventFinderConfig, ToolGetGtmPositioning, ToolGetGtmThread,
		ToolGetGtmWorkflowTemplate, ToolLinkGtmEventContact, ToolLinkGtmWorkflow, ToolListGtmAds,
		ToolListGtmAngles, ToolListGtmCalendar, ToolListGtmCampaignSteps, ToolListGtmCampaigns,
		ToolListGtmChannels, ToolListGtmCrmOutbox, ToolListGtmEvents, ToolListGtmFacts, ToolListGtmMetrics,
		ToolListGtmProspects, ToolListGtmSignalMonitors, ToolListGtmSignals, ToolListGtmStrategies,
		ToolListGtmStrategyLibrary, ToolMarkGtmSignalsDigested, ToolParseGtmEventFeed, ToolPlanGtmCrmSetup,
		ToolReadProductAnalytics, ToolRecordGtmPublishPR, ToolRecordGtmReply, ToolResolveGtmCrmStage,
		ToolRunGtmBlogPublisher, ToolSaveGtmAdDraft, ToolSaveGtmAngle, ToolSaveGtmCampaign,
		ToolSaveGtmChannel, ToolSaveGtmEvent, ToolSaveGtmEvents, ToolSaveGtmFact,
		ToolSaveGtmFirstPartySources, ToolSaveGtmItem, ToolSaveGtmMetric, ToolSaveGtmPositioning,
		ToolSaveGtmProspect, ToolSaveGtmSignalMonitor, ToolSaveGtmSignals, ToolSaveGtmStrategy,
		ToolSendGtmEmail, ToolSetGtmProspectStatus, ToolSyncGtmAdResults, ToolUpdateGtmCampaignStep,
		// The organization's shared tasks and goals.
		ToolListWork, ToolGetWorkTask, ToolSaveWorkTask, ToolMoveWorkTask, ToolCommentWorkTask, ToolLinkWorkTask, ToolListWorkGoals, ToolSaveWorkGoal, ToolClaimWorkTask, ToolFinishWorkClaim,
		// Saved workflows and scenarios.
		ToolCreateWorkflow, ToolDeleteScenario, ToolEditScenario, ToolEditWorkflow, ToolGetWorkflow,
		ToolListScenarios, ToolListWorkflows, ToolRunScenario, ToolViewScenario, ToolWriteScenario,
		ToolWriteWorkflow,
		// Automations.
		ToolCreateTriggerActivation, ToolDeleteTrigger, ToolDraftAutomation, ToolEnableTrigger, ToolFireTrigger,
		ToolListTriggerEvents, ToolListTriggers, ToolPauseTrigger, ToolStopChangeArm, ToolUpdateTriggerActivation,
		// Changes and deploys, machines, waits on GitHub.
		ToolChangeResults, ToolGetChange, ToolListChanges, ToolManageChange,
		ToolListMachines, ToolManageMachine, ToolManageMachinePool, ToolRequestMachine,
		ToolCancelWait, ToolListWaits, ToolWaitFor,
		// Memory, control of other runs, the Inbox list, worktrees.
		ToolRecall, ToolRemember, ToolReviseMemory, ToolControlRun, ToolSendToRun, ToolListInbox, ToolWorktree,
		// Connections, secrets, and requests to admins.
		ToolGetIntegrationSchema, ToolSearchIntegrations, ToolListSecrets, ToolRunWithSecrets,
		ToolProposeConnection, ToolRequestCredential,
		// An end user's words do not belong in Reliant's bug reports.
		ToolReportBug,
	},
})

// endUserIntegrations are the integrations whose actions an end user's run may
// use by name. An integration that is not listed is withheld.
var endUserIntegrations = map[string]bool{
	"apollo": true, "attio": true, "cogny": true, "github": true, "gmail": true, "google_calendar": true,
	"google_chat": true, "google_docs": true, "google_drive": true, "google_sheets": true,
	"google_slides": true, "google_tasks": true, "growth": true, "http": true, "linear": true,
	"sentry": true, "slack": true, "twilio": true,
}

func buildEndUserToolClasses(byClass map[endUserAccess][]string) map[string]endUserAccess {
	classes := map[string]endUserAccess{}
	for class, names := range byClass {
		for _, name := range names {
			classes[name] = class
		}
	}
	return classes
}

// endUserStepTargets are the parameters a step of the step class writes itself:
// which workflow a start runs, in which project and on which machine.
var endUserStepTargets = map[string][]string{ToolStartRun: {"workflow", "project_id", "machine_id"}}

// endUserTargets are the parameters that say where name's call goes.
func endUserTargets(name string) []string {
	if targets, ok := endUserStepTargets[name]; ok {
		return targets
	}
	return toolActions()[name].targets
}

// endUserNoFixedTarget are the actions that write and have no parameter an
// author could fix beforehand: naming them is all an end user's run asks.
// Every other action that writes declares its target_params in its manifest,
// or is withheld (TestEveryWritingActionIsDecidedForEndUsers).
var endUserNoFixedTarget = map[string]bool{
	// An id the run finds, with no parameter that narrows where it may be.
	"linear__comment_create": true, "linear__issue_update": true, "sentry__issue_update": true,
	// Creates something new, or records a row.
	"google_sheets__spreadsheet_create": true, "growth__agent_run_create": true,
	// The connected mailbox's own labels.
	"gmail__create_label": true, "gmail__update_label": true, "gmail__update_message_labels": true,
	// A chat message's read mark, and tasks, by id.
	"google_chat__mark_as_read":   true,
	"google_tasks__complete_task": true, "google_tasks__create_task_list": true,
	"google_tasks__uncomplete_task": true, "google_tasks__undelete_task": true, "google_tasks__update_task": true,
}

// endUserWithheldWriteIntegrations are the integrations whose writes such a
// run does not have. Its reads stay available by name.
var endUserWithheldWriteIntegrations = map[string]bool{
	// Ad platforms: a write fixes at most the account, so the run would pick
	// budgets, bids and audiences. Also the dispatchers that call any tool of
	// any connected provider, named at run time.
	"cogny": true,
}

// endUserWithheldWrites are the writing actions an end user's run does not
// have at all.
var endUserWithheldWrites = map[string]bool{
	// Spend credits.
	"apollo__organizations_search": true, "apollo__people_enrich": true,
	// Remove mail from, or put it back into, the connected mailbox.
	"gmail__trash_message": true, "gmail__trash_thread": true, "gmail__untrash_message": true,
	"gmail__untrash_thread": true, "gmail__mark_message_spam": true, "gmail__mark_thread_spam": true,
	"gmail__unmark_message_spam": true, "gmail__unmark_thread_spam": true,
	// Deletes, a whole series included.
	"google_tasks__delete_task": true,
	// Take a list of free-form edits, which can delete anything there.
	"google_docs__update_doc": true, "google_slides__update_presentation": true,
	// Write formulas, which can send a spreadsheet's contents to any server,
	// and update_spreadsheet deletes sheets. The values.update and
	// values.append actions stay, with value_input_option RAW.
	"google_sheets__update_values": true, "google_sheets__append_values": true,
	"google_sheets__update_formulas": true, "google_sheets__update_spreadsheet": true,
	// Replaces a file's content. Caution, untested: Drive can turn a CSV
	// uploaded over a spreadsheet into its cells, formulas included.
	"google_drive__upload_file_revision": true,
}

// endUserOnlyBound are parameters that decide who gets something or what is
// triggered, and that a call may leave out: the workflow binds them, or the
// run does not set them. One that is also a target need not be bound.
var endUserOnlyBound = map[string][]string{
	"github__check_run_create":  {"conclusion"},
	"github__check_run_update":  {"name", "conclusion"},
	"github__issue_create":      {"labels", "assignees"},
	"github__issue_update":      {"state", "labels", "assignees"},
	"github__pr_review_create":  {"event"},
	"github__pr_update":         {"base", "state"},
	"github__release_create":    {"target_commitish", "draft", "prerelease", "make_latest"},
	"github__release_update":    {"tag_name", "target_commitish", "draft", "prerelease", "make_latest"},
	"github__workflow_dispatch": {"inputs"},

	"gmail__reply":                 {"replyAll"},
	"gmail__send_message":          {"draftId"},
	"gmail__update_message_labels": {"addLabelIds", "removeLabelIds"},

	// An out-of-office event declines the invitations it overlaps.
	"google_calendar__create_event": {"guestPermissions", "visibility", "eventType"},
	"google_calendar__update_event": {"guestPermissions", "visibility", "removedAttendeeEmails"},
	// An update's guest list replaces the old one: an agent may leave it out,
	// and never chooses it.
	"google_calendar__event_update": {"attendees"},
	"google_calendar__event_delete": {"send_updates"},

	// A thread names its own conversation, beside or instead of the one the
	// workflow fixed.
	"google_chat__send_message":                 {"threadId"},
	"google_chat__mark_as_unread":               {"threadId"},
	"google_chat__update_notification_settings": {"threadId"},

	"google_chat__add_membership":      {"memberEmail", "groupEmail", "appId"},
	"google_chat__create_conversation": {"members", "externalUserAllowed"},
	"google_chat__remove_membership":   {"memberEmail", "memberId"},
	"google_chat__update_membership":   {"role"},

	"google_drive__copy_file":   {"parentId"},
	"google_drive__create_file": {"inheritedPermissionsDisabled"},
	"google_drive__share_file":  {"emailAddress", "chatSpaceId", "permissionId"},
	"google_drive__update_file": {"parentId", "writersCanShare", "inheritedPermissionsDisabled", "downloadRestriction", "readOnly"},

	"http__request":        {"headers", "query"},
	"linear__issue_create": {"assignee_id", "state_id", "label_ids", "priority", "project_id", "parent_id"},
	"linear__issue_update": {"assignee_id", "state_id", "add_label_ids", "remove_label_ids"},
	"sentry__issue_update": {"assigned_to", "status", "priority"},
	"twilio__message_send": {"status_callback", "media_url"},
}

// endUserEmptyIsNone are the targets whose empty value says "nobody", or "no
// saved connection". Any other target bound to an empty value is not fixed:
// the vendor then picks, as Gmail answers a reply's sender when `to` is empty.
var endUserEmptyIsNone = map[string]bool{
	"cc": true, "bcc": true, "connection": true,
	"attendees": true, "attendeeEmails": true, "addedAttendees": true, "addedAttendeeEmails": true,
}

// endUserStepMustSet are the targets a step may not leave out, because the
// vendor then chooses: a recipient, a branch, a calendar, a folder or a list.
// Leaving any other target out reaches nobody, changes nothing or fails (one
// that has to hold a certain value is in types.EndUserOnlyValue).
var endUserStepMustSet = map[string][]string{
	"github__content_put": {"branch"},
	// A draft made as a reply may be addressed to the message's sender.
	"gmail__create_draft":               {"to"},
	"gmail__reply":                      {"to"},
	"google_calendar__create_event":     {"calendarId"},
	"google_calendar__delete_event":     {"calendarId"},
	"google_calendar__event_create":     {"calendar_id"},
	"google_calendar__event_delete":     {"calendar_id"},
	"google_calendar__event_update":     {"calendar_id"},
	"google_calendar__respond_to_event": {"calendarId"},
	"google_calendar__update_event":     {"calendarId"},
	"google_drive__create_file":         {"parentId"},
	"google_tasks__create_task":         {"taskListId"},
}

// toolAction is what an end user's run needs to know of an integration action.
type toolAction struct {
	integration string
	mutates     bool
	// targets are the parameters that say where a write goes.
	targets []string
	// params are the parameters the action declares.
	params map[string]bool
}

// toolActions maps every integration action's tool name, agent tool or step
// only, to what decides it.
var toolActions = sync.OnceValue(func() map[string]toolAction {
	byTool := map[string]toolAction{}
	cat, err := catalog.Builtin()
	if err != nil {
		return byTool
	}
	for _, m := range cat.Manifests() {
		for _, a := range m.GetActions() {
			params := map[string]bool{}
			for param := range a.GetParams().GetFields()["properties"].GetStructValue().GetFields() {
				params[param] = true
			}
			byTool[manifest.ToolName(m, a)] = toolAction{integration: m.GetId(), mutates: a.GetMutates(), targets: a.GetTargetParams(), params: params}
		}
	}
	return byTool
})

// endUserClass is name's class in an end user's run. An MCP tool is named: its
// server is one the workflow's author chose.
func endUserClass(name string) endUserAccess {
	if class, decided := endUserToolClasses[name]; decided {
		return class
	}
	if action, ok := toolActions()[name]; ok {
		switch {
		case !endUserIntegrations[action.integration]:
			return endUserUndecided
		case endUserWithheldWrites[name], action.mutates && endUserWithheldWriteIntegrations[action.integration],
			action.mutates && len(action.targets) == 0 && !endUserNoFixedTarget[name]:
			// Or a write nobody has said the target of.
			return endUserNever
		}
		return endUserNamed
	}
	if strings.HasPrefix(name, MCPToolPrefix) {
		return endUserNamed
	}
	return endUserUndecided
}

// endUserRule is why an end user's run may not use name, or reachable. named
// reports that the workflow wrote its exact name. It is the one rule, for an
// agent's tools (Capabilities.exclusion) and for steps (EndUserStepRefusal).
func endUserRule(name string, named, step bool) exclusion {
	switch endUserClass(name) {
	case endUserOpen:
		return reachable
	case endUserNamed:
		if named {
			return reachable
		}
		return excludedEndUserUnnamed
	case endUserStep:
		if step && named {
			return reachable
		}
		if step {
			return excludedEndUserUnnamed
		}
	}
	return excludedEndUser
}

// endUserBindingsAllow reports whether a node's bindings give name: every
// parameter it needs fixed is written and says something, and none only the
// workflow may set comes from a value produced during the run.
func endUserBindingsAllow(name string, in CapabilityInputs) bool {
	var fixed []string
	for _, param := range in.WrittenParams[name] {
		if endUserEmptyIsNone[param] || !slices.Contains(in.EmptyParams[name], param) {
			fixed = append(fixed, param)
		}
	}
	for param := range types.EndUserOnlyValue[name] {
		if !slices.Contains(in.OnlyValueParams[name], param) {
			return false
		}
	}
	return len(endUserUnfixed(name, fixed)) == 0 && !slices.ContainsFunc(endUserOnlyBound[name], func(param string) bool {
		return slices.Contains(in.ProducedParams[name], param)
	})
}

// endUserMustFix are the parameters an end user's run has name only with all
// of them written.
func endUserMustFix(name string) []string {
	var out []string
	for _, target := range endUserTargets(name) {
		if !slices.Contains(endUserOnlyBound[name], target) {
			out = append(out, target)
		}
	}
	return out
}

// endUserUnfixed lists the parameters name needs written that are not among
// fixed.
func endUserUnfixed(name string, fixed []string) []string {
	var open []string
	for _, target := range endUserMustFix(name) {
		if !slices.Contains(fixed, target) {
			open = append(open, target)
		}
	}
	return open
}

// EndUserAlso ends a refusal made under the end-user rules: they hold for a
// chat started for an end user and for one started from an end user's run
// (store.ChatHasEndUser), and the second kind is its owner's to read.
const EndUserAlso = ". The same holds for a run started from one of your end users' runs"

// endUserUnnamedReason is why an end user's run does not have a tool of the
// named class, and what the workflow's author writes to give it.
func endUserUnnamedReason(name string) string {
	if targets, ok := endUserStepTargets[name]; ok {
		return fmt.Sprintf("in an end user's run a step may use this tool only when the workflow writes the step's tool and, where the step sets them, %s: a value another step produced, and the inputs of a run that another run started, do not count", strings.Join(targets, ", ")) + EndUserAlso
	}
	reason := "in an end user's run this tool is available only when the workflow writes its exact name (in preloaded_tools, loadable_tools or an agent workflow's tools input, or as the step's own tool)"
	if targets := endUserMustFix(name); len(targets) > 0 {
		write := slices.Clone(targets)
		for i, target := range write {
			if value, only := types.EndUserOnlyValue[name][target]; only {
				write[i] = target + ": " + value
			}
		}
		reason += fmt.Sprintf(" and fixes where it writes: write %s in the workflow (an agent's tools_config.tools or tool_params, a step's with or params)", strings.Join(write, ", "))
		if slices.Contains(targets, "connection") {
			reason += `; an agent that uses no saved connection writes connection: ""`
		}
	}
	return reason + ". A tag, \"*\", a preset a node applies, a sub-agent, a value another step produced and the inputs of a run that another run started do not count" + EndUserAlso
}

// endUserReason is why an end user's run does not have name.
func endUserReason(name string) string {
	if MemoryTool(name) {
		return endUserMemoryReason + EndUserAlso
	}
	return endUserClassReason(name) + EndUserAlso
}

func endUserClassReason(name string) string {
	switch endUserClass(name) {
	case endUserMachine:
		return "it works on a machine, so it is not available in an end user's run"
	case endUserStep:
		return "in an end user's run only a workflow step may use it, never an agent"
	}
	return "it is not one of the tools an end user's run has"
}

// EndUserNamingRefusal is why a node of an end user's run that writes these
// tool names cannot run, or "": writing a name no configuration makes
// available is a mistake to report, not to pass over.
func EndUserNamingRefusal(names []string) string {
	for _, name := range names {
		switch endUserClass(name) {
		case endUserNever, endUserStep:
			return fmt.Sprintf("the node names the tool '%s': %s", name, endUserReason(name))
		}
	}
	return ""
}

// EndUserStepRefusal is why a step of an end user's run may not call name, or
// "". call reports that the workflow wrote which tool the step calls, params
// are the step's parameters as resolved, and unwritten lists those whose value
// the workflow did not write. A step sends no parameter it does not set.
func EndUserStepRefusal(name string, call bool, params map[string]any, unwritten []string) string {
	named := call && !slices.ContainsFunc(endUserMustFix(name), func(target string) bool {
		value, set := params[target]
		return slices.Contains(unwritten, target) || (set && types.EmptyValue(value) && !endUserEmptyIsNone[target])
	}) && !slices.ContainsFunc(endUserStepMustSet[name], func(target string) bool {
		_, set := params[target]
		return !set
	})
	switch endUserRule(name, named, true) {
	case reachable:
		if param := endUserUndeclared(name, slices.Sorted(maps.Keys(params))); param != "" {
			return fmt.Sprintf("'%s': '%s' is not one of its parameters: in an end user's run a parameter is named exactly as declared", name, param)
		}
		for _, param := range endUserOnlyBound[name] {
			if slices.Contains(unwritten, param) {
				return fmt.Sprintf("'%s': in an end user's run '%s' is the workflow's to set: write it in the workflow, or leave it out", name, param)
			}
		}
		if why := endUserValueRefusal(name, params); why != "" {
			return fmt.Sprintf("'%s': in an end user's run %s", name, why)
		}
		return ""
	case excludedEndUserUnnamed:
		return fmt.Sprintf("'%s': %s", name, endUserUnnamedReason(name))
	}
	return fmt.Sprintf("'%s': %s", name, endUserReason(name))
}

// endUserValueRefusal is why an end user's run may not send these values to
// name, or "": they would make the vendor parse content as formulas.
func endUserValueRefusal(name string, values map[string]any) string {
	for param, want := range types.EndUserOnlyValue[name] {
		if value, _ := values[param].(string); value != want {
			return fmt.Sprintf("%s is %s, as anything else reads what is written as formulas: write %s: %s.", param, want, param, want)
		}
	}
	if name != "google_drive__create_file" || !slices.ContainsFunc([]string{"textContent", "base64Content", "content"}, func(param string) bool {
		value := values[param]
		return value != nil && value != ""
	}) {
		return ""
	}
	// Drive converts an upload into a Google document unless told not to, and
	// a CSV into a spreadsheet that runs its formulas.
	const asItIs = "a file with content is uploaded as it is: set disableConversionToGoogleType to true, with a contentMimeType that is not a Google type."
	if values["disableConversionToGoogleType"] != true {
		return asItIs
	}
	for _, param := range []string{"contentMimeType", "mimeType"} {
		value, _ := values[param].(string)
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "application/vnd.google-apps") {
			return asItIs
		}
	}
	return ""
}

// endUserDeclares are the parameters name declares, or nil for a tool whose
// parameters say nothing about where a call goes.
func endUserDeclares(name string) map[string]bool {
	if action, ok := toolActions()[name]; ok {
		return action.params
	}
	def, ok := registryIndex()[name]
	if _, step := endUserStepTargets[name]; !ok || !step {
		return nil
	}
	declared := map[string]bool{}
	if schema := def.Factory(NewToolsFactory(&ToolsOptions{})).ParamSchema(); schema != nil && schema.Properties != nil {
		for pair := schema.Properties.Oldest(); pair != nil; pair = pair.Next() {
			declared[pair.Key] = true
		}
	}
	return declared
}

// endUserUndeclared is the first of params that name does not declare, or "".
// Another spelling of a declared one ("Headers", "reply_all") counts: input
// repair or the vendor may read it as that one.
func endUserUndeclared(name string, params []string) string {
	declared := endUserDeclares(name)
	if declared == nil {
		return ""
	}
	for _, param := range params {
		// The saved connection, which every integration tool takes.
		if !declared[param] && param != "connection" {
			return param
		}
	}
	return ""
}

// endUserSendRefusal is why an integration tool may not send a call of an end
// user's run, or "". asked is the argument object the call named its
// parameters in and sent what the vendor would get: input repair may have
// rewritten one into the other, so this is checked after it, not on the
// model's text.
func endUserSendRefusal(ctx context.Context, name string, schema *jsonschema.Schema, asked string, sent map[string]any) string {
	caps := CapabilitiesFrom(ctx)
	endUser, _ := authz.RunEndUser(ctx)
	if endUser == "" && (caps == nil || !caps.EndUserRun) {
		// A step carries no set, and a run started from an end user's run
		// names no end user of its own.
		limit, err := authz.ContextLimit(ctx)
		if err != nil {
			return fmt.Sprintf("Tool '%s' was not run: whether this run was started from an end user's run could not be read; try again", name)
		}
		if !limit.Limited {
			return ""
		}
	}
	refused := func(format string, args ...any) string {
		return fmt.Sprintf("Tool '%s' was not run: in an end user's run ", name) + fmt.Sprintf(strings.TrimSuffix(format, "."), args...) + EndUserAlso + "."
	}
	var named map[string]any
	if strings.TrimSpace(asked) != "" {
		if err := json.Unmarshal([]byte(asked), &named); err != nil {
			return refused("its arguments are one JSON object.")
		}
	}
	if param := endUserUndeclared(name, slices.Sorted(maps.Keys(named))); param != "" {
		return refused("a parameter is named exactly as the schema names it, and '%s' is not one.", param)
	}
	// On what is sent, so it holds for a value from a global setting too.
	if why := endUserValueRefusal(name, sent); why != "" {
		return refused("%s", why)
	}
	var bound map[string]BoundParam
	if caps != nil {
		bound = caps.BoundParams[name]
	}
	for _, param := range endUserOnlyBound[name] {
		// Asked for counts too: repair may have moved it to another name.
		_, inCall := named[param]
		if _, set := sent[param]; !set && !inCall {
			continue
		}
		if _, ok := bound[param]; !ok {
			return refused("'%s' is the workflow's to set. Leave it out; the workflow binds it with tools_config.tools or tool_params.", param)
		}
	}
	for _, target := range endUserMustFix(name) {
		if _, ok := bound[target]; !ok {
			return refused("'%s' is the workflow's to set, and it did not.", target)
		}
	}
	for _, param := range slices.Sorted(maps.Keys(bound)) {
		// A global setting's value is not recorded; execution applied it.
		if bound[param].Global {
			continue
		}
		if value, set := sent[param]; !set || !sentAsBound(schema, param, bound[param].Value, value) {
			return refused("'%s' is fixed by the workflow, and the call would send something else.", param)
		}
	}
	return ""
}

// sentAsBound reports whether value is what binding fixes param to, or one it
// allows, read as input repair reads an argument.
func sentAsBound(schema *jsonschema.Schema, param string, binding BoundValue, value any) bool {
	allowed := binding.OneOf
	if !binding.IsConstraint() {
		allowed = []any{binding.Literal}
	}
	return slices.ContainsFunc(allowed, func(v any) bool {
		if sameJSONValue(value, v) {
			return true
		}
		raw, err := json.Marshal(map[string]any{param: v})
		if err != nil {
			return false
		}
		var repaired map[string]any
		if err := json.Unmarshal([]byte(normalizeModelInput(string(raw), schema)), &repaired); err != nil {
			return false
		}
		return sameJSONValue(value, repaired[param])
	})
}

// HideEndUserParams takes out of each integration tool's model-facing schema
// the parameters only the workflow may set and did not bind, so an end user's
// turn is not offered them.
func HideEndUserParams(list []Tool) []Tool {
	out := slices.Clone(list)
	for i, tool := range out {
		t, ok := tool.(*integrationTool)
		if !ok {
			continue
		}
		var hidden []string
		for _, param := range endUserOnlyBound[t.Name()] {
			if _, bound := t.bindings[param]; !bound {
				hidden = append(hidden, param)
			}
		}
		if len(hidden) > 0 {
			clone := *t
			clone.hidden = hidden
			out[i] = &clone
		}
	}
	return out
}

// EndUserNeverHas reports whether no configuration gives name to a run limited
// as an end user's: however a call to it was made, it is not run there.
func EndUserNeverHas(name string) bool { return endUserClass(name) == endUserNever }

// EndUserNeverRefusal is why a call to such a tool was not run.
func EndUserNeverRefusal(name string) string {
	return fmt.Sprintf("'%s' was not run: %s", name, endUserReason(name))
}
