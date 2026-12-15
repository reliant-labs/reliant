// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// outbox is orgA's rows in status, oldest first.
func (f *fixture) outbox(t *testing.T, status CRMOutboxStatus) []CRMOutboxRow {
	t.Helper()
	res, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{Status: status, PageSize: MaxCRMOutboxPage})
	require.NoError(t, err)
	return res.Rows
}

func kinds(rows []CRMOutboxRow) []CRMOutboxKind {
	out := make([]CRMOutboxKind, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind)
	}
	return out
}

// enableCRM enables a connector of mapping as a person.
func (f *fixture) enableCRM(t *testing.T, mapping string) CRMConnector {
	t.Helper()
	c, err := f.svc.UpsertCrmConnector(ctx(), person, UpsertCrmConnectorInput{
		Name: "Test CRM", Kind: CRMConnectorMCP, ServerOrIntegration: "crm", CRMSystem: "testcrm",
		MappingJSON: mapping, InstructionsMD: "By hand.", Enabled: true,
	})
	require.NoError(t, err)
	return c
}

const testCRMMapping = `{
	"contact_upsert":{"tool":"mcp__crm__upsert","args":{"email":"{{contact.email}}","company":"{{account.domain?}}"}},
	"account_upsert":{"tool":"mcp__crm__upsert_company","args":{"domain":"{{account.domain}}"}},
	"activity_log":{"tool":"mcp__crm__note","args":{"parent":"{{contact.crm_id}}","title":"{{activity.title}}","body":"{{item.body?}}"}},
	"deal_stage":{"stage_map":{"MEETING":"Qualified"}}}`

// What GTM does writes the outbox: a contact and its account saved, an
// email sent to the contact (its activity, and the contact's move to SENT),
// a move to MEETING; nothing else.
func TestCRMOutbox_Writes(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	assert.Equal(t, []CRMOutboxKind{CRMAccountUpsert, CRMContactUpsert}, kinds(f.outbox(t, "")), "the batch save queued the account, then the contact")

	// An unchanged re-save queues nothing.
	f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	require.Len(t, f.outbox(t, ""), 2)

	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatColdOutreach, Title: "Hi", BodyMD: "Secret body", EmailSubject: "Hi Ann", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	require.Len(t, f.outbox(t, ""), 2, "a draft is not a CRM activity")
	approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
	require.NoError(t, err)

	rows := f.outbox(t, "")
	require.Equal(t, []CRMOutboxKind{CRMAccountUpsert, CRMContactUpsert, CRMStageChange, CRMEmailSent}, kinds(rows))
	var stage CRMPayload
	require.NoError(t, json.Unmarshal(rows[2].Payload, &stage))
	assert.Equal(t, CRMStagePayload{Status: "SENT", From: "DRAFTED"}, *stage.Stage, "the send moved the contact to SENT")
	sent := rows[3]
	assert.Equal(t, []string{p.ContactID, it.ID, c.ID}, []string{sent.ContactID, sent.ItemID, sent.CampaignID})
	var payload CRMPayload
	require.NoError(t, json.Unmarshal(sent.Payload, &payload))
	assert.Equal(t, "email_sent", payload.Event)
	assert.Equal(t, "Hi Ann", payload.Item.Subject)
	assert.Equal(t, []string{"ann@acme.example"}, payload.Item.To)
	assert.Empty(t, payload.Item.Body, "no body unless the org opted in")
	assert.NotContains(t, string(sent.Payload), "Secret body")

	// RESEARCHED is no CRM stage; MEETING is.
	cc := f.campaignContact(t, c.ID, p.ContactID)
	_, err = f.svc.SetCampaignContactStatus(ctx(), person, SetCampaignContactStatusInput{CampaignID: c.ID, ContactID: p.ContactID, ExpectedRevision: cc.Revision, Status: ProspectMeeting})
	require.NoError(t, err)
	rows = f.outbox(t, "")
	require.Len(t, rows, 5)
	require.NoError(t, json.Unmarshal(rows[4].Payload, &payload))
	assert.Equal(t, CRMStageChange, rows[4].Kind)
	assert.Equal(t, CRMStagePayload{Status: "MEETING", From: "SENT"}, *payload.Stage)

	t.Run("with bodies opted in, the email's body is in the payload", func(t *testing.T) {
		_, err := f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
		require.NoError(t, err)
		it2, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Again", BodyMD: "Opted-in body", EmailSubject: "Again", CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it2.ID, ExpectedRevision: it2.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.NoError(t, err)
		rows := f.outbox(t, "")
		assert.Contains(t, string(rows[len(rows)-1].Payload), "Opted-in body")
	})
	t.Run("a long opted-in body is cut, and the send's record still commits", func(t *testing.T) {
		long := strings.Repeat("é", 100_000) + strings.Repeat("x", 100_000) // 300k bytes
		it3, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Long", BodyMD: long, EmailSubject: "Long", CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it3.ID, ExpectedRevision: it3.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		sent, err := f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status, "recorded, not held")
		rows := f.outbox(t, "")
		last := rows[len(rows)-1]
		assert.Less(t, len(last.Payload), 262144, "within the outbox's CHECK")
		var lp CRMPayload
		require.NoError(t, json.Unmarshal(last.Payload, &lp))
		assert.LessOrEqual(t, len(lp.Item.Body), maxCRMBodyLen)
		assert.True(t, utf8.ValidString(lp.Item.Body), "cut at a rune boundary")
		assert.True(t, strings.HasPrefix(long, lp.Item.Body))
	})
	t.Run("the reply hook (N7) queues the reply's activity", func(t *testing.T) {
		row, err := f.store.GetItem(ctx(), orgA, it.ID)
		require.NoError(t, err)
		before := len(f.outbox(t, ""))
		require.NoError(t, f.svc.(*service).crmReplyRecorded(ctx(), agent, row, CRMReplyEvent{From: "Ann@Acme.example", Subject: "Re: Hi Ann"}))
		rows := f.outbox(t, "")
		require.Len(t, rows, before+1, "the contact is at MEETING: a reply moves them nowhere, so no stage row")
		last := rows[len(rows)-1]
		assert.Equal(t, CRMReply, last.Kind)
		require.NoError(t, json.Unmarshal(last.Payload, &payload))
		assert.Equal(t, "ann@acme.example", payload.Item.From)
		assert.Equal(t, "INBOUND", payload.Item.Direction)
		assert.Empty(t, payload.Item.Body, "never a reply's body, though the org opted in above")
	})
}

// An activity for a contact the CRM does not know yet waits for the
// contact's upsert; acknowledging the upsert records the CRM id, and the
// activity renders with it.
func TestCRMOutbox_RenderAckAndWait(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi", BodyMD: "Hello", EmailSubject: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
	require.NoError(t, err)

	res, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{})
	require.NoError(t, err)
	assert.Nil(t, res.Connector)
	for _, r := range res.Rows {
		assert.Nil(t, r.Rendered, "nothing renders without an enabled connector")
	}

	f.enableCRM(t, testCRMMapping)
	rows := f.outbox(t, "")
	require.Equal(t, []CRMOutboxKind{CRMAccountUpsert, CRMContactUpsert, CRMStageChange, CRMEmailSent}, kinds(rows))
	assert.Equal(t, `{"company":"acme.example","email":"ann@acme.example"}`, string(rows[1].Rendered.Call.Arguments))
	assert.Contains(t, rows[2].Rendered.SkipReason, "maps no CRM stage for SENT", "the test mapping maps MEETING only")
	assert.Equal(t, "contact.crm_id", rows[3].Rendered.WaitingOn)

	ack := func(a Actor, in AckCrmSyncInput) (AckCrmSyncResult, error) { return f.svc.AckCrmSync(ctx(), a, in) }
	res2, err := ack(agent, AckCrmSyncInput{ID: rows[1].ID, Status: CRMDone, CRMRef: "rec-ann"})
	require.NoError(t, err)
	assert.Equal(t, CRMDone, res2.Row.Status)
	assert.Equal(t, "testcrm", res2.Row.CRMSystem, "the enabled connector's")
	contact, err := f.store.GetContact(ctx(), orgA, p.ContactID)
	require.NoError(t, err)
	assert.Equal(t, []string{"testcrm", "rec-ann"}, []string{contact.CrmSystem, contact.CrmID}, "written back")
	assert.Equal(t, int32(1), contact.Revision, "no revision: the CRM's id is no edit")

	t.Run("an acknowledgement repeated changes nothing; another is refused", func(t *testing.T) {
		again, err := ack(agent, AckCrmSyncInput{ID: rows[1].ID, Status: CRMDone, CRMRef: "rec-ann"})
		require.NoError(t, err)
		assert.True(t, again.AlreadySettled)
		assert.Equal(t, int32(1), again.Row.Attempts)
		_, err = ack(agent, AckCrmSyncInput{ID: rows[1].ID, Status: CRMDone, CRMRef: "rec-other"})
		require.ErrorIs(t, err, ErrCRMAlreadySettled)
		_, err = ack(agent, AckCrmSyncInput{ID: rows[1].ID, Status: CRMSkipped})
		require.ErrorIs(t, err, ErrCRMAlreadySettled)
	})

	pending := f.outbox(t, CRMPending)
	require.Len(t, pending, 3)
	activity := pending[2]
	require.NotNil(t, activity.Rendered.Call)
	args := map[string]any{}
	require.NoError(t, json.Unmarshal(activity.Rendered.Call.Arguments, &args))
	assert.Equal(t, "rec-ann", args["parent"])
	assert.Equal(t, "Email sent: Hi", args["title"])
	_, hasBody := args["body"]
	assert.False(t, hasBody, "no body unless opted in")

	t.Run("a failure stays pending until the attempts run out", func(t *testing.T) {
		_, err := ack(agent, AckCrmSyncInput{ID: activity.ID, Status: CRMFailed})
		require.ErrorIs(t, err, ErrInvalidArgument, "say what failed")
		for i := 1; i <= MaxCRMAttempts; i++ {
			r, err := ack(agent, AckCrmSyncInput{ID: activity.ID, Status: CRMFailed, Error: "timeout"})
			require.NoError(t, err)
			want := CRMPending
			if i == MaxCRMAttempts {
				want = CRMFailed
			}
			assert.Equal(t, want, r.Row.Status, i)
		}
		_, err = f.svc.RetryCrmSync(ctx(), agent, RetryCrmSyncInput{ID: activity.ID})
		require.ErrorIs(t, err, ErrPersonOnly)
		row, err := f.svc.RetryCrmSync(ctx(), person, RetryCrmSyncInput{ID: activity.ID})
		require.NoError(t, err)
		assert.Equal(t, CRMPending, row.Status)
		assert.Zero(t, row.Attempts)
		_, err = f.svc.RetryCrmSync(ctx(), person, RetryCrmSyncInput{ID: rows[1].ID})
		require.ErrorIs(t, err, ErrCRMNotRetryable, "DONE is not retried")
	})
	t.Run("another org's rows are missing", func(t *testing.T) {
		b := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-b"}
		_, err := f.svc.AckCrmSync(ctx(), b, AckCrmSyncInput{ID: activity.ID, Status: CRMDone})
		require.ErrorIs(t, err, ErrNotFound)
		res, err := f.svc.ListCrmOutbox(ctx(), b, ListCrmOutboxInput{})
		require.NoError(t, err)
		assert.Empty(t, res.Rows)
	})
}

// Connectors and settings are a person's; the seeds are there, disabled.
func TestCRMConnectorsAndSettings(t *testing.T) {
	f := newFixture(t)
	list, err := f.svc.ListCrmConnectors(ctx(), agent)
	require.NoError(t, err)
	require.Len(t, list, 1)
	attio := list[0]
	assert.Equal(t, []any{"Attio", CRMConnectorSeed, false, "attio"}, []any{attio.Name, attio.Source, attio.Enabled, attio.CRMSystem})
	list, err = f.svc.ListCrmConnectors(ctx(), person)
	require.NoError(t, err)
	require.Len(t, list, 1, "seeded once")

	in := UpsertCrmConnectorInput{Name: "Mine", Kind: CRMConnectorMCP, ServerOrIntegration: "crm", CRMSystem: "mycrm", MappingJSON: testCRMMapping, Enabled: true}
	_, err = f.svc.UpsertCrmConnector(ctx(), agent, in)
	require.ErrorIs(t, err, ErrPersonOnly)
	bad := in
	bad.MappingJSON = `{"contact_upsert":{"tool":"t","args":{"x":"{{nope}}"}}}`
	_, err = f.svc.UpsertCrmConnector(ctx(), person, bad)
	require.ErrorIs(t, err, ErrInvalidArgument)
	mine, err := f.svc.UpsertCrmConnector(ctx(), person, in)
	require.NoError(t, err)
	assert.True(t, mine.Enabled)
	dup := in
	dup.Enabled = false
	_, err = f.svc.UpsertCrmConnector(ctx(), person, dup)
	require.ErrorIs(t, err, ErrCRMConnectorExists)

	// Enabling the seed (a person's edit) disables the other.
	edit := UpsertCrmConnectorInput{ID: attio.ID, ExpectedRevision: attio.Revision, Name: attio.Name, Kind: attio.Kind,
		ServerOrIntegration: attio.ServerOrIntegration, CRMSystem: attio.CRMSystem, MappingJSON: attio.MappingJSON, InstructionsMD: attio.InstructionsMD, Enabled: true}
	enabled, err := f.svc.UpsertCrmConnector(ctx(), person, edit)
	require.NoError(t, err)
	assert.Equal(t, CRMConnectorPerson, enabled.Source)
	_, err = f.svc.UpsertCrmConnector(ctx(), person, edit)
	require.ErrorIs(t, err, ErrRevisionConflict)
	list, err = f.svc.ListCrmConnectors(ctx(), person)
	require.NoError(t, err)
	on := 0
	for _, c := range list {
		if c.Enabled {
			on++
			assert.Equal(t, "Attio", c.Name)
		}
	}
	assert.Equal(t, 1, on)

	t.Run("test renders the samples, a person's call", func(t *testing.T) {
		_, err := f.svc.TestCrmConnector(ctx(), agent, TestCrmConnectorInput{MappingJSON: testCRMMapping})
		require.ErrorIs(t, err, ErrPersonOnly)
		res, err := f.svc.TestCrmConnector(ctx(), person, TestCrmConnectorInput{MappingJSON: `{"contact_upsert":{}}`})
		require.NoError(t, err)
		assert.Contains(t, res.MappingError, "contact_upsert")
		res, err = f.svc.TestCrmConnector(ctx(), person, TestCrmConnectorInput{MappingJSON: testCRMMapping, InstructionsMD: "By hand."})
		require.NoError(t, err)
		require.Len(t, res.Results, len(CRMOutboxKinds))
		for _, r := range res.Results {
			assert.Contains(t, string(r.Payload), "example.com", "made-up data")
			if r.Kind == CRMStageChange {
				assert.Equal(t, "By hand.", r.Rendered.InstructionsMD, "deal_stage maps a stage but no tool")
				assert.Equal(t, "Qualified", r.Rendered.CRMStage)
				continue
			}
			assert.NotNil(t, r.Rendered.Call, r.Kind)
		}
	})
	t.Run("settings: defaults, a person's edit at its revision", func(t *testing.T) {
		set, err := f.svc.GetGtmSettings(ctx(), agent)
		require.NoError(t, err)
		assert.Equal(t, Settings{OrgID: orgA, Links: DefaultLinkSettings()}, set)
		_, err = f.svc.UpdateGtmSettings(ctx(), agent, UpdateGtmSettingsInput{CRMIncludeBodies: true})
		require.ErrorIs(t, err, ErrPersonOnly)
		set, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
		require.NoError(t, err)
		assert.Equal(t, []any{true, int32(1)}, []any{set.CRMIncludeBodies, set.Revision})
		_, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{CRMIncludeBodies: false})
		require.ErrorIs(t, err, ErrRevisionConflict)
		set, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{ExpectedRevision: 1})
		require.NoError(t, err)
		assert.False(t, set.CRMIncludeBodies)
	})
}

// Rows waiting on a contact's CRM id never hide the upsert that gives it
// one: the sync's read passes over them. An upsert settled without an id
// settles them too, and retrying it puts them back.
func TestCRMOutbox_WaitingRowsNeverBlock(t *testing.T) {
	f := newFixture(t)
	f.enableCRM(t, testCRMMapping)
	svc := f.svc.(*service)
	contact := &store.GtmContact{ID: "contact-w", OrgID: orgA, Name: "Wai Ting", Email: "wai@acme.example", Source: string(SourceWeb),
		Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: t0, UpdatedAt: t0}
	require.NoError(t, f.store.CreateContact(ctx(), contact))
	// 60 activities queued before the contact's upsert: a page of 50,
	// oldest first, holds only rows that wait on it.
	const waiting = 60
	for i := range waiting {
		f.advance(time.Second)
		require.NoError(t, svc.crmEnqueue(ctx(), orgA, CRMEmailSent, CRMPayload{
			Contact: crmContact(contact), Item: &CRMItemPayload{ID: fmt.Sprintf("item-%02d", i), Subject: "Hi", At: f.now, Direction: "OUTBOUND"},
		}, crmLinks{contact: contact.ID}))
	}
	f.advance(time.Second)
	require.NoError(t, svc.crmContactChanged(ctx(), contact))

	plain, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{PageSize: 50})
	require.NoError(t, err)
	for _, r := range plain.Rows {
		require.Equal(t, "contact.crm_id", r.Rendered.WaitingOn, "the plain first page is all waiting rows")
	}
	ready := func(t *testing.T) ListCrmOutboxResult {
		t.Helper()
		res, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{PageSize: 50, ReadyOnly: true})
		require.NoError(t, err)
		return res
	}
	res := ready(t)
	require.Len(t, res.Rows, 1)
	upsert := res.Rows[0]
	assert.Equal(t, CRMContactUpsert, upsert.Kind, "the upsert is reached")
	assert.Equal(t, waiting, res.Waiting)
	assert.False(t, res.More)

	ack := func(in AckCrmSyncInput) (AckCrmSyncResult, error) { return f.svc.AckCrmSync(ctx(), agent, in) }
	_, err = ack(AckCrmSyncInput{ID: upsert.ID, Status: CRMDone})
	require.ErrorIs(t, err, ErrInvalidArgument, "an upsert is DONE with the record's id")

	t.Run("skipped without an id, its waiting rows are settled with it", func(t *testing.T) {
		_, err := ack(AckCrmSyncInput{ID: upsert.ID, Status: CRMSkipped, Error: "no such person"})
		require.NoError(t, err)
		res := ready(t)
		assert.Empty(t, res.Rows)
		assert.Zero(t, res.Waiting, "nothing waits forever")
		skipped := f.outbox(t, CRMSkipped)
		require.Len(t, skipped, waiting+1)
		assert.Equal(t, crmDependents[CRMContactUpsert].reason, skipped[0].LastError)
	})
	t.Run("retrying the upsert puts them back", func(t *testing.T) {
		_, err := f.svc.RetryCrmSync(ctx(), person, RetryCrmSyncInput{ID: upsert.ID})
		require.NoError(t, err)
		assert.Len(t, f.outbox(t, CRMPending), waiting+1)
		assert.Equal(t, waiting, ready(t).Waiting)
	})
	t.Run("failed out, the same", func(t *testing.T) {
		for range MaxCRMAttempts {
			_, err := ack(AckCrmSyncInput{ID: upsert.ID, Status: CRMFailed, Error: "timeout"})
			require.NoError(t, err)
		}
		assert.Empty(t, f.outbox(t, CRMPending))
		_, err := f.svc.RetryCrmSync(ctx(), person, RetryCrmSyncInput{ID: upsert.ID})
		require.NoError(t, err)
	})
	t.Run("done with an id, every waiting row is ready", func(t *testing.T) {
		_, err := ack(AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, CRMRef: "rec-wai"})
		require.NoError(t, err)
		res := ready(t)
		assert.Len(t, res.Rows, 50)
		assert.True(t, res.More)
		assert.Zero(t, res.Waiting)
		require.NotNil(t, res.Rows[0].Rendered.Call)
	})
}

// A reply the ingest records (N7's RecordReply) writes its activity, with
// the sender, subject and time and no body (the org opted in to bodies:
// they cover its outbound emails only), and the contact's REPLIED stage
// row; reading the thread again writes neither twice.
func TestCRMOutbox_RecordedReply(t *testing.T) {
	f := newReplyFixture(t)
	_, err := f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
	require.NoError(t, err)
	before := len(f.outbox(t, ""))

	got, err := f.record(agent, annMsg)
	require.NoError(t, err)
	require.True(t, got.Matched)
	rows := f.outbox(t, "")[before:]
	require.Equal(t, []CRMOutboxKind{CRMStageChange, CRMReply}, kinds(rows))
	var stage, reply CRMPayload
	require.NoError(t, json.Unmarshal(rows[0].Payload, &stage))
	assert.Equal(t, CRMStagePayload{Status: "REPLIED", From: "SENT"}, *stage.Stage)
	require.NoError(t, json.Unmarshal(rows[1].Payload, &reply))
	assert.Equal(t, []string{"ann@example.com", "Re: News", "INBOUND"}, []string{reply.Item.From, reply.Item.Subject, reply.Item.Direction})
	assert.Equal(t, t0.Add(time.Hour), reply.Item.At.UTC())
	assert.Empty(t, reply.Item.Body)
	assert.NotContains(t, string(rows[1].Payload), "tell me more", "no body field, whatever the opt-in")
	assert.NotContains(t, string(rows[1].Payload), `"body"`)

	_, err = f.record(agent, annMsg)
	require.NoError(t, err)
	assert.Len(t, f.outbox(t, ""), before+2, "a reply is mirrored once")
}

// An edit that changes nothing the CRM has (notes, research) queues no
// upsert; one that changes a synced field queues one.
func TestCRMOutbox_UpsertOnlyOnSyncedChange(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	before := len(f.outbox(t, ""))
	edit := func(t *testing.T, change func(*UpsertContactInput)) {
		t.Helper()
		row, err := f.store.GetContact(ctx(), orgA, p.ContactID)
		require.NoError(t, err)
		in := UpsertContactInput{ID: row.ID, ExpectedRevision: row.Revision, AccountID: deref(row.AccountID), Name: row.Name, Title: row.Title,
			Email: row.Email, LinkedInURL: row.LinkedinURL, Segment: row.Segment, NotesMD: row.NotesMd, ResearchMD: row.ResearchMd,
			SourceRef: row.SourceRef, SourceURL: row.SourceURL}
		change(&in)
		_, err = f.svc.UpsertContact(ctx(), person, in)
		require.NoError(t, err)
	}
	edit(t, func(in *UpsertContactInput) { in.NotesMD, in.ResearchMD = "Met at a meetup.", "Runs platform." })
	assert.Len(t, f.outbox(t, ""), before, "notes and research are not the CRM's")
	edit(t, func(in *UpsertContactInput) { in.Title = "CTO" })
	rows := f.outbox(t, "")
	require.Len(t, rows, before+1)
	assert.Equal(t, CRMContactUpsert, rows[before].Kind)

	acct, err := f.store.GetAccount(ctx(), orgA, *f.mustContact(t, p.ContactID).AccountID)
	require.NoError(t, err)
	a, err := f.svc.UpsertAccount(ctx(), person, UpsertAccountInput{ID: acct.ID, ExpectedRevision: acct.Revision, Name: acct.Name, Domain: acct.Domain, Website: acct.Website, NotesMD: "Big."})
	require.NoError(t, err)
	assert.Len(t, f.outbox(t, ""), before+1, "an account's notes are not the CRM's")
	_, err = f.svc.UpsertAccount(ctx(), person, UpsertAccountInput{ID: acct.ID, ExpectedRevision: a.Account.Revision, Name: "Acme Inc", Domain: acct.Domain, Website: acct.Website, NotesMD: "Big."})
	require.NoError(t, err)
	assert.Len(t, f.outbox(t, ""), before+2)
}

func (f *fixture) mustContact(t *testing.T, id string) *store.GtmContact {
	t.Helper()
	c, err := f.store.GetContact(ctx(), orgA, id)
	require.NoError(t, err)
	return c
}

// Opting in puts an outbound body in the payload; opting out again stops it.
func TestCRMOutbox_BodiesOptInThenOut(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	send := func(t *testing.T, body string) CRMPayload {
		t.Helper()
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: body, BodyMD: body, EmailSubject: body, CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.NoError(t, err)
		rows := f.outbox(t, "")
		var out CRMPayload
		require.NoError(t, json.Unmarshal(rows[len(rows)-1].Payload, &out))
		return out
	}
	set, err := f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
	require.NoError(t, err)
	assert.Equal(t, "First body", send(t, "First body").Item.Body)
	_, err = f.svc.UpdateGtmSettings(ctx(), person, UpdateGtmSettingsInput{ExpectedRevision: set.Revision, CRMIncludeBodies: false})
	require.NoError(t, err)
	assert.Empty(t, send(t, "Second body").Item.Body, "opted out: no body again")
}

// A connector calls only its CRM: an MCP connector its own server's tools,
// and none of them one of Reliant's.
func TestCRMConnector_ToolsAreTheCRMs(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		kind    CRMConnectorKind
		mapping string
	}{
		"another server's tool": {CRMConnectorMCP, `{"contact_upsert":{"tool":"mcp__other__upsert"}}`},
		"a bare prefix":         {CRMConnectorMCP, `{"contact_upsert":{"tool":"mcp__crm__"}}`},
		"a GTM tool":            {CRMConnectorIntegration, `{"activity_log":{"tool":"send_gtm_email","args":{"item_id":"{{item.id}}"}}}`},
		"a GTM tool to read":    {CRMConnectorIntegration, `{"deal_stage":{"read":{"tool":"ack_gtm_crm_sync"}}}`},
		"a Reliant tool":        {CRMConnectorIntegration, `{"deal_stage":{"tool":"shell"}}`},
	} {
		_, err := f.svc.UpsertCrmConnector(ctx(), person, UpsertCrmConnectorInput{Name: "X", Kind: tc.kind, ServerOrIntegration: "crm", CRMSystem: "x", MappingJSON: tc.mapping})
		require.ErrorIs(t, err, ErrInvalidArgument, name)
	}
	_, err := f.svc.UpsertCrmConnector(ctx(), person, UpsertCrmConnectorInput{Name: "X", Kind: CRMConnectorMCP, ServerOrIntegration: "crm", CRMSystem: "x", MappingJSON: testCRMMapping})
	require.NoError(t, err)
}

// An acknowledgement never overwrites a CRM id the contact holds already:
// it is kept, and the result says so.
func TestCRMOutbox_AckKeepsAnExistingCRMID(t *testing.T) {
	f := newFixture(t)
	f.enableCRM(t, testCRMMapping)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	require.NoError(t, f.store.SetContactCRMID(ctx(), orgA, p.ContactID, "testcrm", "rec-first"))
	var upsert CRMOutboxRow
	for _, r := range f.outbox(t, CRMPending) {
		if r.Kind == CRMContactUpsert {
			upsert = r
		}
	}
	require.NotEmpty(t, upsert.ID)
	res, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, CRMRef: "rec-second"})
	require.NoError(t, err)
	assert.Equal(t, CRMDone, res.Row.Status)
	assert.Contains(t, res.Note, `"rec-first"`)
	assert.Equal(t, "rec-first", f.mustContact(t, p.ContactID).CrmID, "kept")
}

// A reply is mirrored once per org: refreshing another item of the same
// thread (a follow-up) after the reply was stored on the first queues
// nothing again.
func TestCRMOutbox_ReplyOnceAcrossItemsOfAThread(t *testing.T) {
	f := newReplyFixture(t)
	_, err := f.record(agent, annMsg)
	require.NoError(t, err)
	before := len(f.outbox(t, ""))

	follow, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Following up", BodyMD: "Again",
		EmailTo: []string{"ann@example.com"}, EmailSubject: "Re: News", CampaignID: f.campaign, ContactID: f.contact})
	require.NoError(t, err)
	follow, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: follow.ID, ExpectedRevision: follow.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: "18c2f4a1b9e3d7f9", ThreadID: replyThread}, nil
	}
	in := f.send(follow)
	in.Run.ConnectionID = "conn-1"
	follow, err = f.svc.SendItemEmail(ctx(), agent, in)
	require.NoError(t, err)
	afterSend := len(f.outbox(t, ""))
	require.Greater(t, afterSend, before, "the follow-up's own send is an activity")

	for range 3 {
		got, err := f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: follow.ID, Refresh: true})
		require.NoError(t, err)
		require.True(t, got.Refreshed)
	}
	assert.Len(t, f.outbox(t, ""), afterSend, "Ann's reply, held on the first item, is no news to the second")
}

// Reading an old reply again never moves a contact a person moved on, and
// queues nothing: NOT_A_FIT stays NOT_A_FIT (no REPLIED stage row, so no
// new deal in the CRM).
func TestCRMOutbox_OldReplyMovesNothing(t *testing.T) {
	f := newReplyFixture(t)
	_, err := f.record(agent, annMsg)
	require.NoError(t, err)
	require.Equal(t, ProspectReplied, f.campaignContact(t, f.campaign, f.contact).Status)
	cc := f.campaignContact(t, f.campaign, f.contact)
	_, err = f.svc.SetCampaignContactStatus(ctx(), person, SetCampaignContactStatusInput{
		CampaignID: f.campaign, ContactID: f.contact, ExpectedRevision: cc.Revision, Status: ProspectNotAFit, Reason: "Wrong team"})
	require.NoError(t, err)
	before := len(f.outbox(t, ""))

	_, err = f.record(agent, annMsg)
	require.NoError(t, err)
	_, err = f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: f.item.ID, Refresh: true})
	require.NoError(t, err)
	assert.Equal(t, ProspectNotAFit, f.campaignContact(t, f.campaign, f.contact).Status, "an old reply is no news")
	assert.Len(t, f.outbox(t, ""), before, "and queues no row")
}
