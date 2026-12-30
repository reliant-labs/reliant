// Copyright (c) 2026 Reliant Labs
package tools

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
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
	// endUserMachine: reads or changes a machine, which such a run does not
	// have.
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
	"google_sheets__spreadsheet_create": true, "growth__agent_run_create": true, "gmail__draft_create": true,
	// A lookup the catalog treats as a write.
	"cogny__meta_ads_resolve_partnership_ad_code": true,
	// Searches that spend credits.
	"apollo__organizations_search": true, "apollo__people_enrich": true,
	// A message, thread or label of the connected mailbox, by id.
	"gmail__create_label": true, "gmail__label_message": true, "gmail__label_thread": true,
	"gmail__mark_message_spam": true, "gmail__mark_thread_spam": true, "gmail__trash_message": true,
	"gmail__trash_thread": true, "gmail__unlabel_message": true, "gmail__unlabel_thread": true,
	"gmail__unmark_message_spam": true, "gmail__unmark_thread_spam": true, "gmail__untrash_message": true,
	"gmail__untrash_thread": true, "gmail__update_label": true, "gmail__update_message_labels": true,
	// The same for chat messages and tasks.
	"google_chat__add_reaction": true, "google_chat__mark_as_read": true,
	"google_tasks__complete_task": true, "google_tasks__create_task_list": true, "google_tasks__delete_task": true,
	"google_tasks__uncomplete_task": true, "google_tasks__undelete_task": true, "google_tasks__update_task": true,
	// Ad platforms whose writes name the object, never the account.
	"cogny__meta_ads_update_ad": true, "cogny__meta_ads_update_ad_creative": true,
	"cogny__meta_ads_update_ad_set_budget": true, "cogny__meta_ads_update_ad_set_custom_audiences": true,
	"cogny__meta_ads_update_ad_set_placements": true, "cogny__meta_ads_update_ad_set_status": true,
	"cogny__meta_ads_update_ad_set_targeting": true, "cogny__meta_ads_update_ad_set_url_tags": true,
	"cogny__meta_ads_update_ad_status": true, "cogny__meta_ads_update_campaign_bid_strategy": true,
	"cogny__meta_ads_update_campaign_budget": true, "cogny__meta_ads_update_campaign_status": true,
	"cogny__openai_ads_add_custom_audience_members": true, "cogny__openai_ads_create_ad": true,
	"cogny__openai_ads_create_ad_group": true, "cogny__openai_ads_create_campaign": true,
	"cogny__openai_ads_create_conversion_event_setting": true, "cogny__openai_ads_create_custom_audience": true,
	"cogny__openai_ads_create_pixel": true, "cogny__openai_ads_preview_ad": true,
	"cogny__openai_ads_update_ad": true, "cogny__openai_ads_update_ad_group": true,
	"cogny__openai_ads_update_ad_group_status": true, "cogny__openai_ads_update_ad_status": true,
	"cogny__openai_ads_update_campaign": true, "cogny__openai_ads_update_campaign_status": true,
	"cogny__openai_ads_upload_image": true,
}

// endUserWithheldWrites are the writing actions an end user's run does not
// have at all.
var endUserWithheldWrites = map[string]bool{
	// Call any tool of any connected provider, named at run time, so writing
	// their name would name nothing.
	"cogny__call_integration_tool":       true,
	"cogny__call_integration_write_tool": true,
}

// toolAction is what an end user's run needs to know of an integration action.
type toolAction struct {
	integration string
	mutates     bool
	// targets are the parameters that say where a write goes.
	targets []string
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
			byTool[manifest.ToolName(m, a)] = toolAction{integration: m.GetId(), mutates: a.GetMutates(), targets: a.GetTargetParams()}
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
		case endUserWithheldWrites[name], action.mutates && len(action.targets) == 0 && !endUserNoFixedTarget[name]:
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

// endUserUnfixed lists name's target parameters that are not among fixed.
func endUserUnfixed(name string, fixed []string) []string {
	var open []string
	for _, target := range endUserTargets(name) {
		if !slices.Contains(fixed, target) {
			open = append(open, target)
		}
	}
	return open
}

// endUserUnnamedReason is why an end user's run does not have a tool of the
// named class, and what the workflow's author writes to give it.
func endUserUnnamedReason(name string) string {
	if targets, ok := endUserStepTargets[name]; ok {
		return fmt.Sprintf("in an end user's run a step may use this tool only when the workflow writes the step's tool and, where the step sets them, %s: a value another step produced, and the inputs of a run that another run started, do not count", strings.Join(targets, ", "))
	}
	reason := "in an end user's run this tool is available only when the workflow writes its exact name (in preloaded_tools, loadable_tools or an agent workflow's tools input, or as the step's own tool)"
	if targets := endUserTargets(name); len(targets) > 0 {
		reason += fmt.Sprintf(" and fixes where it writes: write %s in the workflow (an agent's tools_config.tools or tool_params, a step's with or params)", strings.Join(targets, ", "))
		if slices.Contains(targets, "connection") {
			reason += `; an agent that uses no saved connection writes connection: ""`
		}
	}
	return reason + ". A tag, \"*\", a preset a node applies, a sub-agent, a value another step produced and the inputs of a run that another run started do not count"
}

// endUserReason is why an end user's run does not have name.
func endUserReason(name string) string {
	if MemoryTool(name) {
		return endUserMemoryReason
	}
	switch endUserClass(name) {
	case endUserMachine:
		return "it works on a machine, and an end user's run has none"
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
// "". call reports that the workflow wrote which tool the step calls, and
// unwritten lists the step's parameters whose value it did not write: a step
// takes no parameter it does not set, so only those can move its target.
func EndUserStepRefusal(name string, call bool, unwritten []string) string {
	named := call && !slices.ContainsFunc(endUserTargets(name), func(target string) bool {
		return slices.Contains(unwritten, target)
	})
	switch endUserRule(name, named, true) {
	case reachable:
		return ""
	case excludedEndUserUnnamed:
		return fmt.Sprintf("'%s': %s", name, endUserUnnamedReason(name))
	}
	return fmt.Sprintf("'%s': %s", name, endUserReason(name))
}
