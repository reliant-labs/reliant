// Copyright (c) 2025 Reliant Labs
package linear

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/provenance"
)

// The fixtures' ids (testdata/README.md: constructed, not recorded).
const (
	org       = "11111111-1111-4111-8111-111111111111"
	eng       = "22222222-2222-4222-8222-222222222222"
	issueID   = "99999999-9999-4999-8999-999999999999"
	author    = "44444444-4444-4444-8444-444444444444"
	assignee  = "55555555-5555-4555-8555-555555555555"
	labReady  = "66666666-6666-4666-8666-666666666661"
	labBug    = "66666666-6666-4666-8666-666666666662"
	labUI     = "66666666-6666-4666-8666-666666666663"
	stateTodo = "77777777-7777-4777-8777-777777777771"
	stateProg = "77777777-7777-4777-8777-777777777772"
	project   = "88888888-8888-4888-8888-888888888888"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	require.NoError(t, err)
	return b
}

func parse(t *testing.T, name string) *Parsed {
	t.Helper()
	p, err := Parse(fixture(t, name))
	require.NoError(t, err, name)
	for _, ev := range p.Events {
		assert.Equal(t, org, ev.AccountKey, "%s: every event is keyed by its workspace", name)
		assert.Equal(t, eng, ev.ResourceKey, "%s: and by its team", name)
		assert.True(t, strings.HasPrefix(ev.DeliveryID, strings.SplitN(p.Events[0].DeliveryID, ":", 2)[0]+":"+ev.Type), name)
		require.NotNil(t, ev.Sender, name)
		assert.Equal(t, core.TriggerSenderKindLinear, ev.Sender.Kind)
	}
	return p
}

func types(p *Parsed) []string {
	var out []string
	for _, ev := range p.Events {
		out = append(out, ev.Type)
	}
	return out
}

func issueOf(ev Event) map[string]any { return ev.Data["issue"].(map[string]any) }

func TestIssueCreated(t *testing.T) {
	p := parse(t, "Issue.create")
	require.Equal(t, []string{"issue.created", "issue.labeled", "issue.labeled"}, types(p),
		"created, and labeled once per label it was created with")
	created := p.Events[0]
	assert.Equal(t, map[string]string{
		"team": "ENG", "team_id": eng, "project": "Website", "project_id": project, "state": "Todo", "state_type": "unstarted",
		"priority": "high", "assignee_id": assignee,
	}, created.Attributes)
	assert.Equal(t, map[string]any{
		"id": issueID, "identifier": "ENG-42", "title": "Checkout page times out", "description": "Steps:\n1. Open checkout\n2. Wait",
		"url": "https://linear.app/example/issue/ENG-42/checkout-page-times-out", "priority": "high",
		"team":     map[string]any{"id": eng, "key": "ENG", "name": "Engineering"},
		"state":    map[string]any{"id": stateTodo, "name": "Todo", "type": "unstarted"},
		"project":  map[string]any{"id": project, "name": "Website"},
		"assignee": map[string]any{"id": assignee, "name": "Test Assignee"},
		"labels":   []any{"agent:ready", "bug"},
	}, issueOf(created))
	assert.NotContains(t, mustJSON(t, created.Data), "example.com", "no email is recorded")
	assert.Equal(t, &core.TriggerSender{Kind: core.TriggerSenderKindLinear, ID: author, DisplayName: "Test Author", Verified: true}, created.Sender)
	assert.Equal(t, time.Date(2025, 12, 23, 7, 59, 59, 500e6, time.UTC), created.OccurredAt)
	assert.Equal(t, "agent:ready", p.Events[1].Attributes["label"])
	assert.Equal(t, map[string]any{"id": labReady, "name": "agent:ready"}, p.Events[1].Data["label"])
	assert.True(t, strings.HasSuffix(p.Events[1].DeliveryID, ":issue.labeled:"+labReady))
	assert.True(t, strings.HasSuffix(p.Events[2].DeliveryID, ":issue.labeled:"+labBug))
}

// Two labels added in one update are two events; a label removed is none.
func TestIssueLabels(t *testing.T) {
	p := parse(t, "Issue.update.labels_added")
	require.Equal(t, []string{"issue.labeled", "issue.labeled"}, types(p))
	assert.Equal(t, "agent:ready", p.Events[0].Attributes["label"])
	assert.Equal(t, "ui", p.Events[1].Attributes["label"])
	assert.NotEqual(t, p.Events[0].DeliveryID, p.Events[1].DeliveryID)
	assert.Equal(t, []any{"agent:ready", "bug", "ui"}, issueOf(p.Events[0])["labels"])

	assert.Empty(t, parse(t, "Issue.update.label_removed").Events)
}

func TestIssueStateChanged(t *testing.T) {
	p := parse(t, "Issue.update.state")
	require.Equal(t, []string{"issue.state_changed"}, types(p))
	assert.Equal(t, stateTodo, p.Events[0].Data["previous_state_id"])
	assert.Equal(t, "In Progress", p.Events[0].Attributes["state"])
	assert.Equal(t, "started", p.Events[0].Attributes["state_type"])

	// updatedFrom names the key with null: the change still counts.
	p = parse(t, "Issue.update.state_from_null")
	require.Equal(t, []string{"issue.state_changed"}, types(p))
	assert.Equal(t, "", p.Events[0].Data["previous_state_id"])
}

func TestIssueAssigned(t *testing.T) {
	p := parse(t, "Issue.update.assigned")
	require.Equal(t, []string{"issue.assigned"}, types(p))
	assert.Equal(t, "", p.Events[0].Data["previous_assignee_id"])
	assert.Equal(t, assignee, p.Events[0].Attributes["assignee_id"])

	assert.Empty(t, parse(t, "Issue.update.unassigned").Events, "clearing the assignee does not fire issue.assigned")
}

func TestIssueUpdated(t *testing.T) {
	p := parse(t, "Issue.update.fields")
	require.Equal(t, []string{"issue.updated"}, types(p))
	assert.Equal(t, []any{"title", "priority", "due_date", "project"}, p.Events[0].Data["changed"])
	assert.Equal(t, "urgent", p.Events[0].Attributes["priority"])
	assert.Equal(t, "", p.Events[0].Attributes["project_id"], "the project was removed")
	_, hasProject := issueOf(p.Events[0])["project"]
	assert.False(t, hasProject)
	assert.False(t, p.Events[0].Sender.Verified, "an integration actor is not a verified person")
	assert.Equal(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", p.Events[0].Sender.ID)
}

func TestCommentCreated(t *testing.T) {
	p := parse(t, "Comment.create")
	require.Equal(t, []string{"comment.created"}, types(p))
	ev := p.Events[0]
	assert.Equal(t, map[string]string{"team": "ENG", "team_id": eng, "is_reply": "false"}, ev.Attributes)
	assert.Equal(t, map[string]any{
		"comment": map[string]any{"id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1", "body": "Can you look at the retry logic here?",
			"url": "https://linear.app/example/issue/ENG-42/checkout-page-times-out#comment-bbbbbbbb"},
		"issue": map[string]any{"id": issueID, "identifier": "ENG-42", "title": "Checkout page times out",
			"url": "https://linear.app/example/issue/ENG-42/checkout-page-times-out"},
	}, ev.Data)

	p = parse(t, "Comment.create.reply")
	require.Len(t, p.Events, 1)
	assert.Equal(t, "true", p.Events[0].Attributes["is_reply"])
	assert.Equal(t, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1", p.Events[0].Data["comment"].(map[string]any)["parent_id"])
}

// A comment on a document has no issue, so no team: it is dropped, never
// routed to the whole workspace.
func TestCommentOnADocumentIsDropped(t *testing.T) {
	p := parse(t, "Comment.create.document")
	assert.Empty(t, p.Events)
	assert.Equal(t, 1, p.Dropped)
}

// Anything whose team the signed payload does not name, or names twice, is
// dropped: the team is never guessed.
func TestAnEventWithoutItsTeamIsDropped(t *testing.T) {
	mutate := func(name string, edit func(data map[string]any)) *Parsed {
		var doc map[string]any
		require.NoError(t, json.Unmarshal(fixture(t, name), &doc))
		edit(doc["data"].(map[string]any))
		p, err := Parse(mustJSON(t, doc))
		require.NoError(t, err)
		return p
	}
	for name, p := range map[string]*Parsed{
		"issue without teamId or team": mutate("Issue.create", func(d map[string]any) { delete(d, "teamId"); delete(d, "team") }),
		"issue whose team disagrees": mutate("Issue.create", func(d map[string]any) {
			d["team"].(map[string]any)["id"] = "33333333-3333-4333-8333-333333333333"
		}),
		"comment whose issue has no team": mutate("Comment.create", func(d map[string]any) {
			is := d["issue"].(map[string]any)
			delete(is, "teamId")
			delete(is, "team")
		}),
		"comment without its issue": mutate("Comment.create", func(d map[string]any) { d["issue"] = nil }),
		"comment naming another issue": mutate("Comment.create", func(d map[string]any) {
			d["issueId"] = "99999999-9999-4999-8999-000000000000"
		}),
	} {
		assert.Empty(t, p.Events, name)
		assert.Equal(t, 1, p.Dropped, name)
	}
	// The team object alone, without teamId, still names it.
	p := mutate("Issue.create", func(d map[string]any) { delete(d, "teamId") })
	require.NotEmpty(t, p.Events)
	assert.Equal(t, eng, p.Events[0].ResourceKey)
}

func TestOAuthAppRevokedRevokesOnlyThatWorkspace(t *testing.T) {
	p, err := Parse(fixture(t, "OAuthApp.revoked"))
	require.NoError(t, err)
	assert.Empty(t, p.Events)
	assert.Equal(t, []core.IntegrationAccessRevocation{{AccountKey: org}}, p.Revocations)
}

func TestUnknownTypesAndActionsCarryNothing(t *testing.T) {
	for _, name := range []string{"Project.create", "Issue.remove"} {
		p, err := Parse(fixture(t, name))
		require.NoError(t, err, name)
		assert.Empty(t, p.Events, name)
		assert.Empty(t, p.Revocations, name)
		assert.Zero(t, p.Dropped, name)
	}
	_, err := Parse([]byte(`{"type":"Issue","action":"create","data":{}}`))
	assert.Error(t, err, "a delivery with no organizationId is refused")
}

// The dedupe key ignores webhookTimestamp — a retry of one change, or a
// replay of it, keeps it — and changes with anything else in the body.
func TestDeliveryIDIsTheContentWithoutItsTimestamp(t *testing.T) {
	body := fixture(t, "Comment.create")
	first := parse(t, "Comment.create").Events[0].DeliveryID

	var doc map[string]any
	require.NoError(t, json.Unmarshal(body, &doc))
	doc["webhookTimestamp"] = 1766480400000
	later, err := Parse(mustJSON(t, doc))
	require.NoError(t, err)
	assert.Equal(t, first, later.Events[0].DeliveryID, "a retry sent later is the same event")

	doc["data"].(map[string]any)["body"] = "something else"
	other, err := Parse(mustJSON(t, doc))
	require.NoError(t, err)
	assert.NotEqual(t, first, other.Events[0].DeliveryID)
}

func TestTimestampIsTheSignedBodyField(t *testing.T) {
	ts, err := Timestamp(fixture(t, "Issue.create"))
	require.NoError(t, err)
	assert.Equal(t, time.Date(2025, 12, 23, 8, 0, 0, 0, time.UTC), ts)
	for _, body := range []string{`{}`, `{"webhookTimestamp":null}`, `{"webhookTimestamp":0}`, `{"webhookTimestamp":"1766476800000"}`, `not json`} {
		_, err := Timestamp([]byte(body))
		assert.Error(t, err, body)
	}
}

// Long text is cut, labels are capped, and one event's data never encodes
// past MaxData, however its text escapes.
func TestCaps(t *testing.T) {
	var doc map[string]any
	require.NoError(t, json.Unmarshal(fixture(t, "Issue.create"), &doc))
	data := doc["data"].(map[string]any)
	data["title"] = strings.Repeat("<", 40<<10)
	data["description"] = strings.Repeat("é<", 40<<10)
	var ids []any
	var labels []any
	for i := range 80 {
		id := "label-" + string(rune('a'+i%26)) + strings.Repeat("x", i)
		ids = append(ids, id)
		labels = append(labels, map[string]any{"id": id, "name": strings.Repeat(">", 1000), "color": "#000000"})
	}
	data["labelIds"], data["labels"] = ids, labels
	p, err := Parse(mustJSON(t, doc))
	require.NoError(t, err)
	assert.Len(t, types(p), 1+MaxLabels, "created plus at most 50 labeled")
	for _, ev := range p.Events {
		b := mustJSON(t, ev.Data)
		assert.LessOrEqual(t, len(b), MaxData, ev.Type)
		is := issueOf(ev)
		assert.LessOrEqual(t, len(is["title"].(string)), MaxText)
		assert.LessOrEqual(t, len(is["description"].(string)), MaxText)
		assert.LessOrEqual(t, len(is["labels"].([]any)), MaxLabels)
		assert.True(t, json.Valid(b))
	}
	assert.LessOrEqual(t, len(p.Events[1].Attributes["label"]), MaxName)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// Every event carries the echo the loop guard matches on: the issue by both
// its names, and only the one value its event reports.
func TestEchoes(t *testing.T) {
	scope, alt := "linear:issue:"+issueID, "linear:issue:ENG-42"
	echoOf := func(name, typ string) []*provenance.Echo {
		var out []*provenance.Echo
		for _, ev := range parse(t, name).Events {
			if ev.Type == typ {
				require.NotNil(t, ev.Echo)
				assert.Equal(t, typ, ev.Echo.EventType)
				assert.Equal(t, scope, ev.Echo.Scope)
				assert.Equal(t, alt, ev.Echo.AltScope)
				out = append(out, ev.Echo)
			}
		}
		require.NotEmpty(t, out, typ)
		return out
	}
	labels := echoOf("Issue.update.labels_added", "issue.labeled")
	assert.Equal(t, []string{labReady, labUI}, []string{labels[0].Label, labels[1].Label})
	assert.Empty(t, labels[0].State)
	state := echoOf("Issue.update.state", "issue.state_changed")[0]
	assert.Equal(t, stateProg, state.State)
	assert.Empty(t, state.Label)
	assert.Equal(t, []string{assignee}, echoOf("Issue.update.assigned", "issue.assigned")[0].Assignees)
	assert.Empty(t, echoOf("Issue.update.fields", "issue.updated")[0].State)
	assert.Equal(t, issueID, echoOf("Issue.create", "issue.created")[0].ObjectID,
		"a creation names the issue, which the write that made it chose the id of")
	assert.Empty(t, state.ObjectID, "a later change to an issue is never an id match")

	c := echoOf("Comment.create", "comment.created")[0]
	assert.Equal(t, provenance.KindComment, c.ObjectKind)
	assert.Equal(t, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1", c.ObjectID)
	assert.Equal(t, provenance.BodyDigest("Can you look at the retry logic here?"), c.BodySHA256)

	// The digest is of the raw body, not of what Data keeps.
	var doc map[string]any
	require.NoError(t, json.Unmarshal(fixture(t, "Comment.create"), &doc))
	long := strings.Repeat("x", MaxText+100)
	doc["data"].(map[string]any)["body"] = long
	p, err := Parse(mustJSON(t, doc))
	require.NoError(t, err)
	assert.Equal(t, provenance.BodyDigest(long), p.Events[0].Echo.BodySHA256)
	assert.Less(t, len(p.Events[0].Data["comment"].(map[string]any)["body"].(string)), len(long))
}
