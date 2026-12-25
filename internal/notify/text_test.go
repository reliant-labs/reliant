// Copyright (c) 2026 Reliant Labs

package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

const testApp = "https://app.example.test"

var since = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// secret is in every field a message must never carry.
const secret = "SECRET"

func withSecrets() []OpenItem {
	metadata := secret
	base := func(kind reliantv1.InboxItemKind, id string) *reliantv1.InboxItem {
		return &reliantv1.InboxItem{
			Kind: kind, Category: reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, ItemId: id + secret, RunId: secret,
			TriggerId: secret, WorkflowName: secret, ProjectId: secret, ProjectName: "Website", ChatTitle: "Title " + secret,
			WaitingSince: since.Format(time.RFC3339Nano),
		}
	}
	a := base(reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL, "a")
	a.Payload = &reliantv1.InboxItem_Approval{Approval: &reliantv1.InboxApproval{ApprovalId: secret, Title: secret}}
	q := base(reliantv1.InboxItemKind_INBOX_ITEM_KIND_QUESTION, "q")
	q.Payload = &reliantv1.InboxItem_Question{Question: &reliantv1.InboxQuestion{Prompt: secret, Metadata: &metadata}}
	n := base(reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE, "n")
	n.Payload = &reliantv1.InboxItem_Notice{Notice: &reliantv1.InboxNotice{Title: secret, BodyMd: secret, Link: "https://" + secret + ".example/?q=" + secret}}
	f := base(reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING, "f")
	f.TriggerName = "Nightly report"
	f.Payload = &reliantv1.InboxItem_AutomationFailing{AutomationFailing: &reliantv1.InboxAutomationFailing{Detail: secret}}
	return []OpenItem{{Item: a, Blocks: true}, {Item: q, Blocks: true}, {Item: n}, {Item: f}}
}

func TestCompose_CarriesNoItemText(t *testing.T) {
	t.Parallel()
	all := withSecrets()
	for _, items := range [][]OpenItem{all, all[:1], all[1:2], all[2:3], all[3:]} {
		raw, err := json.Marshal(compose("m1", testApp, "acme", ReasonNow, items, false))
		require.NoError(t, err)
		assert.NotContains(t, string(raw), secret)
	}
	m := compose("m1", testApp, "acme", ReasonNow, all[:1], true)
	assert.Equal(t, "Approval needed: Title "+secret, m.Lines[0].Text, "a chat's title only when the person allows it")
}

func TestCompose_OneItem(t *testing.T) {
	t.Parallel()
	m := compose("m1", testApp, "acme", ReasonNow, []OpenItem{approval("1", since)}, false)
	want := Line{Text: "Approval needed: Website", Path: "/o/acme/c/chat-1", URL: testApp + "/o/acme/c/chat-1"}
	assert.Equal(t, Message{
		ID: "m1", Reason: ReasonNow, OrgID: "acme", Title: "An agent needs your approval",
		Lines: []Line{want}, Path: want.Path, URL: want.URL,
	}, m)

	m = compose("m1", testApp, "", ReasonNow, []OpenItem{approval("1", since)}, false)
	assert.Equal(t, "/c/chat-1", m.Path, "a deployment without orgs")

	unknown := approval("1", since)
	unknown.Item.Kind, unknown.Item.ProjectName = 9999, ""
	m = compose("m1", testApp, "acme", ReasonNow, []OpenItem{unknown}, false)
	assert.Equal(t, "Something needs you", m.Title)
	assert.Equal(t, "Something needs you in a chat", m.Lines[0].Text)
}

func TestCompose_GroupsAndCounts(t *testing.T) {
	t.Parallel()
	var items []OpenItem
	for i, project := range []string{"Website", "Website", "Website", "API", "Docs", "Mobile", "Ops", "Data", "Data"} {
		o := approval(string(rune('a'+i)), since.Add(time.Duration(i)*time.Minute))
		o.Item.ProjectName = project
		items = append(items, o)
	}
	m := compose("m1", testApp, "acme", ReasonNow, items, false)
	assert.Equal(t, "9 things need you", m.Title)
	require.Len(t, m.Lines, MaxLines)
	assert.Equal(t, Line{Text: "3 approvals needed: Website", Path: "/o/acme/inbox?projects=all", URL: testApp + "/o/acme/inbox?projects=all"}, m.Lines[0])
	assert.Equal(t, "Approval needed: API", m.Lines[1].Text)
	assert.Equal(t, 2, m.More, "the items of the lines left out, not the lines")
	assert.Equal(t, "/o/acme/inbox?projects=all", m.Path)

	assert.Equal(t, "Still waiting for you", compose("m", testApp, "acme", ReasonReminder, items[:1], false).Title)
	assert.Equal(t, "Daily summary: 9 things in your Inbox", compose("m", testApp, "acme", ReasonDigest, items, false).Title)
}

func TestCompose_CleansAndCutsNames(t *testing.T) {
	t.Parallel()
	o := approval("1", since)
	o.Item.ProjectName = "a\nb\t\u202ec\u200b\x07  d"
	assert.Equal(t, "Approval needed: a b c d", compose("m", testApp, "acme", ReasonNow, []OpenItem{o}, false).Lines[0].Text)

	o.Item.ProjectName = strings.Repeat("é", 500)
	text := compose("m", testApp, "acme", ReasonNow, []OpenItem{o}, false).Lines[0].Text
	assert.Equal(t, MaxLine, utf8.RuneCountInString(text))
	assert.True(t, strings.HasSuffix(text, "…"))
}

func TestCompose_Links(t *testing.T) {
	t.Parallel()
	inbox := "/o/acme/inbox?projects=all"
	for link, want := range map[string]string{
		"/gtm/calendar":              "/o/acme/gtm/calendar",
		"/workflows/runs/chat-1":     "/o/acme/workflows/runs/chat-1",
		"/gtm/calendar?q=text":       inbox,
		"https://elsewhere.example/": inbox,
		"//elsewhere.example/gtm":    inbox,
		"/gtm/../settings":           inbox,
		"/settings":                  inbox,
		"":                           inbox,
	} {
		o := OpenItem{Item: &reliantv1.InboxItem{
			Kind: reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE, ChatId: "chat-1",
			Payload: &reliantv1.InboxItem_Notice{Notice: &reliantv1.InboxNotice{Link: link}},
		}}
		assert.Equal(t, want, compose("m", testApp, "acme", ReasonNow, []OpenItem{o}, false).Path, link)
	}
	o := approval("1", since)
	o.Item.ChatId = "../settings"
	assert.Equal(t, inbox, compose("m", testApp, "acme", ReasonNow, []OpenItem{o}, false).Path, "a chat id that is not one path segment")
	assert.Equal(t, "/o/a%2Fb/c/chat-1", compose("m", testApp, "a/b", ReasonNow, []OpenItem{approval("1", since)}, false).Path)
}
