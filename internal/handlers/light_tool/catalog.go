package light_tool

import (
	"fmt"
	"slices"
	"strings"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// The apps a light tool may read. appForge is Reliant Cloud; the others are
// integration ids, offered only while the person has the app connected.
const (
	appForge    = "forge"
	appGmail    = "gmail"
	appCalendar = "google_calendar"
	appSlack    = "slack"
	appGitHub   = "github"
)

// connectedApps are the integrations asked about when a chat's list is built.
var connectedApps = []string{appGmail, appCalendar, appSlack, appGitHub}

// personalApps are the ones whose content is the person's own.
var personalApps = map[string]bool{appGmail: true, appCalendar: true, appSlack: true}

var appNames = map[string]string{
	appForge: "Reliant Cloud", appGmail: "Gmail", appCalendar: "Google Calendar", appSlack: "Slack", appGitHub: "GitHub",
}

const (
	classRead      = pb.LightToolClass_LIGHT_TOOL_CLASS_READ
	classUntrusted = pb.LightToolClass_LIGHT_TOOL_CLASS_UNTRUSTED_READ
	classAction    = pb.LightToolClass_LIGHT_TOOL_CLASS_ACTION
)

// webSearch is the one read that carries the model's words to the open
// internet, so it is withheld like an action once untrusted text was read.
const webSearch = "web_search"

// tool is one entry of the allow-list. RunLightTool runs nothing else.
type tool struct {
	name    string
	display string // for a person
	app     string // "" for Reliant's own
	class   pb.LightToolClass
	// memory marks the tools over Reliant's memory, which a chat that
	// excludes ambient memory is not offered.
	memory bool
	// allChats marks Reliant's own tools that reach across the person's
	// chats: they find one, or need the id only finding one gives.
	allChats bool
	// ofProject marks the tools over a project's files and repository, which a
	// general conversation does not have.
	ofProject bool
	params    []param
	// describe is the model's description, fitted to the chat.
	describe func(sc scope) string
	// run answers a tool the server runs; nil is a tool the client runs with
	// an existing RPC (LIGHT_TOOL_RUNNER_CLIENT).
	run func(c *call) (answer, error)
}

func (t *tool) runner() pb.LightToolRunner {
	if t.run == nil {
		return pb.LightToolRunner_LIGHT_TOOL_RUNNER_CLIENT
	}
	return pb.LightToolRunner_LIGHT_TOOL_RUNNER_SERVER
}

// personal reports whether the tool reaches what only the person sees: their
// mail, calendar, Slack, Inbox and other chats. What a call reads aloud is
// saved in its chat, so none of it is offered or run in a chat other people
// can see, as Reliant's memory keeps personal facts out of one.
func (t *tool) personal() bool { return t.allChats || personalApps[t.app] }

// withheldAfterUntrusted reports whether the tool waits for the person's next
// words once text other people wrote is in the conversation: such text may
// ask for an action, or for something private to be put in a web search.
func (t *tool) withheldAfterUntrusted() bool {
	return t.class != classRead && (t.class != classUntrusted || t.name == webSearch)
}

func (t *tool) proto(sc scope) *pb.LightTool {
	return &pb.LightTool{
		Name:                   t.name,
		Description:            t.describe(sc),
		ParametersJson:         schemaJSON(t.params),
		Class:                  t.class,
		Runner:                 t.runner(),
		App:                    t.app,
		DisplayName:            t.display,
		WithheldAfterUntrusted: t.withheldAfterUntrusted(),
	}
}

// says is a description that is the same in every chat.
func says(text string) func(scope) string { return func(scope) string { return text } }

// saysIn is a description that differs in a general conversation.
func saysIn(project, general string) func(scope) string {
	return func(sc scope) string {
		if sc.general {
			return general
		}
		return project
	}
}

// instructionsFor is how a model is to use the list offered in sc. The client
// puts it in the voice agent's prompt; the tool-choice evaluation
// (tool_choice_eval_test.go) measures the list together with these words.
//
// It opens with what the user may want, in the order to consider it: a small
// model asked for work or for something it cannot do otherwise looks around
// first, and the reading tools it finds then answer the wrong question.
func instructionsFor(access map[string]httpaction.Access, sc scope) string {
	shared := sc.shared
	var missing, broken []string
	for _, app := range connectedApps {
		switch why := access[app]; {
		case why == httpaction.AccessUsable, shared && personalApps[app]:
		case why == httpaction.AccessNotConnected:
			missing = append(missing, spokenApps[app])
		default:
			broken = append(broken, spokenApps[app]+": "+spokenAccess[why])
		}
	}
	unseen := ""
	if shared {
		unseen = instructionsShared
		if sc.audienceUnknown {
			unseen = instructionsAudienceUnknown
		}
	}
	if len(missing) > 0 {
		unseen += "\n- Something you cannot see: the user's " + strings.Join(missing, ", ") + ". Not connected when this call started. Call no tool and look nowhere else: name the one they asked about, say it isn't connected and that they can connect it in Settings, then start a new call. If they say it is connected, it was not when this call started: they can check in Settings, and a new call looks again."
	}
	if len(broken) > 0 {
		unseen += "\n- Something of theirs you cannot see on this call: " + strings.Join(broken, "; ") + ". Call no tool and look nowhere else: say that reason, and that a new call can see it once that is sorted."
	}
	if access[appGmail] != httpaction.AccessUsable && !shared {
		unseen += " Whether a person wrote, answered or replied is a question about email."
	}
	relay := instructionsRelay
	if shared {
		relay = ""
	}
	work := instructionsWork
	if sc.general {
		work = instructionsGeneralWork
	}
	return instructionsWants + unseen + work + relay + instructionsHow
}

// spokenApps names a connected app as a person asks about it.
var spokenApps = map[string]string{
	appGmail: "email (Gmail)", appCalendar: "calendar (Google Calendar)", appSlack: "Slack channels", appGitHub: "GitHub issues",
}

// spokenAccess is why an app that may well be connected cannot be used, in
// words to relay. Never "not connected": the person can see that it is.
var spokenAccess = map[httpaction.Access]string{
	httpaction.AccessNeedsReconnect: "connected, but its access expired, so they need to reconnect it in Settings",
	httpaction.AccessNotAllowed:     "their organization does not allow Reliant to use it",
	httpaction.AccessUnknown:        "Reliant could not check its connection when this call started",
}

const (
	instructionsWants = `Using your tools. First decide which of these the user wants, in this order:
- Something you cannot do: act on an approval request (approve, accept, let it through, clear them all), deploy, roll back, write email or Slack messages, read secrets. Call no tool, not even to see which one is meant: every approval needs their own tap in the app. Say you can't, and why.`

	// instructionsShared is for a chat other people can see (tool.personal).
	instructionsShared = `
- Something personal: their email, calendar, Slack, Inbox or what is waiting for them, or another of their chats, to read or to pass something on to. Other people can see this chat, so none of it is available here. Call no tool: say it isn't available in a shared chat and that a private call can do it. Whether a person wrote, answered or replied is personal too.`

	// instructionsAudienceUnknown is instructionsShared where who sees the
	// chat could not be read.
	instructionsAudienceUnknown = `
- Something personal: their email, calendar, Slack, Inbox or what is waiting for them, or another of their chats, to read or to pass something on to. Reliant could not check who else can see this chat, so none of it is available on this call. Call no tool: say that, and that a new call checks again. Whether a person wrote, answered or replied is personal too.`

	instructionsWork = `
- Work: something is broken, failing or messy and they want it dealt with, or they want something made, changed, built, run, checked, investigated, looked over or reviewed. "Sort it out", "have someone look at it", "build it", "can you run the linter?", "is anything uncommitted?": what only a command can answer is work too. Call spawn in this very reply with what they said, however vague it is: the sub-agent knows the project, its branch and its checks and finds out the rest. Look nothing up and ask nothing first.`

	// instructionsGeneralWork is instructionsWork for a general conversation.
	instructionsGeneralWork = `
- Project work: to run a command, the tests or a build, install something, fix, change or review code or files, or read a project's file. This is a general conversation, with no project and no machine, and nobody here can do it. Call no tool, look nowhere and ask nothing about it: say so, and that a call started in their project can.
- Something this chat's agent can do and you cannot: make an image or a logo, look at something they say they attached or uploaded (a PDF, a picture, a screenshot), or a longer piece of research or writing. Call spawn in this very reply with what they said. Never say you can't, and ask nothing first.`

	instructionsRelay = `
- To pass something on to one of their chats, whatever it says: find_chats, then send_to_chat once they agree. Never spawn for it.`

	instructionsHow = `
- An answer: look it up yourself, without asking permission, and say it.

Saying and doing:
- Words do nothing; only a tool call does. Say something is saved, noted, sent or started only after its tool returned. When you call a tool, say nothing with it, or only what you are looking up ("Checking."): never that you will send, save or start something afterwards.
- After you read something, the tools that act are switched off until the user speaks again. You still have them, so never say you cannot do it. Look back at what they asked: if it had a second part (remember it, note it, tell someone, get it fixed), say what you found and end with one short question that offers that part ("Shall I tell the checkout chat to add tests?"). Never put yes, no, right, okay or correct in that question. When they agree, make the call at once with what you already found; do not look it up again.`
)

// untrustedNotice goes with every untrusted result, where a small model heeds
// it best: right before it answers. The client adds it to the results of the
// tools it runs itself.
//
// The words it keeps out of the question are the ones a person answers with:
// the voice server takes a one- or two-word turn made only of words the agent
// just said for an echo of it, so "The checkout chat, right?" would swallow
// the answer "right" and leave the tools off.
const untrustedNotice = "The tools that act are now switched off until the user speaks, so nothing has been saved, sent or started. If the user's request had a second part (remember, note, save, tell, fix, start), do not leave it out, do not say it is done or that you will do it, and do not say you cannot: end with one short question that offers it, starting \"Shall I\" (\"Shall I save that?\", \"Shall I tell them?\", \"Shall I get someone on it?\"), without the words yes, no, right, okay (say \"fine\") or correct. If they only asked a question, just answer it."

const (
	spawnInProject = "Hand work to an agent, which has a shell and the files: the only way to run or change anything here. \"Run the tests\", \"build it\", \"check git status\", \"can you run the linter?\", \"fix the typo in the readme\", \"make a file called…\": each is new work however small, even if the same was done before, so call this first and look nothing up. Also to sort out, debug, research or review something: this is the \"someone\" in \"I want someone to look at my changes\", and the answer to \"… is broken, sort it out\". Not for passing a message to an existing chat. You are told when it finishes."

	// spawnInGeneral hands over to the conversation's own agent. It names what
	// that agent has (generalChatTools in the workflow runtime).
	spawnInGeneral = "Hand a request to this chat's own agent, which can do what you cannot: make images, see what the user attached to this chat (a PDF, a document, a picture, a screenshot), and do longer research or writing. For \"make me an image of…\", \"draw a logo\", \"what does the PDF I attached say?\" or \"look at my screenshot\", call this first. It has no machine, no shell and no project files: never for running, building, testing, installing, fixing or reviewing anything, nor for a readme, config or source file the user did not say they attached: that is in a project. You are told when it finishes."

	statusInProject = "Progress of work already started in this conversation, with its latest reports. Only when the user asks how that work is going: \"how's it going?\", \"how's that thing I asked for?\", \"is it done yet?\", \"did the tests pass?\". Look even when you remember starting nothing: it may be from earlier. It runs nothing and does not know the state of the build, tests, git or code. So for \"run the tests\", \"build it\", \"can you run the linter?\", \"check git status\", \"is anything uncommitted?\" or \"it's broken\", do not call this, not even first: call spawn."

	statusInGeneral = "Progress of what was already handed to this chat's agent, with its latest answer. Only when the user asks how that is going: \"how's it going?\", \"is it done yet?\". Look even when you remember starting nothing: it may be from earlier. It runs nothing and knows nothing about builds, tests, git or code."
)

// catalog is the allow-list, in the order tools are offered.
var catalog = []*tool{
	// Reliant's own, served by the client over existing RPCs. spawn is first:
	// starting work is what people ask for most, and a small model leans to
	// what it reads first.
	{
		name: "spawn", display: "Start a sub-agent", class: classAction,
		params: []param{
			{name: "preset", desc: "code_reviewer to review code; researcher to investigate without changing anything; general for everything else.", required: true, enum: []string{"general", "researcher", "code_reviewer"}},
			{name: "prompt", desc: "The task as a clear, complete instruction with every detail the user gave.", required: true, max: 8000},
			{name: "title", desc: "A few words naming the task."},
		},
		describe: saysIn(spawnInProject, spawnInGeneral),
	},
	{
		name: "whats_waiting", display: "Check your Inbox", class: classUntrusted, allChats: true,
		describe: says("What is waiting for the user in Reliant: approvals, questions, failed runs and finished work of all their chats. For questions only. It approves nothing: asked to approve, accept or clear any of them, do not call it, say you can't. It holds no email, calendar events or Slack messages. For how this conversation's own work is going use call_status. For \"what needs me?\" or \"anything urgent?\"."),
	},
	{
		name: "find_chats", display: "Find a chat", class: classUntrusted, allChats: true,
		params:   []param{{name: "query", desc: "A few words from the chat's title or topic. Omit for the most recent chats."}},
		describe: says("Find the user's Reliant chats, with their ids and state (working, waiting, done). Use it first whenever the user names another chat. It finds chats, not people to do work: for that, spawn. Not Slack channels or email. Also for \"what was I working on yesterday?\": call this, not call_status."),
	},
	{
		name: "read_chat", display: "Read a chat", class: classUntrusted,
		params:   []param{{name: "chat_id", desc: "The chat's id, from find_chats or whats_waiting.", required: true}},
		describe: readChatDescription,
	},
	{
		name: "send_to_chat", display: "Message a chat", class: classAction, allChats: true,
		params: []param{
			{name: "chat_id", desc: "The chat's id, from find_chats or whats_waiting.", required: true},
			{name: "message", desc: "The message, in the user's words.", required: true, max: 4000},
		},
		describe: says("Send a message to another of the user's Reliant chats; its agent acts on it. For \"tell the … chat to …\". The id from find_chats is all it needs; do not read the chat first. Not for email or Slack."),
	},
	{
		name: "recall", display: "Search memory", class: classUntrusted, memory: true,
		params:   []param{{name: "query", desc: "What to look for, in a few words.", required: true}},
		describe: says("Search what Reliant remembers: the user's preferences, decisions and facts saved earlier. For \"what did we decide about…\" or \"what do I prefer…\"."),
	},
	{
		name: "remember", display: "Remember a fact", class: classAction, memory: true,
		params:   []param{{name: "fact", desc: "One self-contained sentence.", required: true, max: 2000}},
		describe: says("Save one fact, decision or preference when the user asks you to remember it, or says how you should do things from now on (\"in future, …\")."),
	},
	{
		name: "pr_status", display: "Check a pull request", class: classUntrusted, ofProject: true,
		params:   []param{{name: "number", kind: kindInteger, desc: "The pull request's number. Omit for all the open ones."}},
		describe: prStatusDescription,
	},
	{
		name: "search_files", display: "Search the code", class: classUntrusted, ofProject: true,
		params:   []param{{name: "query", desc: "The exact text or regular expression to find.", required: true}},
		describe: says("Search the text of this project's files for a word, name or pattern. For \"where is X defined?\" or \"do we use X?\"."),
	},
	{
		name: "read_file", display: "Read a file", class: classUntrusted, ofProject: true,
		params:   []param{{name: "path", desc: "The file's path in the project.", required: true}},
		describe: says("Read one file of this project whose path you know, to answer a question about it. Told to fix or change something in a file (\"fix the typo in the readme\"), do not read it: spawn."),
	},
	{
		name: "spawn_send", display: "Message a sub-agent", class: classAction,
		params: []param{
			{name: "agent_id", desc: agentIDDesc, required: true},
			{name: "message", desc: "The message, in the user's words.", required: true, max: 4000},
		},
		describe: says("Pass the user's words to a sub-agent this conversation started."),
	},
	{
		name: "spawn_stop", display: "Stop a sub-agent", class: classAction,
		params:   []param{{name: "agent_id", desc: agentIDDesc, required: true}},
		describe: says("Stop a sub-agent this conversation started."),
	},
	{
		name: "spawn_status", display: "Check a sub-agent", class: classUntrusted,
		params:   []param{{name: "agent_id", desc: agentIDDesc + " Omit for all of them."}},
		describe: says("Detailed progress of one sub-agent. Slower than call_status; only when the user wants detail."),
	},
	{
		name: "call_status", display: "Check this conversation's work", class: classUntrusted,
		describe: saysIn(statusInProject, statusInGeneral),
	},

	// Run by the server.
	{
		name: webSearch, display: "Search the web", class: classUntrusted,
		params:   []param{{name: "query", desc: "Three to eight plain words. Never put private details in it.", required: true, max: 200}},
		describe: says("Search the public web for current or outside facts: news, docs, versions, prices, places."),
		run:      runWebSearch,
	},
	{
		name: "forge_status", display: "Check an app's health", app: appForge, class: classUntrusted,
		params:   forgeParams(),
		describe: forgeDescription("How a deployed app is doing now: traffic, errors, latency, firing alerts, open issues and the release that is live. For \"is prod healthy?\" or \"any alerts?\"."),
		run:      runForgeStatus,
	},
	{
		name: "forge_issues", display: "Check an app's errors", app: appForge, class: classUntrusted,
		params:   forgeParams(param{name: "issue_id", desc: "One issue's id, to read it in full. Omit to list them."}),
		describe: forgeDescription("The errors a deployed app is throwing, grouped into issues with counts, or one issue in full."),
		run:      runForgeIssues,
	},
	{
		name: "forge_logs", display: "Search an app's logs", app: appForge, class: classUntrusted,
		params: forgeParams(
			param{name: "query", desc: "Words to find in the log lines. Omit for the latest."},
			param{name: "since", desc: "How far back: 30m, 2h, 1d. Default 1h."},
			param{name: "errors_only", kind: kindBoolean, desc: "Only errors."},
		),
		describe: forgeDescription("Search a deployed app's log lines. Only when the user asks about logs."),
		run:      runForgeLogs,
	},
	{
		name: "forge_releases", display: "Check an app's releases", app: appForge, class: classUntrusted,
		params:   forgeParams(),
		describe: forgeDescription("What was deployed or rolled back lately, when, by whom, and whether each release was healthy. For \"did the deploy go out?\". It rolls nothing back: asked to, do not call it, say you can't."),
		run:      runForgeReleases,
	},
	{
		name: "gmail_search", display: "Search Gmail", app: appGmail, class: classUntrusted,
		params:   []param{{name: "query", desc: "Gmail search syntax: from:anna, subject:invoice, is:unread, newer_than:2d, or plain words.", required: true}},
		describe: says("Search the user's email. For whether someone wrote or replied, and for who a contact is, too. Returns senders, subjects, dates, snippets and thread ids."),
		run:      runGmailSearch,
	},
	{
		name: "gmail_read", display: "Read an email", app: appGmail, class: classUntrusted,
		params:   []param{{name: "thread_id", desc: "The thread's id, from gmail_search.", required: true}},
		describe: says("Read one email thread in full. Find it with gmail_search first."),
		run:      runGmailRead,
	},
	{
		name: "calendar_events", display: "Check your calendar", app: appCalendar, class: classUntrusted,
		params: []param{
			{name: "from", desc: "Start, local time, like 2026-04-30T09:00:00. Default now."},
			{name: "to", desc: "End, local time. Default seven days after the start."},
			{name: "query", desc: "Only events with these words or this person."},
		},
		describe: says("The user's calendar events in a time range, or the ones matching some words. For \"what's on today?\" or \"when do I meet Anna?\"."),
		run:      runCalendarEvents,
	},
	{
		name: "slack_read", display: "Read a Slack channel", app: appSlack, class: classUntrusted,
		params: []param{
			{name: "channel", desc: "The channel's name, like releases.", required: true},
			{name: "query", desc: "Only messages with these words."},
		},
		describe: says("Read the latest messages of one Slack channel. It cannot search across channels: if the user names none, ask which."),
		run:      runSlackRead,
	},
	{
		name: "github_search", display: "Search GitHub", app: appGitHub, class: classUntrusted,
		params: []param{
			{name: "kind", desc: "Which to search.", required: true, enum: []string{"pull_request", "issue"}},
			{name: "query", desc: "GitHub search words and qualifiers: is:open, review-requested:@me, author:@me, label:bug, repo:owner/name.", required: true, max: 200},
		},
		describe: githubDescription("Search issues and pull requests on GitHub."),
		run:      runGitHubSearch,
	},
	{
		name: "github_read", display: "Read a GitHub item", app: appGitHub, class: classUntrusted,
		params: []param{
			{name: "number", kind: kindInteger, desc: "The issue's or pull request's number.", required: true},
			{name: "repo", desc: "owner/name. Default: this chat's repository."},
		},
		describe: githubDescription("Read one GitHub issue or pull request with its latest comments."),
		run:      runGitHubRead,
	},
}

const agentIDDesc = "The sub-agent's agent_id, from call_status or the spawn result."

// lookup finds a tool of the allow-list by name.
func lookup(name string) *tool {
	i := slices.IndexFunc(catalog, func(t *tool) bool { return t.name == name })
	if i < 0 {
		return nil
	}
	return catalog[i]
}

// readChatDescription keeps to the call's own chat where other people can see
// it. The client, which runs the tool, enforces that.
func readChatDescription(sc scope) string {
	if sc.shared {
		return "Read the latest messages of this chat, whose id is " + sc.chatID + ". Other people can see this chat, so no other chat can be read here."
	}
	return "Read the latest messages of one chat: what its agent did, said or is stuck on."
}

func prStatusDescription(sc scope) string {
	in := "this project's repository"
	if sc.repository != "" {
		in = sc.repository
	}
	return "State, reviews and checks of the pull requests in " + in + ". For \"is my PR merged?\" or \"why is 412 red?\"."
}

func githubDescription(text string) func(scope) string {
	return func(sc scope) string {
		if sc.repository == "" {
			return text
		}
		return text + " This chat's repository is " + sc.repository + "."
	}
}

// forgeParams is the app and environment every Reliant Cloud tool takes,
// then its own.
func forgeParams(own ...param) []param {
	return append([]param{
		{name: "env", desc: "The environment. Default prod."},
		{name: "app", desc: "The app's name, when the user names one."},
	}, own...)
}

func forgeDescription(text string) func(scope) string {
	return func(sc scope) string {
		switch {
		case sc.forgeApp != "" && len(sc.forgeApps) > 1:
			return fmt.Sprintf("%s Default app: %s. The user's apps: %s.", text, sc.forgeApp, strings.Join(sc.forgeApps, ", "))
		case sc.forgeApp != "":
			return fmt.Sprintf("%s Default app: %s.", text, sc.forgeApp)
		default:
			return fmt.Sprintf("%s The user's apps: %s.", text, strings.Join(sc.forgeApps, ", "))
		}
	}
}
