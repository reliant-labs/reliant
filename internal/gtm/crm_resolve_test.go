// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// attioDeals is Attio's answer to querying a person's deals, newest first:
// each [id, stage title].
func attioDeals(deals ...[2]string) json.RawMessage {
	data := []any{}
	for _, d := range deals {
		data = append(data, map[string]any{"id": map[string]any{"record_id": d[0]},
			"values": map[string]any{"stage": []any{map[string]any{"status": map[string]any{"title": d[1]}}}}})
	}
	b, _ := json.Marshal(map[string]any{"data": data})
	return b
}

// newDealFixture is the Attio HTTP connector enabled and set up (owner
// wm-owner), and a contact the CRM knows (rec-ann) at a company.
func newDealFixture(t *testing.T) (*fixture, *store.GtmContact) {
	t.Helper()
	f := newFixture(t)
	f.enableAttio(t)
	members := attioMembers([3]string{"wm-owner", "owner@example.com", "admin"})
	statuses := attioStatuses(map[string]any{"id": "a", "title": "Contacted"}, map[string]any{"id": "b", "title": "Replied"},
		map[string]any{"id": "c", "title": "Meeting booked"}, map[string]any{"id": "d", "title": "Lost: not a fit"})
	rec, err := f.svc.PlanCrmSetup(ctx(), agent, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Statuses: statuses, Members: members})
	require.NoError(t, err)
	require.True(t, rec.Recorded)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
	require.NoError(t, f.store.SetContactCRMID(ctx(), orgA, p.ContactID, "attio", "rec-ann"))
	contact, err := f.store.GetContact(ctx(), orgA, p.ContactID)
	require.NoError(t, err)
	return f, contact
}

// stageRow queues a deal stage row for contact, from from to to.
func (f *fixture) stageRow(t *testing.T, contact *store.GtmContact, to, from string) CRMOutboxRow {
	t.Helper()
	f.advance(1)
	svc := f.svc.(*service)
	require.NoError(t, svc.crmEnqueue(ctx(), orgA, CRMStageChange, CRMPayload{Contact: crmContact(contact), Stage: &CRMStagePayload{Status: to, From: from}}, crmLinks{contact: contact.ID}))
	rows := f.outbox(t, CRMPending)
	return rows[len(rows)-1]
}

// GTM decides a deal stage from the CRM's answer to its read, and never
// overwrites a stage a person set.
func TestResolveCrmStage(t *testing.T) {
	f, ann := newDealFixture(t)
	resolve := func(t *testing.T, id string, resp json.RawMessage) CRMStageResolution {
		t.Helper()
		r, err := f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: id, Response: resp})
		require.NoError(t, err)
		return r
	}

	meeting := f.stageRow(t, ann, "MEETING", "REPLIED")
	require.NotNil(t, meeting.Rendered.ReadCall, "%+v", meeting.Rendered)
	assert.Equal(t, "/objects/deals/records/query", meeting.Rendered.ReadCall.Path)
	assert.Contains(t, string(meeting.Rendered.ReadCall.Body), `"target_record_id":"rec-ann"`)

	t.Run("no open deal: create one, owned by the setup's owner", func(t *testing.T) {
		r := resolve(t, meeting.ID, attioDeals([2]string{"deal-old", "Won 🎉"}))
		require.NotNil(t, r.Call)
		assert.False(t, r.Settled)
		assert.Equal(t, []string{"POST", "/objects/deals/records"}, []string{r.Call.Method, r.Call.Path})
		var body map[string]any
		require.NoError(t, json.Unmarshal(r.Call.Body, &body))
		values := body["data"].(map[string]any)["values"].(map[string]any)
		assert.Equal(t, "Meeting booked", values["stage"])
		assert.Equal(t, "acme.example", values["name"], "named after the company's domain, its name being unset")
		assert.Equal(t, []any{map[string]any{"referenced_actor_type": "workspace-member", "referenced_actor_id": "wm-owner"}}, values["owner"])
		assert.Equal(t, []any{"ann@acme.example"}, values["associated_people"])
		assert.Equal(t, []any{"acme.example"}, values["associated_company"])
	})
	t.Run("the open deal at the stage GTM set last: update it", func(t *testing.T) {
		r := resolve(t, meeting.ID, attioDeals([2]string{"deal-1", "Replied"}, [2]string{"deal-0", "Lead"}))
		require.NotNil(t, r.Call)
		assert.Equal(t, []string{"PATCH", "/objects/deals/records/deal-1"}, []string{r.Call.Method, r.Call.Path})
		assert.JSONEq(t, `{"data":{"values":{"stage":"Meeting booked"}}}`, string(r.Call.Body))
		ack, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: meeting.ID, Status: CRMDone, Response: json.RawMessage(`{"data":{"id":{"record_id":"deal-1"}}}`)})
		require.NoError(t, err)
		assert.Equal(t, []any{CRMDone, "deal-1"}, []any{ack.Row.Status, ack.Row.CRMRef}, "the id read at the update's id_path")
	})
	t.Run("a stage a person set is left alone", func(t *testing.T) {
		row := f.stageRow(t, ann, "MEETING", "REPLIED")
		r := resolve(t, row.ID, attioDeals([2]string{"deal-1", "Lead"}))
		assert.Nil(t, r.Call)
		assert.True(t, r.Settled)
		assert.Equal(t, CRMSkipped, r.Row.Status)
		assert.Contains(t, r.Reason, `a person set the deal's stage to "Lead"`)
	})
	t.Run("the deal at the stage already: done, nothing written", func(t *testing.T) {
		row := f.stageRow(t, ann, "MEETING", "REPLIED")
		r := resolve(t, row.ID, attioDeals([2]string{"deal-1", "meeting booked"}))
		assert.Nil(t, r.Call)
		assert.Equal(t, []any{CRMDone, "deal-1"}, []any{r.Row.Status, r.Row.CRMRef})
	})
	t.Run("from no stage GTM set, an open deal is a person's", func(t *testing.T) {
		row := f.stageRow(t, ann, "SENT", "DRAFTED")
		r := resolve(t, row.ID, attioDeals([2]string{"deal-1", "In Progress"}))
		assert.Equal(t, CRMSkipped, r.Row.Status)
	})
	t.Run("nothing to close: no deal is created to lose it", func(t *testing.T) {
		row := f.stageRow(t, ann, "NOT_A_FIT", "MEETING")
		r := resolve(t, row.ID, attioDeals([2]string{"deal-old", "Lost"}))
		assert.Nil(t, r.Call)
		assert.Equal(t, CRMSkipped, r.Row.Status)
		assert.Contains(t, r.Reason, "no open deal")
	})
	t.Run("a failed read is a failed attempt", func(t *testing.T) {
		row := f.stageRow(t, ann, "MEETING", "REPLIED")
		r, err := f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: row.ID, Error: "429 rate limited"})
		require.NoError(t, err)
		assert.Equal(t, []any{CRMPending, int32(1)}, []any{r.Row.Status, r.Row.Attempts})
		assert.Contains(t, r.Row.LastError, "429")
	})
	t.Run("refusals", func(t *testing.T) {
		row := f.stageRow(t, ann, "MEETING", "REPLIED")
		_, err := f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: row.ID, Response: json.RawMessage(`{"nope":[]}`)})
		require.ErrorIs(t, err, ErrInvalidArgument, "no list at list_path")
		_, err = f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: row.ID})
		require.ErrorIs(t, err, ErrInvalidArgument, "a response is required")
		for _, r := range f.outbox(t, CRMPending) {
			if r.Kind == CRMContactUpsert || r.Kind == CRMAccountUpsert {
				_, err = f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: r.ID, Response: attioDeals()})
				require.ErrorIs(t, err, ErrCRMNotHTTPStage, "only a deal stage row")
				break
			}
		}
		b := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-b"}
		_, err = f.svc.ResolveCrmStage(ctx(), b, ResolveCrmStageInput{ID: row.ID, Response: attioDeals()})
		require.ErrorIs(t, err, ErrNotFound)
	})
}

// An upsert acknowledged with the CRM's answer records the id it holds at
// the verb's id_path; an answer with none there is no DONE for an upsert.
func TestAckCrmSync_ResponseGivesTheRef(t *testing.T) {
	f, ann := newDealFixture(t)
	var upsert CRMOutboxRow
	for _, r := range f.outbox(t, CRMPending) {
		if r.Kind == CRMAccountUpsert {
			upsert = r
		}
	}
	require.NotEmpty(t, upsert.ID)
	require.NotNil(t, upsert.Rendered.Call)
	assert.Equal(t, "data.id.record_id", upsert.Rendered.Call.IDPath)
	_, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, Response: json.RawMessage(`{"data":{}}`)})
	require.ErrorIs(t, err, ErrInvalidArgument, "no id in the answer")
	res, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, Response: json.RawMessage(`{"data":{"id":{"record_id":"rec-acme"}}}`)})
	require.NoError(t, err)
	assert.Equal(t, "rec-acme", res.Row.CRMRef)
	acct, err := f.store.GetAccount(ctx(), orgA, *ann.AccountID)
	require.NoError(t, err)
	assert.Equal(t, "rec-acme", acct.CrmID, "written back")
}

// A read lists one deal stage row per contact: the workflow makes a read's
// rows side by side, and two moves of one contact must not both create a
// deal. The second comes on the next read.
func TestListCrmOutbox_OneStageRowPerContact(t *testing.T) {
	f, ann := newDealFixture(t)
	first := f.stageRow(t, ann, "SENT", "DRAFTED")
	second := f.stageRow(t, ann, "REPLIED", "SENT")
	stageIDs := func() []string {
		res, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{PageSize: 50, ReadyOnly: true})
		require.NoError(t, err)
		var ids []string
		for _, r := range res.Rows {
			if r.Kind == CRMStageChange {
				ids = append(ids, r.ID)
			}
		}
		return ids
	}
	assert.Equal(t, []string{first.ID}, stageIDs())
	_, err := f.svc.ResolveCrmStage(ctx(), agent, ResolveCrmStageInput{ID: first.ID, Response: attioDeals([2]string{"deal-1", "Contacted"})})
	require.NoError(t, err)
	assert.Equal(t, []string{second.ID}, stageIDs(), "the next read has the next move")
}
