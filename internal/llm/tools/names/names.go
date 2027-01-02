// Package names provides tool name and tag constants for validation.
// This package is separate from the main tools package to avoid import cycles
// with workflow/parser (which needs to validate tool names, but tools imports parser).
package names

// Tool name constants - these must match the tools registered in tools/registry.go
const (
	// File tools
	ToolView        = "view"
	ToolWrite       = "write"
	ToolEdit        = "edit"
	ToolFindReplace = "find_replace"

	// Execution tools
	// The shell tool's NAME is the same on every platform. Only its
	// description varies, and it varies by the DAEMON's OS (resolved at
	// request time), not by the build tags of whatever built this binary.
	// A per-OS name would change underneath a chat that moves between daemons
	// and would break every persisted tool_calls reference.
	ToolShell       = "shell"
	ToolShellList   = "shell_list"
	ToolShellOutput = "shell_output"
	ToolShellWait   = "shell_wait"
	ToolShellKill   = "shell_kill"

	// Test tools
	ToolProveTest = "prove_test"

	// Network tools
	ToolFetch     = "fetch"
	ToolWebSearch = "websearch"

	// Planning tools
	ToolCreatePlan = "create_plan"
	ToolUpdatePlan = "update_plan"
	ToolGetPlan    = "get_plan"

	// Task tools
	ToolListTasks     = "list_tasks"
	ToolAddTask       = "add_task"
	ToolUpdateTask    = "update_task"
	ToolCreateSubtask = "create_subtask"

	// Analysis tools
	ToolProjectAnalyzer = "project_analyzer"
	ToolSourcegraph     = "sourcegraph"
	ToolCodeContext     = "code_context"

	// Build tools
	ToolBuild = "build"

	// State tools
	ToolStateTransition = "state_transition"

	// Agent tools
	ToolAgent = "agent"

	// Spawn observability/messaging/control tools
	ToolSpawnStatus = "spawn_status"
	ToolSpawnSend   = "spawn_send"
	ToolSpawnStop   = "spawn_stop"

	// Run-management tools: start and manage OTHER top-level runs the user owns
	ToolStartRun   = "start_run"
	ToolListRuns   = "list_runs"
	ToolListInbox  = "list_inbox"
	ToolGetRun     = "get_run"
	ToolControlRun = "control_run"
	ToolSendToRun  = "send_to_run"

	// Worktree tools
	ToolWorktree = "worktree"

	// Skill tools
	ToolSkill        = "skill"
	ToolInstallSkill = "install_skill"
	ToolLoadTool     = "load_tool"

	// Note tools
	ToolNotes = "notes"

	// Code manipulation tools
	ToolMoveCode = "move_code"

	// Recommendations tools
	ToolSaveRecommendations = "save_recommendations"

	// Metadata tools
	ToolMetadataWriter = "metadata_writer"

	// Defect reporting: an agent files a Reliant or forge bug with engineering
	ToolReportBug = "report_bug"

	// Inbox notices: a workflow tells the run's owner something in the Inbox
	ToolNotify = "notify"

	// Waits: park the chat until a condition outside it holds, then resume
	// it with the result; list and cancel its waits (feature-gated).
	ToolWaitFor    = "wait_for"
	ToolListWaits  = "list_waits"
	ToolCancelWait = "cancel_wait"

	// Memory: an agent's reads and writes of Reliant's memory (internal/memory)
	ToolRecall       = "recall"
	ToolRemember     = "remember"
	ToolReviseMemory = "revise_memory"

	// Media tools
	ToolGenerateImage = "generate_image"

	// Component tools
	ToolComponentLibrary = "component_library"

	// Workflow editing tools
	ToolCreateWorkflow = "create_workflow"
	ToolEditWorkflow   = "edit_workflow"
	ToolWriteWorkflow  = "write_workflow"

	// Workflow discovery tools
	ToolListWorkflows          = "list_workflows"
	ToolGetWorkflow            = "get_workflow"
	ToolGetWorkflowSuggestions = "get_workflow_suggestions"
	ToolListPresets            = "list_presets"
	ToolGetPreset              = "get_preset"
	ToolGetSchema              = "get_schema"
	ToolGetCELRef              = "get_cel_reference"
	ToolCELEval                = "cel_eval"

	// Existing trigger inspection and manual firing; no activation writes.
	ToolListTriggers            = "list_triggers"
	ToolFireTrigger             = "fire_trigger"
	ToolCreateTriggerActivation = "create_trigger_activation"
	ToolUpdateTriggerActivation = "update_trigger_activation"
	ToolEnableTrigger           = "enable_trigger"
	ToolPauseTrigger            = "pause_trigger"
	ToolDeleteTrigger           = "delete_trigger"
	ToolListTriggerEvents       = "list_trigger_events"

	// Integration discovery tools
	ToolSearchIntegrations   = "search_integrations"
	ToolGetIntegrationSchema = "get_integration_schema"

	// Scenario tools
	ToolListScenarios  = "list_scenarios"
	ToolViewScenario   = "view_scenario"
	ToolEditScenario   = "edit_scenario"
	ToolWriteScenario  = "write_scenario"
	ToolDeleteScenario = "delete_scenario"
	ToolRunScenario    = "run_scenario"

	// Machine tools
	ToolWaitForMachine = "wait_for_machine"
	// The user's own machines: list them; start, stop, resize or label one;
	// define or delete a machine pool.
	ToolListMachines      = "list_machines"
	ToolManageMachine     = "manage_machine"
	ToolManageMachinePool = "manage_machine_pool"

	// Ask a person to connect an integration, on an approval card.
	ToolProposeConnection = "propose_connection"
	// Ask an organization's owners and admins to let a workflow use a
	// secret of the hosted secret store (files a control-plane request).
	ToolRequestCredential = "request_credential"

	// Run one command with stored secrets in its environment, after the
	// person approves that exact use on a card.
	ToolRunWithSecrets = "run_with_secrets"

	// Forge Changes: list them, read one, and draft, preview, launch, ramp,
	// roll out or stop one.
	ToolListChanges  = "list_changes"
	ToolGetChange    = "get_change"
	ToolManageChange = "manage_change"
	// An experiment run's results (a ClickHouse read per call).
	ToolChangeResults = "change_results"
	// Stop a change whose arm an AI alert attributes a regression to, only
	// when the change opted in to Autopilot stopping it (node-exposed).
	ToolStopChangeArm = "stop_change_arm"

	// GTM (internal/gtm): an org's strategies, campaigns, calendar
	// items, channels, positioning and claims, as an agent. Feature-gated:
	// to a caller not entitled to GTM they do not exist, but a workflow
	// still validates by their exact names.
	ToolListGtmStrategies      = "list_gtm_strategies"
	ToolSaveGtmStrategy        = "save_gtm_strategy"
	ToolListGtmStrategyLibrary = "list_gtm_strategy_library"
	ToolListGtmCampaigns       = "list_gtm_campaigns"
	ToolSaveGtmCampaign        = "save_gtm_campaign"
	ToolListGtmCalendar        = "list_gtm_calendar"
	ToolSaveGtmItem            = "save_gtm_item"
	ToolListGtmChannels        = "list_gtm_channels"
	ToolSaveGtmChannel         = "save_gtm_channel"
	ToolGetGtmPositioning      = "get_gtm_positioning"
	ToolCheckGtmClaims         = "check_gtm_claims"
	ToolReadProductAnalytics   = "read_product_analytics"
	ToolAttachGtmAsset         = "attach_gtm_asset"
	// Sends an APPROVED GTM email item, behind the owner's approval card.
	ToolSendGtmEmail = "send_gtm_email"
	// Write the positioning, and list and propose facts (the claims
	// registry); a person verifies, an agent only on evidence the server
	// checks.
	ToolSaveGtmPositioning = "save_gtm_positioning"
	ToolListGtmFacts       = "list_gtm_facts"
	ToolSaveGtmFact        = "save_gtm_fact"
	// Set the org's first-party domains, repos and product names: where a
	// SOURCED fact's evidence must be.
	ToolSaveGtmFirstPartySources = "save_gtm_first_party_sources"
	// Read and record an org's metric values by hand, for orgs whose product
	// sends no product events (gtm_metric_tools.go); a person verifies.
	ToolListGtmMetrics = "list_gtm_metrics"
	ToolSaveGtmMetric  = "save_gtm_metric"
	// GTM linked workflows (gtm_workflow_tools.go).
	ToolLinkGtmWorkflow        = "link_gtm_workflow"
	ToolGetGtmWorkflowTemplate = "get_gtm_workflow_template"
	// A GTM campaign's steps (its checklist): read, and mark DOING / DONE.
	ToolListGtmCampaignSteps  = "list_gtm_campaign_steps"
	ToolUpdateGtmCampaignStep = "update_gtm_campaign_step"
	// GTM prospects (accounts and contacts): record them, read them, and
	// set a contact RESEARCHED / NOT_A_FIT in a campaign.
	ToolSaveGtmProspect      = "save_gtm_prospect"
	ToolListGtmProspects     = "list_gtm_prospects"
	ToolSetGtmProspectStatus = "set_gtm_prospect_status"
	// The GTM voice tools: the drafting and campaign briefs every draft
	// starts from, and the org's messaging angles.
	ToolGetGtmDraftingBrief = "get_gtm_drafting_brief"
	ToolGetGtmCampaignBrief = "get_gtm_campaign_brief"
	ToolListGtmAngles       = "list_gtm_angles"
	ToolSaveGtmAngle        = "save_gtm_angle"
	// A sent GTM email's stored thread (read-only; withheld from unattended
	// runs unless a step names it).
	ToolGetGtmThread = "get_gtm_thread"
	// The GTM CRM sync: read the outbox, each row rendered to the CRM call
	// to make, and acknowledge a row.
	ToolListGtmCrmOutbox = "list_gtm_crm_outbox"
	ToolAckGtmCrmSync    = "ack_gtm_crm_sync"
	// The CRM sync workflow's steps: an HTTP connector's setup (from the
	// CRM's answers the workflow read) and a deal stage's write (from its
	// read). GTM calls nothing; the workflow does.
	ToolPlanGtmCrmSetup    = "plan_gtm_crm_setup"
	ToolResolveGtmCrmStage = "resolve_gtm_crm_stage"
	// The reply watcher's step: record a new Gmail message as a reply to a
	// sent GTM email (node-exposed; node_exposure.go).
	ToolRecordGtmReply = "record_gtm_reply"
	// The blog publisher's step: record the pull request it opened for an
	// approved post (node-exposed; node_exposure.go).
	ToolRecordGtmPublishPR = "record_gtm_publish_pr"
	// A DRAFT share link to an item or asset, for a person to activate
	// (gtm_share_tools.go).
	ToolCreateGtmShareLink = "create_gtm_share_link"
	// GTM signals: the signal watcher's steps (list_gtm_signal_monitors,
	// filter_new_gtm_signals, save_gtm_signals, list_gtm_signals,
	// mark_gtm_signals_digested; node-exposed, node_exposure.go) and a
	// chat's PAUSED monitor.
	ToolListGtmSignalMonitors  = "list_gtm_signal_monitors"
	ToolFilterNewGtmSignals    = "filter_new_gtm_signals"
	ToolSaveGtmSignals         = "save_gtm_signals"
	ToolListGtmSignals         = "list_gtm_signals"
	ToolSaveGtmSignalMonitor   = "save_gtm_signal_monitor"
	ToolMarkGtmSignalsDigested = "mark_gtm_signals_digested"

	// GTM events: read them, record a chat's (SUGGESTED) and the people
	// met there, and the event finder's first and last steps
	// (node-exposed; node_exposure.go).
	ToolListGtmEvents           = "list_gtm_events"
	ToolSaveGtmEvent            = "save_gtm_event"
	ToolLinkGtmEventContact     = "link_gtm_event_contact"
	ToolGetGtmEventFinderConfig = "get_gtm_event_finder_config"
	ToolSaveGtmEvents           = "save_gtm_events"
	ToolParseGtmEventFeed       = "parse_gtm_event_feed"
	// The hosted blog publisher's step: publish due held posts, republish
	// a stale blog, list posts awaiting a press (node-exposed).
	ToolRunGtmBlogPublisher = "run_gtm_blog_publisher"
	// GTM ads: draft an AD item's platform spec, list ads, and the
	// ads-results workflow's step (node-exposed).
	ToolSaveGtmAdDraft   = "save_gtm_ad_draft"
	ToolListGtmAds       = "list_gtm_ads"
	ToolSyncGtmAdResults = "sync_gtm_ad_results"
	// The GTM work ledger and prospect keys: a run claims and closes its
	// subjects, and a finder drops the people the org holds (node-exposed;
	// node_exposure.go).
	ToolClaimGtmWork          = "claim_gtm_work"
	ToolFinishGtmWork         = "finish_gtm_work"
	ToolFilterNewGtmProspects = "filter_new_gtm_prospects"

	// The work tools: an org's shared tasks and goals (internal/work).
	ToolListWork        = "list_work"
	ToolGetWorkTask     = "get_work_task"
	ToolSaveWorkTask    = "save_work_task"
	ToolMoveWorkTask    = "move_work_task"
	ToolCommentWorkTask = "comment_work_task"
	ToolLinkWorkTask    = "link_work_task"
	ToolListWorkGoals   = "list_work_goals"
	ToolSaveWorkGoal    = "save_work_goal"
	ToolClaimWorkTask   = "claim_work_task"
	ToolFinishWorkClaim = "finish_work_claim"
	// An environment's status page: list it and draft notices.
	ToolManageStatusNotice = "manage_status_notice"
)

// AllToolNames returns all known tool names for validation.
var AllToolNames = []string{
	ToolView, ToolWrite, ToolEdit, ToolFindReplace,
	ToolShell, ToolShellList, ToolShellOutput, ToolShellWait, ToolShellKill,
	ToolWaitForMachine, ToolListMachines, ToolManageMachine, ToolManageMachinePool,
	ToolProposeConnection, ToolRequestCredential,
	ToolRunWithSecrets,
	ToolListChanges, ToolGetChange, ToolManageChange, ToolChangeResults, ToolStopChangeArm,
	ToolManageStatusNotice,
	// GTM (feature-gated)
	ToolListGtmStrategies, ToolSaveGtmStrategy, ToolListGtmStrategyLibrary,
	ToolListGtmCampaigns, ToolSaveGtmCampaign, ToolListGtmCalendar, ToolSaveGtmItem,
	ToolListGtmChannels, ToolSaveGtmChannel, ToolGetGtmPositioning, ToolCheckGtmClaims,
	ToolReadProductAnalytics, ToolAttachGtmAsset, ToolSendGtmEmail,
	ToolSaveGtmPositioning, ToolListGtmFacts, ToolSaveGtmFact, ToolSaveGtmFirstPartySources,
	ToolListGtmMetrics, ToolSaveGtmMetric,
	ToolLinkGtmWorkflow, ToolGetGtmWorkflowTemplate,
	ToolListGtmCampaignSteps, ToolUpdateGtmCampaignStep,
	ToolSaveGtmProspect, ToolListGtmProspects, ToolSetGtmProspectStatus,
	ToolGetGtmDraftingBrief, ToolGetGtmCampaignBrief, ToolListGtmAngles, ToolSaveGtmAngle,
	ToolGetGtmThread, ToolRecordGtmReply, ToolRecordGtmPublishPR, ToolRunGtmBlogPublisher,
	ToolSaveGtmAdDraft, ToolListGtmAds, ToolSyncGtmAdResults,
	ToolListGtmSignalMonitors, ToolFilterNewGtmSignals, ToolSaveGtmSignals, ToolListGtmSignals, ToolSaveGtmSignalMonitor, ToolMarkGtmSignalsDigested,
	ToolListGtmCrmOutbox, ToolAckGtmCrmSync, ToolPlanGtmCrmSetup, ToolResolveGtmCrmStage,
	ToolCreateGtmShareLink,
	ToolListGtmEvents, ToolSaveGtmEvent, ToolLinkGtmEventContact, ToolGetGtmEventFinderConfig, ToolSaveGtmEvents,
	ToolParseGtmEventFeed,
	ToolClaimGtmWork, ToolFinishGtmWork, ToolFilterNewGtmProspects,
	ToolListWork, ToolGetWorkTask, ToolSaveWorkTask, ToolMoveWorkTask, ToolCommentWorkTask, ToolLinkWorkTask, ToolListWorkGoals, ToolSaveWorkGoal, ToolClaimWorkTask, ToolFinishWorkClaim,
	ToolProveTest,
	ToolFetch, ToolWebSearch,
	ToolCreatePlan, ToolUpdatePlan, ToolGetPlan,
	ToolListTasks, ToolAddTask, ToolUpdateTask, ToolCreateSubtask,
	ToolProjectAnalyzer, ToolSourcegraph, ToolCodeContext,
	ToolBuild,
	ToolStateTransition,
	ToolAgent,
	ToolSpawnStatus, ToolSpawnSend, ToolSpawnStop,
	ToolStartRun, ToolListRuns, ToolListInbox, ToolGetRun, ToolControlRun, ToolSendToRun,
	ToolWorktree,
	ToolSkill,
	ToolInstallSkill,
	ToolLoadTool,
	ToolNotes,
	ToolMoveCode,
	ToolSaveRecommendations,
	ToolMetadataWriter,
	ToolReportBug,
	ToolNotify,
	// Waits (feature-gated)
	ToolWaitFor, ToolListWaits, ToolCancelWait,
	ToolRecall, ToolRemember, ToolReviseMemory,
	ToolComponentLibrary,
	// Workflow editing
	ToolCreateWorkflow, ToolEditWorkflow, ToolWriteWorkflow,
	// Workflow discovery
	ToolListWorkflows, ToolGetWorkflow, ToolGetWorkflowSuggestions, ToolListPresets, ToolGetPreset, ToolGetSchema, ToolGetCELRef, ToolCELEval,
	// Trigger tools
	ToolListTriggers, ToolFireTrigger, ToolListTriggerEvents,
	ToolCreateTriggerActivation, ToolUpdateTriggerActivation, ToolEnableTrigger, ToolPauseTrigger, ToolDeleteTrigger,
	// Integration discovery
	ToolSearchIntegrations, ToolGetIntegrationSchema,
	// Integration manifests: every exposed action in internal/integrations/catalog.
	// TestIntegrationToolNamesAreKnownToTheValidator fails on one missing here.
	"http__request",
	"github__user_get", "github__issue_create", "github__issue_get", "github__issue_comment",
	"github__issue_comment_update", "github__issue_comment_list", "github__issue_labels_add", "github__issue_labels_remove",
	"github__issue_search", "github__labels_create", "github__labels_list", "github__issue_update", "github__pr_get", "github__pr_list_open", "github__pr_list_files", "github__pr_create",
	"github__pr_update", "github__pr_review_create", "github__pr_reviews_list", "github__pr_review_comments_list",
	"github__pr_review_comment_reply",
	"github__repo_list_for_user", "github__repo_get", "github__branch_get", "github__repo_get_content", "github__repo_get_tree",
	"github__code_search", "github__workflow_dispatch", "github__check_run_list",
	"github__branch_rules", "github__compare", "github__commit_list", "github__commit_statuses",
	"gmail__message_send", "gmail__draft_create", "gmail__message_list", "gmail__message_get", "gmail__thread_get", "gmail__label_list",
	"gmail__sendas_list", "gmail__attachment_get",
	"google_calendar__calendar_list", "google_calendar__event_list", "google_calendar__event_get", "google_calendar__event_create",
	"google_calendar__event_update", "google_calendar__event_delete",
	"google_sheets__spreadsheet_create", "google_sheets__spreadsheet_get", "google_sheets__values_get", "google_sheets__values_batch_get",
	"google_sheets__values_update", "google_sheets__values_append", "google_sheets__values_clear", "google_sheets__sheet_add",
	// Derived from the google_drive and google_docs MCP snapshots: agent
	// tools only, so an agent's tools list may name them and a tool node may not.
	"google_drive__add_comment_reply", "google_drive__copy_file", "google_drive__create_file",
	"google_drive__download_file_content", "google_drive__get_file_metadata", "google_drive__get_file_permissions",
	"google_drive__get_shared_drive_metadata", "google_drive__list_file_revisions", "google_drive__list_recent_files",
	"google_drive__list_shared_drives", "google_drive__read_file_content", "google_drive__request_access",
	"google_drive__resolve_comment_thread", "google_drive__search_files", "google_drive__share_file",
	"google_drive__trash_file", "google_drive__update_file", "google_drive__upload_file_revision",
	"google_docs__read_doc", "google_docs__update_doc",
	// Derived from the google_slides, google_tasks and google_chat MCP
	// snapshots (agent tools only, as above).
	"google_slides__read_presentation", "google_slides__read_slide_page", "google_slides__read_slide_page_thumbnail",
	"google_slides__update_presentation",
	"google_tasks__complete_task", "google_tasks__create_task", "google_tasks__create_task_list", "google_tasks__delete_task",
	"google_tasks__get_task", "google_tasks__list_task_lists", "google_tasks__list_tasks", "google_tasks__move_task",
	"google_tasks__uncomplete_task", "google_tasks__undelete_task", "google_tasks__update_task", "google_tasks__update_task_list",
	"google_chat__add_membership", "google_chat__add_reaction", "google_chat__create_conversation",
	"google_chat__get_notification_settings", "google_chat__list_memberships", "google_chat__list_messages",
	"google_chat__mark_as_read", "google_chat__mark_as_unread", "google_chat__remove_membership",
	"google_chat__search_conversations", "google_chat__search_messages", "google_chat__send_message",
	"google_chat__update_membership", "google_chat__update_notification_settings",
	// Derived from the gmail MCP snapshot (agent tools only, as above).
	"gmail__create_draft", "gmail__create_label", "gmail__forward", "gmail__get_draft", "gmail__get_message",
	"gmail__get_thread", "gmail__label_message", "gmail__label_thread", "gmail__list_drafts", "gmail__list_filters",
	"gmail__list_labels", "gmail__mark_message_spam", "gmail__mark_thread_spam", "gmail__reply", "gmail__search_threads",
	"gmail__send_message", "gmail__trash_message", "gmail__trash_thread", "gmail__unlabel_message", "gmail__unlabel_thread",
	"gmail__unmark_message_spam", "gmail__unmark_thread_spam", "gmail__untrash_message", "gmail__untrash_thread",
	"gmail__update_draft", "gmail__update_label", "gmail__update_message_labels",
	// Derived from the google_sheets and google_calendar MCP snapshots (agent
	// tools only, as above).
	"google_sheets__append_values", "google_sheets__batch_clear_values", "google_sheets__copy_sheet_to_another_spreadsheet",
	"google_sheets__get_spreadsheet", "google_sheets__get_values", "google_sheets__insert_dimension",
	"google_sheets__update_formulas", "google_sheets__update_spreadsheet", "google_sheets__update_values",
	"google_calendar__get_event", "google_calendar__list_calendars", "google_calendar__list_events",
	"google_calendar__search_events", "google_calendar__suggest_time",
	// Deprecated exact-name compatibility tools.
	"google_calendar__create_event", "google_calendar__update_event", "google_calendar__delete_event", "google_calendar__respond_to_event",
	"slack__message_post", "slack__message_reply", "slack__message_update", "slack__reaction_add",
	"slack__user_lookup_by_email", "slack__conversations_list", "slack__conversations_history",
	"slack__conversations_replies",
	"twilio__message_send", "twilio__message_get", "twilio__message_list", "twilio__phone_number_list",
	"sentry__project_list", "sentry__issue_list", "sentry__issue_get", "sentry__event_get", "sentry__issue_update",
	"growth__inbox_status", "growth__agent_run_list", "growth__agent_run_create",
	"apollo__people_search", "apollo__organizations_search", "apollo__people_enrich", "apollo__profile_get",
	"attio__self_get",
	// Derived from the cogny MCP snapshot (agent tools only, gated behind gtm).
	"cogny__cogny_status", "cogny__list_integrations", "cogny__list_integration_tools", "cogny__call_integration_tool",
	"cogny__call_integration_write_tool", "cogny__get_integration_task", "cogny__search_targeting",
	"cogny__browse_targeting", "cogny__google_ads_add_asset_to_asset_group",
	"cogny__google_ads_add_audience_to_ad_group", "cogny__google_ads_add_audience_to_campaign",
	"cogny__google_ads_add_campaign_proximity_target", "cogny__google_ads_add_keywords_to_ad_group",
	"cogny__google_ads_add_keywords_to_negative_keyword_list",
	"cogny__google_ads_add_negative_keyword_list_to_campaign", "cogny__google_ads_add_negative_keywords_to_ad_group",
	"cogny__google_ads_add_negative_keywords_to_campaign", "cogny__google_ads_add_placements_to_ad_group",
	"cogny__google_ads_add_webpage_target_to_ad_group", "cogny__google_ads_assign_campaign_budget",
	"cogny__google_ads_create_ad_group", "cogny__google_ads_create_app_ad", "cogny__google_ads_create_asset_group",
	"cogny__google_ads_create_asset_group_signal", "cogny__google_ads_create_bidding_data_exclusion",
	"cogny__google_ads_create_campaign", "cogny__google_ads_create_campaign_budget",
	"cogny__google_ads_create_conversion_action", "cogny__google_ads_create_experiment",
	"cogny__google_ads_create_negative_keyword_list", "cogny__google_ads_create_portfolio_bidding_strategy",
	"cogny__google_ads_create_responsive_display_ad", "cogny__google_ads_create_responsive_search_ad",
	"cogny__google_ads_end_experiment", "cogny__google_ads_execute_gaql", "cogny__google_ads_generate_keyword_ideas",
	"cogny__google_ads_get_experiment", "cogny__google_ads_get_gaql_doc", "cogny__google_ads_get_performance_report",
	"cogny__google_ads_get_reporting_view_doc", "cogny__google_ads_graduate_experiment",
	"cogny__google_ads_link_asset_to_ad_group", "cogny__google_ads_link_asset_to_campaign",
	"cogny__google_ads_link_asset_to_customer", "cogny__google_ads_list_accessible_accounts",
	"cogny__google_ads_list_audience_segments", "cogny__google_ads_promote_experiment",
	"cogny__google_ads_schedule_experiment", "cogny__google_ads_search_geo_targets",
	"cogny__google_ads_set_asset_group_listing_groups", "cogny__google_ads_set_campaign_goal_config_level",
	"cogny__google_ads_set_campaign_targeting_setting", "cogny__google_ads_set_shopping_product_groups",
	"cogny__google_ads_update_ad_group_ad_rotation", "cogny__google_ads_update_ad_group_cpc_bid",
	"cogny__google_ads_update_ad_group_status", "cogny__google_ads_update_ad_group_target_roas",
	"cogny__google_ads_update_ad_status", "cogny__google_ads_update_app_campaign_setting",
	"cogny__google_ads_update_asset_group", "cogny__google_ads_update_audience_bid_modifier",
	"cogny__google_ads_update_bidding_data_exclusion", "cogny__google_ads_update_campaign_ad_rotation",
	"cogny__google_ads_update_campaign_ad_schedule", "cogny__google_ads_update_campaign_bidding_strategy",
	"cogny__google_ads_update_campaign_budget", "cogny__google_ads_update_campaign_conversion_goal",
	"cogny__google_ads_update_campaign_device_bid_modifier", "cogny__google_ads_update_campaign_geo_target_type",
	"cogny__google_ads_update_campaign_language_targets", "cogny__google_ads_update_campaign_location_bid_modifier",
	"cogny__google_ads_update_campaign_location_targets", "cogny__google_ads_update_campaign_schedule_dates",
	"cogny__google_ads_update_campaign_status", "cogny__google_ads_update_campaign_tracking_settings",
	"cogny__google_ads_update_conversion_action", "cogny__google_ads_update_customer_conversion_goal",
	"cogny__google_ads_update_customer_tracking_settings", "cogny__google_ads_update_keyword_cpc_bid",
	"cogny__google_ads_update_keyword_status", "cogny__google_ads_update_portfolio_bidding_strategy",
	"cogny__google_ads_update_responsive_search_ad", "cogny__google_ads_update_sitelink_asset",
	"cogny__google_ads_upload_asset", "cogny__google_analytics_4_get_metadata",
	"cogny__google_analytics_4_get_property", "cogny__google_analytics_4_list_account_summaries",
	"cogny__google_analytics_4_list_audiences", "cogny__google_analytics_4_list_conversion_events",
	"cogny__google_analytics_4_list_custom_dimensions", "cogny__google_analytics_4_list_custom_metrics",
	"cogny__google_analytics_4_list_data_streams", "cogny__google_analytics_4_list_google_ads_links",
	"cogny__google_analytics_4_run_realtime_report", "cogny__google_analytics_4_run_report",
	"cogny__google_search_console_get_search_analytics", "cogny__google_search_console_get_sitemaps",
	"cogny__google_search_console_get_striking_distance_queries", "cogny__google_search_console_inspect_url",
	"cogny__google_search_console_list_properties", "cogny__linkedin_ads_create_campaign",
	"cogny__linkedin_ads_create_campaign_group", "cogny__linkedin_ads_create_conversion",
	"cogny__linkedin_ads_create_creative", "cogny__linkedin_ads_get_analytics",
	"cogny__linkedin_ads_get_audience_counts", "cogny__linkedin_ads_get_campaign",
	"cogny__linkedin_ads_get_campaign_groups", "cogny__linkedin_ads_get_campaigns",
	"cogny__linkedin_ads_get_company_engagement", "cogny__linkedin_ads_get_conversions",
	"cogny__linkedin_ads_get_creative_posts", "cogny__linkedin_ads_get_creatives",
	"cogny__linkedin_ads_get_media_download_urls", "cogny__linkedin_ads_get_targeting_facets",
	"cogny__linkedin_ads_list_ad_accounts", "cogny__linkedin_ads_search_targeting_entities",
	"cogny__linkedin_ads_update_campaign_budget", "cogny__linkedin_ads_update_campaign_delivery_settings",
	"cogny__linkedin_ads_update_campaign_group_status", "cogny__linkedin_ads_update_campaign_political_intent",
	"cogny__linkedin_ads_update_campaign_status", "cogny__linkedin_ads_update_campaign_targeting",
	"cogny__linkedin_ads_update_creative_status", "cogny__linkedin_ads_upload_image",
	"cogny__linkedin_ads_upload_video", "cogny__meta_ads_create_ad", "cogny__meta_ads_create_ad_creative",
	"cogny__meta_ads_create_ad_set", "cogny__meta_ads_create_campaign", "cogny__meta_ads_create_lookalike_audience",
	"cogny__meta_ads_create_website_custom_audience", "cogny__meta_ads_get_ad_preview", "cogny__meta_ads_get_ad_sets",
	"cogny__meta_ads_get_ads", "cogny__meta_ads_get_campaigns", "cogny__meta_ads_get_custom_audiences",
	"cogny__meta_ads_get_facebook_pages", "cogny__meta_ads_get_insights", "cogny__meta_ads_get_pixels",
	"cogny__meta_ads_get_targeting_options", "cogny__meta_ads_get_video", "cogny__meta_ads_get_video_thumbnails",
	"cogny__meta_ads_list_ad_accounts", "cogny__meta_ads_resolve_partnership_ad_code", "cogny__meta_ads_update_ad",
	"cogny__meta_ads_update_ad_creative", "cogny__meta_ads_update_ad_set_budget",
	"cogny__meta_ads_update_ad_set_custom_audiences", "cogny__meta_ads_update_ad_set_placements",
	"cogny__meta_ads_update_ad_set_status", "cogny__meta_ads_update_ad_set_targeting",
	"cogny__meta_ads_update_ad_set_url_tags", "cogny__meta_ads_update_ad_status",
	"cogny__meta_ads_update_campaign_bid_strategy", "cogny__meta_ads_update_campaign_budget",
	"cogny__meta_ads_update_campaign_status", "cogny__meta_ads_upload_ad_image",
	"cogny__openai_ads_add_custom_audience_members", "cogny__openai_ads_create_ad", "cogny__openai_ads_create_ad_group",
	"cogny__openai_ads_create_campaign", "cogny__openai_ads_create_conversion_event_setting",
	"cogny__openai_ads_create_custom_audience", "cogny__openai_ads_create_pixel", "cogny__openai_ads_get_ad",
	"cogny__openai_ads_get_ad_account", "cogny__openai_ads_get_ad_group", "cogny__openai_ads_get_ad_groups",
	"cogny__openai_ads_get_ads", "cogny__openai_ads_get_campaign", "cogny__openai_ads_get_campaigns",
	"cogny__openai_ads_get_conversion_insights", "cogny__openai_ads_get_custom_audience",
	"cogny__openai_ads_get_insights", "cogny__openai_ads_get_pixel_events",
	"cogny__openai_ads_list_conversion_event_settings", "cogny__openai_ads_list_custom_audiences",
	"cogny__openai_ads_list_pixels", "cogny__openai_ads_preview_ad", "cogny__openai_ads_search_geo_locations",
	"cogny__openai_ads_update_ad", "cogny__openai_ads_update_ad_group", "cogny__openai_ads_update_ad_group_status",
	"cogny__openai_ads_update_ad_status", "cogny__openai_ads_update_campaign",
	"cogny__openai_ads_update_campaign_status", "cogny__openai_ads_upload_image", "cogny__reddit_ads_create_ad",
	"cogny__reddit_ads_create_ad_group", "cogny__reddit_ads_create_campaign",
	"cogny__reddit_ads_create_custom_audience", "cogny__reddit_ads_get_ad_groups", "cogny__reddit_ads_get_ads",
	"cogny__reddit_ads_get_campaigns", "cogny__reddit_ads_get_conversion_events",
	"cogny__reddit_ads_get_custom_audiences", "cogny__reddit_ads_get_reporting",
	"cogny__reddit_ads_get_targeting_options", "cogny__reddit_ads_list_ad_accounts",
	"cogny__reddit_ads_list_funding_instruments", "cogny__reddit_ads_update_ad_group_bid",
	"cogny__reddit_ads_update_ad_group_budget", "cogny__reddit_ads_update_ad_group_status",
	"cogny__reddit_ads_update_ad_group_targeting", "cogny__reddit_ads_update_ad_status",
	"cogny__reddit_ads_update_campaign_budget", "cogny__reddit_ads_update_campaign_funding",
	"cogny__reddit_ads_update_campaign_status", "cogny__x_ads_add_targeting_criteria",
	"cogny__x_ads_appeal_promoted_tweet", "cogny__x_ads_create_campaign", "cogny__x_ads_create_card",
	"cogny__x_ads_create_line_item", "cogny__x_ads_create_promoted_tweet", "cogny__x_ads_create_tailored_audience",
	"cogny__x_ads_create_tweet", "cogny__x_ads_get_analytics", "cogny__x_ads_get_campaigns", "cogny__x_ads_get_card",
	"cogny__x_ads_get_cards", "cogny__x_ads_get_funding_instruments", "cogny__x_ads_get_line_items",
	"cogny__x_ads_get_promoted_tweet", "cogny__x_ads_get_promoted_tweets", "cogny__x_ads_get_tailored_audiences",
	"cogny__x_ads_get_targeting_criteria", "cogny__x_ads_get_tweets", "cogny__x_ads_get_web_event_tags",
	"cogny__x_ads_list_ad_accounts", "cogny__x_ads_pause_promoted_tweet", "cogny__x_ads_search_conversations",
	"cogny__x_ads_search_events", "cogny__x_ads_search_locations", "cogny__x_ads_update_campaign",
	"cogny__x_ads_update_campaign_status", "cogny__x_ads_update_card", "cogny__x_ads_update_line_item",
	"cogny__x_ads_update_line_item_status", "cogny__x_ads_update_tailored_audience", "cogny__x_ads_update_tweet",
	"cogny__x_ads_upload_media",
	// Scenarios
	ToolListScenarios, ToolViewScenario, ToolEditScenario, ToolWriteScenario, ToolDeleteScenario, ToolRunScenario,
}

// AllToolTags is the set of tag names a workflow may reference, for
// validation only.
//
// It is a MIRROR of the registry's tags (tools.ToolTag), which cannot be
// imported here: this package exists precisely to break the cycle between
// tools and workflow/parser. There were also standalone Tag* constants beside
// this list; they were a second copy that nothing referenced, so they are
// gone and the values live here once.
//
// A mirror that can drift needs a test, not a promise — TestAllToolTagsMatchRegistry
// in the tools package asserts this list against the registry, which can see
// both. If it fails, the registry is authoritative.
//
// Curated bundles are namespaced (`coding:*`) because they are one product's
// editorial grouping rather than a property of the tools; see the ToolTag doc
// comment in registry.go.
var AllToolTags = []string{
	"readonly", "file", "search", "execution", "shell", "web",
	"planning", "analysis", "workflow", "mcp", "media", "runs", "integration", "memory",
	"coding:default", "coding:plan", "coding:core",
	// Feature-gated (tools.HidesTag): accepted here. gtm is listed to nobody;
	// work, offered to every org, is listed like the rest.
	"gtm", "work",
}

// NodeExposedToolNames are the tools an invoke_tool node may name, for the
// workflow validator. It is a MIRROR of tools.NodeExposedTools
// (node_exposure.go), which owns the opt-in and each tool's output type but
// cannot be imported here. TestNodeExposedToolNamesMatchTable in the tools
// package holds the two equal; if it fails, node_exposure.go is authoritative.
var NodeExposedToolNames = []string{
	ToolAckGtmCrmSync, ToolClaimGtmWork, ToolFilterNewGtmProspects, ToolFilterNewGtmSignals, ToolFinishGtmWork, ToolGenerateImage, ToolGetGtmDraftingBrief, ToolGetGtmEventFinderConfig,
	ToolGetRun, ToolListGtmCrmOutbox, ToolListGtmEvents, ToolListGtmSignalMonitors, ToolListGtmSignals, ToolListInbox, ToolListRuns, ToolMarkGtmSignalsDigested, ToolNotify,
	ToolParseGtmEventFeed, ToolPlanGtmCrmSetup, ToolRecordGtmPublishPR, ToolRecordGtmReply, ToolReportBug, ToolResolveGtmCrmStage, ToolRunGtmBlogPublisher, ToolSaveGtmEvent, ToolSaveGtmEvents, ToolSaveGtmSignals,
	ToolSendToRun, ToolStartRun, ToolStopChangeArm, ToolSyncGtmAdResults,
	ToolListTriggers, ToolPauseTrigger, ToolUpdateTriggerActivation,
	ToolClaimWorkTask, ToolFinishWorkClaim, ToolGetWorkTask, ToolListWork, ToolListWorkGoals,
}

// IsNodeExposedToolName reports whether an invoke_tool node may name tool.
func IsNodeExposedToolName(tool string) bool {
	for _, name := range NodeExposedToolNames {
		if name == tool {
			return true
		}
	}
	return false
}

// toolNameSet for O(1) lookup
var toolNameSet = make(map[string]bool)

// toolTagSet for O(1) lookup
var toolTagSet = make(map[string]bool)

func init() {
	for _, name := range AllToolNames {
		toolNameSet[name] = true
	}
	for _, tag := range AllToolTags {
		toolTagSet[tag] = true
	}
}

// IsValidToolName checks if a name is a known tool.
func IsValidToolName(name string) bool {
	return toolNameSet[name]
}

// IsValidToolTag checks if a tag is a known tool tag.
func IsValidToolTag(tag string) bool {
	return toolTagSet[tag]
}
