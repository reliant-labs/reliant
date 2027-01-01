// Copyright (c) 2025 Reliant Labs
package tools

import (
	"reflect"
	"sort"

	"github.com/invopop/jsonschema"
)

// Node exposure is OPT-IN, and the opt-in is this table.
//
// Most tools are conversational affordances. `shell_output` answers "what has
// that background process printed since I last looked", `spawn_status` answers
// "is my sub-agent done yet", `load_tool` answers "I need a capability I do not
// currently have". Each of those is a question an agent asks itself mid-turn;
// none is a step a human would draw on a graph. A node palette listing all
// fifty registered tools would bury the handful that mean something as a node
// under forty-odd that do not, which is worse than offering no tool nodes at
// all.
//
// So exposure is declared, never derived. A tool appears as an `invoke_tool`
// target only by being named here, and adding an entry is the whole opt-in.

// NodeExposure declares that a tool may be invoked as a workflow node, and
// names the Go type its structured output takes.
//
// OutputType is what makes field-level references checkable. A tool's real
// output contract is its Go output struct; reflecting that struct to JSON
// schema — with the same reflector ParamSchema() uses — yields the field names
// and types a graph edge can reference, without declaring a proto message per
// tool.
type NodeExposure struct {
	// Tool is the registered tool name, e.g. "generate_image".
	Tool string
	// OutputType is the tool's output struct — the `O` of its ToolWrapper.
	// A zero value of the type is fine; only its shape is read.
	OutputType reflect.Type
}

// nodeExposedTools is the opt-in table. Keep it short and keep the bar high:
// a tool belongs here when a human would reasonably draw it as a step, not
// merely when it happens to return structured output.
var nodeExposedTools = []NodeExposure{
	// generate_image is the first, and for now the only, opt-in. "Generate a
	// hero image, then write it into the page" is a graph, and its output
	// (attachment_id, saved_to) is exactly what the next node needs.
	{Tool: ToolGenerateImage, OutputType: reflect.TypeOf(GenerateImageOutput{})},
	// get_run and send_to_run: "ask the chat that owns this work whether it is
	// still going, and if it is, hand it the news" is a step an automation
	// draws (control-plane's pr-fix hands a review to the chat that opened the
	// pull request before it starts anyone else). Both act as the run's owner
	// on the owner's own runs only, exactly as the tools do in a chat, and
	// send_to_run never starts or restarts a run (delivered: false). Naming
	// one in an invoke_tool node is the author's explicit opt-in, the same
	// opt-in an unattended agent's `tools:` list is.
	{Tool: ToolGetRun, OutputType: reflect.TypeOf(RunDetail{})},
	{Tool: ToolSendToRun, OutputType: reflect.TypeOf(SendToRunResponseMetadata{})},
	// list_runs: "find my failed runs, and the ones waiting on me" is the
	// first step of a digest, and the only way a
	// graph can find the owner's runs: get_run needs an id. Read-only, the
	// owner's own runs, exactly as in a chat.
	{Tool: ToolListRuns, OutputType: reflect.TypeOf(ListRunsResponseMetadata{})},
	// list_inbox: "what is waiting on me" is the other half of that digest:
	// the questions, approvals and stuck automations across every chat,
	// which list_runs cannot show (a run waits on several questions, and an
	// automation that could not start has no run). Read-only, the owner's
	// own Inbox items in the run's org, exactly as in a chat.
	{Tool: ToolListInbox, OutputType: reflect.TypeOf(ListInboxResponseMetadata{})},
	// start_run: "on approval, start a chat that fixes it" is the step
	// after an approval node. The node is how an approved action starts a
	// run WITHOUT the agent that read untrusted text (mail, error titles)
	// holding start_run itself: the agent proposes the prompt, an approval
	// card shows the person that exact prompt, and only then does this node
	// run with it. Put an approval node in front of it whenever any of its
	// params comes from a model or from outside text. It acts as the run's
	// owner, the new run is attended and starts from this run's machine,
	// and start_run's own depth and concurrency caps and per-call dedupe
	// (a retried node attaches to the run it started) apply unchanged.
	{Tool: ToolStartRun, OutputType: reflect.TypeOf(StartRunResponseMetadata{})},
	// report_bug: "the platform, not the code, is at fault, so tell Reliant"
	// is a step an automation draws when it classifies a failure itself
	// (control-plane's main-red-fix files one for a main CI red from
	// infrastructure). It is server-placed and filing is a log write, so a
	// node can always run it; the per-chat dedupe and cap apply to the run's
	// chat exactly as in a conversation. Before it was here, that node failed
	// on every attempt and the unattended run held its automation for 33
	// minutes of self-resumes before giving up (prod 23295ad3, 2026-11-18).
	{Tool: ToolReportBug, OutputType: reflect.TypeOf(ReportBugMetadata{})},
	// notify: "put this week's digest in my Inbox" is the last step of a
	// digest workflow (founder-reminders, growth-review), and it needs no
	// model. It writes one read-only notice for the run's owner, in Reliant,
	// under a per-run cap; a dedupe_key makes a retried node a no-op.
	{Tool: ToolNotify, OutputType: reflect.TypeOf(NotifyOutput{})},
	// record_gtm_reply: "on each new email, record it if it replies to one
	// of my sent GTM emails" is the reply watcher, a step an automation
	// draws on the Gmail new-mail trigger (the owner's opt-in, decision 3 of
	// the GTM plan). It needs no model: a node, no machine, no tokens. It is
	// safe to run on unvetted mail because it decides nothing from the
	// message's text: it matches by Gmail thread id AND the run owner's own
	// sent GTM items, reads the thread only from that owner's own mailbox
	// (connauth ForUser), stores what Gmail holds there, and returns ids and
	// the reply state, never the text. A message that matches nothing is
	// matched=false and stores nothing.
	{Tool: ToolRecordGtmReply, OutputType: reflect.TypeOf(RecordGtmReplyOutput{})},
	// The CRM sync's steps (gtm_crm_tools.go): "set the CRM up, then push
	// each pending row to it" is the gtm-crm-sync workflow, a graph of
	// invoke_tool nodes and http/request actions with no model. The tools
	// call nothing: they decide what the workflow's requests are (each a
	// path relative to the origin the workflow's own definition holds) and
	// record what the CRM answered. The key is a workflow secret, which no
	// tool and no step's data ever holds.
	{Tool: ToolPlanGtmCrmSetup, OutputType: reflect.TypeOf(PlanGtmCrmSetupOutput{})},
	{Tool: ToolListGtmCrmOutbox, OutputType: reflect.TypeOf(ListGtmCrmOutboxOutput{})},
	{Tool: ToolResolveGtmCrmStage, OutputType: reflect.TypeOf(ResolveGtmCrmStageOutput{})},
	{Tool: ToolAckGtmCrmSync, OutputType: reflect.TypeOf(AckGtmCrmSyncOutput{})},
	// record_gtm_publish_pr: "open a pull request for each approved post,
	// then note it on the post" is the gtm-blog-publisher workflow, whose
	// GitHub writes are its own action steps. The tool records the URL the
	// step returned as the item's publish_pr_url and changes nothing else.
	{Tool: ToolRecordGtmPublishPR, OutputType: reflect.TypeOf(RecordGtmPublishPROutput{})},
	// The signal watcher's steps (gtm_signal_tools.go): read the ACTIVE
	// monitors' queries, drop the candidates already stored, save the
	// ranked ones, and list and mark the new ones a digest names. No
	// model: the workflow fetches each source with http/request@1 (the
	// platform's egress rules), ranks with a tool-less structured agent,
	// and nothing posts; a reply is a person's, by hand. Outside text in
	// list_gtm_signals' output is quoted data (untrusted.Text).
	// get_gtm_drafting_brief: the signal watcher reads the org's voice
	// once (format OTHER) and hands it to its ranker as data. Read-only,
	// it stores nothing, and returns only the org's own voice data: its
	// style guides, positioning and audiences.
	{Tool: ToolGetGtmDraftingBrief, OutputType: reflect.TypeOf(gtmBriefView{})},
	{Tool: ToolListGtmSignalMonitors, OutputType: reflect.TypeOf(ListGtmSignalMonitorsOutput{})},
	{Tool: ToolFilterNewGtmSignals, OutputType: reflect.TypeOf(FilterNewGtmSignalsOutput{})},
	{Tool: ToolSaveGtmSignals, OutputType: reflect.TypeOf(SaveGtmSignalsOutput{})},
	{Tool: ToolListGtmSignals, OutputType: reflect.TypeOf(ListGtmSignalsOutput{})},
	{Tool: ToolMarkGtmSignalsDigested, OutputType: reflect.TypeOf(MarkGtmSignalsDigestedOutput{})},
	// The event finder's steps (gtm_event_tools.go): read the org's
	// preferences and enabled sources, parse each fetched body in Go, and
	// save the judged candidates as SUGGESTED. No model: the workflow fetches each source
	// with http/request@1 (the platform's egress rules), a person decides
	// every status past SUGGESTED, and nothing leaves Reliant.
	{Tool: ToolGetGtmEventFinderConfig, OutputType: reflect.TypeOf(GetGtmEventFinderConfigOutput{})},
	{Tool: ToolParseGtmEventFeed, OutputType: reflect.TypeOf(ParseGtmEventFeedOutput{})},
	{Tool: ToolSaveGtmEvents, OutputType: reflect.TypeOf(SaveGtmEventsOutput{})},
	// The event calendar's and the event finder's reads and the calendar's
	// one write: list the events a person considers or registered for (and
	// the calls for papers closing soon), and record on an event's notes the
	// calendar event a run put on its owner's own calendar. As an agent
	// would, the node acts as gtm.Actor{Kind: Agent}: past SUGGESTED it can
	// change only an event's notes, fit, cost and size notes, never its
	// status, and nothing leaves Reliant.
	{Tool: ToolListGtmEvents, OutputType: reflect.TypeOf(ListGtmEventsOutput{})},
	{Tool: ToolSaveGtmEvent, OutputType: reflect.TypeOf(gtmEventView{})},
	// run_gtm_blog_publisher: "every morning, put the posts whose time has
	// come on the blog, and ask me about the ones waiting" is the hosted
	// blog publisher. It publishes only held posts a person pressed
	// Publish to blog on (their approval of the exact text, D6), and
	// otherwise reads.
	{Tool: ToolRunGtmBlogPublisher, OutputType: reflect.TypeOf(RunGtmBlogPublisherOutput{})},
	// sync_gtm_ad_results: "every morning, read what my ads spent" is the
	// ads-results workflow. It reads with the platforms' read tools, and
	// changes nothing but the one pause a person's Activate pre-approved.
	{Tool: ToolSyncGtmAdResults, OutputType: reflect.TypeOf(SyncGtmAdResultsOutput{})},
	// The GTM work ledger and prospect keys (gtm_work_tools.go): "claim the
	// prospects I picked, skipping the ones another run holds or that
	// failed too often" and "close them however the run ended" are the
	// first and finally steps of a high-touch workflow (teardown-outreach),
	// and "drop the people we already hold" is a finder's step before it
	// spends. No model decides any of it: the service picks by the ledger
	// and the contacts' unique source keys, and returns ids only.
	{Tool: ToolClaimGtmWork, OutputType: reflect.TypeOf(ClaimGtmWorkOutput{})},
	{Tool: ToolFinishGtmWork, OutputType: reflect.TypeOf(FinishGtmWorkOutput{})},
	{Tool: ToolFilterNewGtmProspects, OutputType: reflect.TypeOf(FilterNewGtmProspectsOutput{})},
	// Shared tasks (work_claim_tools.go): "claim the next ready task" and
	// "close the claim however the run ended" are the first and finally steps
	// of a build or review workflow, and reading the task is what hands its
	// text to the agent's step as data. No model decides any of it, and none
	// accepts work: move_work_task is not here.
	{Tool: ToolClaimWorkTask, OutputType: reflect.TypeOf(ClaimWorkTaskOutput{})},
	{Tool: ToolFinishWorkClaim, OutputType: reflect.TypeOf(FinishWorkClaimOutput{})},
	{Tool: ToolListWork, OutputType: reflect.TypeOf(ListWorkOutput{})},
	{Tool: ToolGetWorkTask, OutputType: reflect.TypeOf(WorkTaskOutput{})},
	{Tool: ToolListWorkGoals, OutputType: reflect.TypeOf(ListWorkGoalsOutput{})},
	// stop_change_arm: "an AI alert pins a regression on one prompt arm, so
	// stop that change" is autopilot-oncall's arm_stop step (forge
	// llm-agent-observability §12, decision 14). It only stops, and only a
	// change whose people opted in to Autopilot stopping it; the attribution
	// is the graph's, from the telemetry, never a model's choice.
	{Tool: ToolStopChangeArm, OutputType: reflect.TypeOf(StopChangeArmOutput{})},
	// list_triggers, pause_trigger and update_trigger_activation: "find my
	// own workflow's activation, then change its params or pause it" is how
	// a workflow acts on what its owner chose, with no model holding the
	// write. The list reads the owner's own triggers. Both writes go through
	// ManageActivation, where the owner's automation-approvals setting
	// decides as it does for an agent's call: a node shows no approval card,
	// so a change that needs one is refused (by default, one that widens the
	// activation's power), and every change is audit logged with the chat,
	// thread and node that made it. Resuming, creating and deleting are not
	// exposed. An unattended run's node may use them, as naming the tool is
	// the author's explicit opt-in (unattended.go).
	{Tool: ToolListTriggers, OutputType: reflect.TypeOf(ListTriggersNodeOutput{})},
	{Tool: ToolPauseTrigger, OutputType: reflect.TypeOf(TriggerNodeOutput{})},
	{Tool: ToolUpdateTriggerActivation, OutputType: reflect.TypeOf(TriggerNodeOutput{})},
}

// NodeExposedTools returns every tool that opted in to node exposure, ordered
// by name so a palette and its tests are deterministic.
func NodeExposedTools() []NodeExposure {
	exposures := make([]NodeExposure, len(nodeExposedTools))
	copy(exposures, nodeExposedTools)
	sort.Slice(exposures, func(i, j int) bool { return exposures[i].Tool < exposures[j].Tool })
	return exposures
}

// IsNodeExposedTool reports whether a tool may be invoked as a workflow node.
// This is the check an invoke_tool node is validated against: naming a tool
// that did not opt in is an error, not a silent no-op, because the alternative
// is a workflow that looks correct and does nothing.
func IsNodeExposedTool(name string) bool {
	for _, exposure := range nodeExposedTools {
		if exposure.Tool == name {
			return true
		}
	}
	return false
}

// NodeOutputSchema returns the JSON schema of a node-exposed tool's structured
// output, or nil when the tool did not opt in.
//
// The reflector settings match fullParamSchema's deliberately: a validator that
// disagreed with the tool's own schema about references or additional
// properties would report field errors the tool would not.
func NodeOutputSchema(name string) *jsonschema.Schema {
	for _, exposure := range nodeExposedTools {
		if exposure.Tool != name || exposure.OutputType == nil {
			continue
		}
		reflector := jsonschema.Reflector{
			AllowAdditionalProperties: false,
			DoNotReference:            true,
		}
		return ResolveSchemaRefs(reflector.ReflectFromType(exposure.OutputType))
	}
	return nil
}
