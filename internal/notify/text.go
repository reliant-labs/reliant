// Copyright (c) 2026 Reliant Labs

package notify

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The words of a message. They come from this file and from the names of
// automations, projects and (with includeTitles) chats, never from an item's
// payload.

// wording is how one kind of item is told.
type wording struct {
	// title is a message about one such item alone.
	title string
	// one and many start its line, many with the count in front.
	one, many string
}

var (
	otherWording = wording{"Something needs you", "Something needs you", "things need you"}

	wordings = map[reliantv1.InboxItemKind]wording{
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL: {
			"An agent needs your approval", "Approval needed", "approvals needed"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_QUESTION: {
			"An agent has a question for you", "Question for you", "questions for you"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_WAITING_FOR_MACHINE: {
			"A run is waiting for its machine", "Waiting for a machine", "runs waiting for a machine"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_PERSONAL_FUNDING: {
			"A chat asks to use your own AI account", "Asks to use your own AI account", "chats ask to use your own AI account"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING: {
			"An automation is failing", "Automation failing", "automations failing"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_LAUNCH_FAILED: {
			"An automation could not start", "Automation could not start", "automations could not start"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_RUN_PAUSED: {
			"An automation's run is paused", "Automation run paused", "automation runs paused"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_NEEDS_SETUP: {
			"An automation needs setup", "Automation needs setup", "automations need setup"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_DEFINITION_BROKEN: {
			"A workflow file is broken", "Workflow file broken", "workflow files broken"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_NO_ORG_ACCOUNT: {
			"An automation has no AI account to run on", "Automation has no AI account", "automations have no AI account"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATIONS_ON_PERSONAL_ACCOUNTS: {
			"Some automations use your own AI accounts", "Automations use your own AI accounts", "notices about automations on your own AI accounts"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_RECOVERY: {
			"A workspace recovery needs you", "Workspace recovery needs you", "workspace recoveries need you"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE: {
			"You have a new notice", "New notice", "new notices"},
		reliantv1.InboxItemKind_INBOX_ITEM_KIND_MACHINE_ALERT: {
			"One of your machines has a problem", "Machine problem", "machine problems"},
	}
)

func wordingOf(it *reliantv1.InboxItem) wording {
	if w, ok := wordings[it.GetKind()]; ok {
		return w
	}
	return otherWording
}

// compose writes the message about items, all of one org. appURL is the web
// app's origin.
func compose(id, appURL, orgID string, reason Reason, items []OpenItem, includeTitles bool) Message {
	m := Message{ID: id, Reason: reason, OrgID: orgID, Path: inboxPath(orgID)}

	items = slices.Clone(items)
	slices.SortStableFunc(items, func(a, b OpenItem) int {
		if a.group() != b.group() {
			return int(a.group()) - int(b.group())
		}
		return a.since().Compare(b.since())
	})
	type lineKey struct {
		words   wording
		subject string
	}
	var keys []lineKey
	byLine := map[lineKey][]OpenItem{}
	for _, o := range items {
		k := lineKey{wordingOf(o.Item), subjectOf(o.Item, includeTitles)}
		if _, seen := byLine[k]; !seen {
			keys = append(keys, k)
		}
		byLine[k] = append(byLine[k], o)
	}
	for _, k := range keys {
		of := byLine[k]
		if len(m.Lines) == MaxLines {
			m.More += len(of)
			continue
		}
		text, path := k.words.one, inboxPath(orgID)
		if len(of) > 1 {
			text = fmt.Sprintf("%d %s", len(of), k.words.many)
		} else {
			path = itemPath(orgID, of[0].Item)
		}
		if k.subject != "" {
			text += ": " + k.subject
		} else if of[0].Item.GetChatId() != "" {
			text += " in a chat"
		}
		m.Lines = append(m.Lines, Line{Text: cut(text, MaxLine), Path: path, URL: appURL + path})
	}
	if len(m.Lines) == 1 {
		m.Path = m.Lines[0].Path
	}
	m.URL = appURL + m.Path
	m.Title = cut(titleOf(reason, items), MaxTitle)
	return m
}

// TestMessage is the message a person asks for in settings to see that a
// channel works. appURL is the web app's origin, and orgID the org whose
// connection sends it, "" for their own.
func TestMessage(id, appURL, orgID string) Message {
	path := inboxPath(orgID)
	return Message{
		ID: id, Reason: ReasonTest, OrgID: orgID, Title: "Notifications from Reliant are working",
		Path: path, URL: strings.TrimRight(strings.TrimSpace(appURL), "/") + path,
	}
}

func titleOf(reason Reason, items []OpenItem) string {
	n := len(items)
	switch reason {
	case ReasonReminder:
		if n == 1 {
			return "Still waiting for you"
		}
		return fmt.Sprintf("%d things are still waiting for you", n)
	case ReasonDigest:
		if n == 1 {
			return "Daily summary: 1 thing in your Inbox"
		}
		return fmt.Sprintf("Daily summary: %d things in your Inbox", n)
	}
	if n == 1 {
		return wordingOf(items[0].Item).title
	}
	return fmt.Sprintf("%d things need you", n)
}

// subjectOf is what a line names: the automation, else the chat when titles
// are allowed (one can be the start of the person's own first message), else
// the project. Chats of no project are in the project "General chats".
func subjectOf(it *reliantv1.InboxItem, includeTitles bool) string {
	names := []string{it.GetTriggerName()}
	if includeTitles {
		names = append(names, it.GetChatTitle())
	}
	for _, name := range append(names, it.GetProjectName()) {
		if s := oneLine(name); s != "" {
			return s
		}
	}
	return ""
}

// pathID is an id that is safe as one path segment.
var pathID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// noticePath is an app page a workflow's notice may open: a known area, with
// no query, which could carry anything.
var noticePath = regexp.MustCompile(`^/(gtm|workflows)(/[A-Za-z0-9_-]{1,64}){0,5}$`)

func itemPath(orgID string, it *reliantv1.InboxItem) string {
	if it.GetKind() == reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE {
		if link := it.GetNotice().GetLink(); noticePath.MatchString(link) {
			return inOrg(orgID, link)
		}
		return inboxPath(orgID)
	}
	if id := it.GetChatId(); pathID.MatchString(id) {
		return inOrg(orgID, "/c/"+id)
	}
	return inboxPath(orgID)
}

// inboxPath is the org's whole Inbox. Without the parameter the page shows the
// project the person last looked at.
func inboxPath(orgID string) string { return inOrg(orgID, "/inbox?projects=all") }

func inOrg(orgID, page string) string {
	if orgID == "" {
		return page
	}
	return "/o/" + url.PathEscape(orgID) + page
}

// oneLine is s on one line, without control and invisible formatting
// characters (which can reorder or hide the text around them).
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func cut(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return s
}
