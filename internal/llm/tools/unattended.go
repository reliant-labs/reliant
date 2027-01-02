// Copyright (c) 2025 Reliant Labs
package tools

import "strings"

// Unattended runs (runtime.IsUnattended) have nobody attending them. A trigger
// fired the run — a schedule, a webhook, an integration event, another
// workflow's run — or a node ran a phase of it unattended, and every
// sub-workflow and spawned sub-agent inherits the fact. A person's turn is
// attended, even in a chat an automation started: it is a new run, and only
// the launcher marks a run unattended.
//
// Such a run can carry text nobody vetted — a GitHub issue body, an email, a
// Slack message — so it is not handed a tool that would let that text outlive
// the run or act on it outside Reliant: one that changes what a workflow does,
// creates standing work, starts, steers or stops the user's other runs, or
// changes something through an integration. The resolver applies this through
// exclusion, which the menu, load_tool and execution all consult.
//
// A workflow keeps such a tool for its unattended runs by NAMING it, exactly,
// in the step's preloaded_tools or loadable_tools. A name is a decision about
// that step. A tag or "*" sweeps the tool in with nobody deciding, which is the
// path a prompt injection takes, so neither counts. See
// research/TOOL_CAPABILITIES.md §3.9.

// unattendedWithheld is every category of tool an unattended run is not
// handed unless its declaration names the tool, each with the reason a refusal
// gives. Withholding another category is one more entry here.
var unattendedWithheld = []struct {
	withholds func(name string) bool
	reason    string
}{
	{
		// A workflow is standing work: its activations resolve it by name at
		// fire time, so an edit changes what every later run does with nobody
		// watching. create_workflow is here too although a draft cannot run —
		// a draft is one write_workflow away from complete. Scenarios are the
		// workflow's tests; rewriting or deleting one hides a change to it.
		withholds: toolNamed(ToolCreateWorkflow, ToolEditWorkflow, ToolWriteWorkflow,
			ToolWriteScenario, ToolEditScenario, ToolDeleteScenario),
		reason: "unattended runs can't create or change workflows or their test scenarios",
	},
	{
		// start_run's run is attended (agent.start_run), so it would be handed
		// everything withheld here. send_to_run instructs a run that may hold
		// those tools, and control_run stops or resumes the user's own work.
		withholds: toolNamed(ToolStartRun, ToolSendToRun, ToolControlRun, ToolFireTrigger),
		reason:    "unattended runs can't start, message or control other runs",
	},
	{
		// Starting a machine spends the user's money. Named, it still only
		// starts the machine the run's activation targets (machine_tools.go).
		withholds: toolNamed(ToolManageMachine),
		reason:    "unattended runs can't start, stop or resize machines",
	},
	{
		// A machine pool decides where pool-bound runs execute; the tool
		// refuses an unattended call even when a step names it.
		withholds: toolNamed(ToolManageMachinePool),
		reason:    "unattended runs can't define or delete machine pools",
	},
	{
		// A change decides what the user's own users see. Named, it still
		// only drafts, previews and reduces exposure (change_tools.go).
		withholds: toolNamed(ToolManageChange),
		reason:    "unattended runs can't launch, ramp or roll out Forge Changes",
	},
	{
		// A status page draft is text put in front of people to publish.
		// Named, the tool still publishes nothing (status_notice_tools.go).
		withholds: toolNamed(ToolManageStatusNotice),
		reason:    "unattended runs can't draft status page notices unless their step names the tool",
	},
	{
		// stop_change_arm stops only a change a person opted in, but an
		// agent fed outside text must not pick which one: autopilot-oncall
		// runs it as its own invoke_tool node, from its own attribution
		// (not withheld: no agent turn).
		withholds: toolNamed(ToolStopChangeArm),
		reason:    "unattended runs can't stop Forge Changes unless their step names the tool",
	},
	{
		// A GTM email goes out under the user's name to people outside
		// Reliant. A send needs the owner's approval card, which an
		// unattended run cannot show, unless an auto-send rule a person set
		// covers it (internal/gtm/auto.go). Named by a step, the tool still
		// refuses an unattended call no rule covers (internal/gtm/email); not
		// named, it is never reached, so no rule is ever evaluated for it.
		withholds: toolNamed(ToolSendGtmEmail),
		reason:    "unattended runs can't send GTM emails",
	},
	{
		// The CRM sync's writing steps record what the CRM answered:
		// a row's CRM id and status, a deal stage's write, the setup's owner
		// and stages. The gtm-crm-sync workflow runs them as its own
		// invoke_tool nodes (not withheld: no agent turn); an unattended
		// agent fed outside text gets them only when its step names them.
		// list_gtm_crm_outbox only reads.
		withholds: toolNamed(ToolPlanGtmCrmSetup, ToolAckGtmCrmSync, ToolResolveGtmCrmStage),
		reason:    "unattended runs can't record GTM CRM sync results unless their step names the tool",
	},
	{
		// A GTM email's thread holds what its recipients wrote back:
		// outside text nobody vetted, which a run reads only when a step
		// decided it should (a reply drafter, a reply watcher).
		withholds: toolNamed(ToolGetGtmThread),
		reason:    "unattended runs can't read GTM email replies (inbound email is outside text)",
	},
	// record_gtm_reply is not withheld: it is the reply watcher's own
	// unattended step, writes only the run owner's own sent items' threads
	// with what the owner's own mailbox holds, and hands the run no text
	// (get_gtm_thread, above, is the path to the text).
	{
		// A connection proposal is a card a person completes in the
		// connection dialog; with nobody attending it could only wait.
		withholds: toolNamed(ToolProposeConnection),
		reason:    "unattended runs can't ask a person to connect an integration",
	},
	{
		// An integration action that changes something outside Reliant —
		// posts to Slack, sends an email or a text, opens or comments on an
		// issue, makes an HTTP request — puts unvetted text in front of other
		// people under the user's name. Read-only actions stay reachable.
		withholds: MutatingIntegrationAction,
		reason:    "unattended runs can't take integration actions that change something outside Reliant",
	},
}

// unattendedNote follows the reason in every refusal of a withheld tool: the
// model may repeat it, and a person reading the FAILED row learns the opt-in.
const unattendedNote = "Nobody is attending this run, and a workflow step hands an unattended run this tool only by naming it in its tools."

func toolNamed(names ...string) func(string) bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return func(name string) bool { return set[name] }
}

// UnattendedWithholding is why an unattended run is not handed name unless its
// declaration names it, or "" when an unattended run may reach it like any
// other run.
func UnattendedWithholding(name string) string {
	name = strings.TrimSpace(name)
	// A named activation tool is reachable, and the owner's
	// automation-approvals setting then decides each call: one that widens
	// an activation's power needs a card, which an unattended run cannot
	// show, so it is refused (activation_tools.go).
	if IsActivationManagementTool(name) {
		return "unattended runs can't manage trigger activations"
	}
	for _, category := range unattendedWithheld {
		if category.withholds(name) {
			return category.reason
		}
	}
	return ""
}
