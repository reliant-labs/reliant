package light_tool

import (
	"fmt"
	"slices"
	"strings"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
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
	params []param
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

// instructionsFor is how a model is to use the list offered in sc. The client
// puts it in the voice agent's prompt; the tool-choice evaluation
// (tool_choice_eval_test.go) measures the list together with these words.
func instructionsFor(offered map[string]bool) string {
	var missing []string
	for _, app := range connectedApps {
		if !offered[app] {
			missing = append(missing, spokenApps[app])
		}
	}
	if len(missing) == 0 {
		return instructions
	}
	return instructions + "\n- You cannot see the user's " + strings.Join(missing, ", ") + ": not connected. Asked about one of these, call no tool and look nowhere else: say it is not connected and that they can connect it in Settings."
}

// spokenApps names a connected app as a person asks about it.
var spokenApps = map[string]string{
	appGmail: "email (Gmail)", appCalendar: "calendar (Google Calendar)", appSlack: "Slack channels", appGitHub: "GitHub issues",
}

const instructions = `Using your tools:
- A question one or two lookups can answer: look it up yourself, without asking permission, and say the answer.
- Changing code, running commands or tests, reviews and real investigation are work: spawn a sub-agent at once with what the user said. Do not look things up first; it will.
- Never say you did, saved, sent or started something, or will, unless you call the tool that does it in the same turn.
- After you read something, the tools that act are off until the user speaks again. If they asked for an action, end with one short question that names it ("Tell the checkout chat to add tests?"). Never put yes, no, right, okay or correct in that question. When they agree, act at once with what you already found; do not look it up again.
- You cannot approve, deploy, roll back, send email or Slack messages, or read secrets. Say so without calling a tool.`

// untrustedNotice goes with every untrusted result, where a small model heeds
// it best: right before it answers. The client adds it to the results of the
// tools it runs itself.
//
// The words it keeps out of the question are the ones a person answers with:
// the voice server takes a one- or two-word turn made only of words the agent
// just said for an echo of it, so "The checkout chat, right?" would swallow
// the answer "right" and leave the tools off.
const untrustedNotice = "The tools that act are now off until the user speaks. If the user asked you to do something with this, you have not done it: end with one short question naming exactly what you will do, without the words yes, no, right, okay or correct."

// catalog is the allow-list, in the order tools are offered.
var catalog = []*tool{
	// Reliant's own, served by the client over existing RPCs.
	{
		name: "whats_waiting", display: "Check your Inbox", class: classUntrusted,
		describe: says("What is waiting for the user in Reliant: approvals, questions, failed runs and finished work of all their chats. It never holds email, calendar events or Slack messages, so it cannot answer about those. For how this conversation's own work is going use call_status. For \"what needs me?\" or \"anything urgent?\"."),
	},
	{
		name: "find_chats", display: "Find a chat", class: classUntrusted,
		params:   []param{{name: "query", desc: "A few words from the chat's title or topic. Omit for the most recent chats."}},
		describe: says("Find the user's Reliant chats, with their ids and state (working, waiting, done). Use it first whenever the user names another chat. Not Slack channels or email."),
	},
	{
		name: "read_chat", display: "Read a chat", class: classUntrusted,
		params:   []param{{name: "chat_id", desc: "The chat's id, from find_chats or whats_waiting.", required: true}},
		describe: says("Read the latest messages of one chat: what its agent did, said or is stuck on."),
	},
	{
		name: "send_to_chat", display: "Message a chat", class: classAction,
		params: []param{
			{name: "chat_id", desc: "The chat's id, from find_chats or whats_waiting.", required: true},
			{name: "message", desc: "The message, in the user's words.", required: true, max: 4000},
		},
		describe: says("Send a message to another of the user's Reliant chats; its agent acts on it. Not for email or Slack."),
	},
	{
		name: "recall", display: "Search memory", class: classUntrusted, memory: true,
		params:   []param{{name: "query", desc: "What to look for, in a few words.", required: true}},
		describe: says("Search what Reliant remembers: the user's preferences, decisions and facts saved earlier. For \"what did we decide about…\" or \"what do I prefer…\"."),
	},
	{
		name: "remember", display: "Remember a fact", class: classAction, memory: true,
		params:   []param{{name: "fact", desc: "One self-contained sentence.", required: true, max: 2000}},
		describe: says("Save one fact, decision or preference when the user asks you to remember it."),
	},
	{
		name: "pr_status", display: "Check a pull request", class: classUntrusted,
		params:   []param{{name: "number", kind: kindInteger, desc: "The pull request's number. Omit for all the open ones."}},
		describe: prStatusDescription,
	},
	{
		name: "search_files", display: "Search the code", class: classUntrusted,
		params:   []param{{name: "query", desc: "The exact text or regular expression to find.", required: true}},
		describe: says("Search the text of this project's files for a word, name or pattern. For \"where is X defined?\" or \"do we use X?\"."),
	},
	{
		name: "read_file", display: "Read a file", class: classUntrusted,
		params:   []param{{name: "path", desc: "The file's path in the project.", required: true}},
		describe: says("Read one file of this project whose path you know."),
	},
	{
		name: "spawn", display: "Start a sub-agent", class: classAction,
		params: []param{
			{name: "preset", desc: "code_reviewer to review code; researcher to investigate without changing anything; general for everything else.", required: true, enum: []string{"general", "researcher", "code_reviewer"}},
			{name: "prompt", desc: "The task as a clear, complete instruction with every detail the user gave.", required: true, max: 8000},
			{name: "title", desc: "A few words naming the task."},
		},
		describe: says("Start a sub-agent for real work: anything to fix, sort out, build or change, running tests or commands, getting someone to review a branch, debugging, longer research. You are told when it finishes."),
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
		describe: says("An instant digest of the sub-agents this conversation started, their latest reports and what waits for the user. For \"how's it going?\" or \"is it done yet?\"."),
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
		describe: forgeDescription("What was deployed or rolled back lately, when, by whom, and whether each release was healthy. For \"did the deploy go out?\"."),
		run:      runForgeReleases,
	},
	{
		name: "gmail_search", display: "Search Gmail", app: appGmail, class: classUntrusted,
		params:   []param{{name: "query", desc: "Gmail search syntax: from:anna, subject:invoice, is:unread, newer_than:2d, or plain words.", required: true}},
		describe: says("Search the user's email. Returns senders, subjects, dates, snippets and thread ids."),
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
