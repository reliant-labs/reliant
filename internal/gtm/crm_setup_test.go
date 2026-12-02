// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCRM is a CRM workspace behind CRMActions, as the attio integration's
// actions answer: a status attribute's statuses and the workspace's members.
type fakeCRMWorkspace struct {
	statuses []map[string]any
	members  []map[string]any
	calls    []string
	created  []string
	runs     []EmailRun
	actors   []Actor
	// refuse, when set, is the error a call of that action returns.
	refuse map[string]error
}

func (w *fakeCRMWorkspace) RunAction(_ context.Context, actor Actor, run EmailRun, uses string, params map[string]any) (map[string]any, error) {
	w.calls = append(w.calls, uses)
	w.runs = append(w.runs, run)
	w.actors = append(w.actors, actor)
	if err := w.refuse[uses]; err != nil {
		return nil, err
	}
	switch uses {
	case "attio/status.list@1":
		if params["target"] != "objects" || params["identifier"] != "deals" || params["attribute"] != "stage" {
			return nil, &CRMRefusalError{Detail: "no such attribute"}
		}
		list := make([]any, 0, len(w.statuses))
		for _, s := range w.statuses {
			list = append(list, s)
		}
		return map[string]any{"statuses": list}, nil
	case "attio/status.create@1":
		title, _ := params["title"].(string)
		for _, s := range w.statuses {
			if strings.EqualFold(s["title"].(string), title) {
				return nil, &CRMRefusalError{Detail: "Attio already has that (conflict)"}
			}
		}
		id := "st-" + strings.ReplaceAll(strings.ToLower(title), " ", "-")
		w.statuses = append(w.statuses, map[string]any{"id": id, "title": title, "archived": false})
		w.created = append(w.created, title)
		return map[string]any{"id": id, "title": title, "archived": false}, nil
	case "attio/workspace_member.list@1":
		list := make([]any, 0, len(w.members))
		for _, m := range w.members {
			list = append(list, m)
		}
		return map[string]any{"members": list}, nil
	}
	return nil, &CRMRefusalError{Detail: "unknown action " + uses}
}

// attioDefaults is a new Attio workspace's deal stages, and its members.
func attioDefaults() *fakeCRMWorkspace {
	return &fakeCRMWorkspace{
		statuses: []map[string]any{
			{"id": "st-lead", "title": "Lead", "archived": false},
			{"id": "st-progress", "title": "In Progress", "archived": false},
			{"id": "st-won", "title": "Won 🎉", "archived": false},
			{"id": "st-lost", "title": "Lost", "archived": false},
		},
		members: []map[string]any{
			{"id": "wm-other", "email": "someone@reliantlabs.io", "access_level": "admin"},
			{"id": "wm-jared", "email": "Jared@ReliantLabs.io", "access_level": "member"},
		},
	}
}

func newSetupFixture(t *testing.T, w *fakeCRMWorkspace) *fixture {
	t.Helper()
	f := newFixture(t)
	f.svc = New(Deps{
		Store: f.store, Gate: allowGate(orgA, orgB),
		Clock:      &MockClock{NowFunc: func() time.Time { return f.now }},
		CRMActions: w,
	})
	return f
}

var setupRun = EmailRun{RunID: "chat-1:main", ToolCallID: "call-1"}

// The seeded Attio connector's setup creates the stage map's stages the
// workspace lacks, finds the owner by email, records both, and creates
// nothing when run again.
func TestSetupCrmConnector_CreatesMissingStagesAndFindsTheOwner(t *testing.T) {
	w := attioDefaults()
	// One of the four is there already, under another case.
	w.statuses = append(w.statuses, map[string]any{"id": "st-contacted", "title": "contacted", "archived": false})
	f := newSetupFixture(t, w)

	res, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"Replied", "Meeting booked", "Lost: not a fit"}, res.Created)
	assert.Equal(t, []string{"contacted"}, res.Present, "an existing stage is kept as it is, whatever its case")
	assert.Empty(t, res.Archived)
	assert.Equal(t, []string{"jared@reliantlabs.io", "wm-jared"}, []string{res.OwnerEmail, res.OwnerMemberID}, "found case-insensitively; the seed's data")
	assert.Equal(t, "Attio", res.Connector.Name)
	assert.False(t, res.Connector.Enabled, "the setup does not enable the connector")
	assert.Equal(t, []string{"Replied", "Meeting booked", "Lost: not a fit"}, w.created)
	for i, run := range w.runs {
		assert.Equal(t, setupRun, run, "every call is in the caller's run")
		assert.Equal(t, agent, w.actors[i])
	}

	var state CRMSetupState
	require.NoError(t, json.Unmarshal([]byte(res.Connector.SetupStateJSON), &state))
	assert.Equal(t, "wm-jared", state.OwnerMemberID)
	assert.Equal(t, map[string]string{
		"Contacted": "st-contacted", "Replied": "st-replied", "Meeting booked": "st-meeting-booked", "Lost: not a fit": "st-lost:-not-a-fit",
	}, state.Stages)
	assert.Equal(t, int32(1), res.Connector.Revision, "no revision: the CRM's state, not an edit")

	t.Run("run again, it creates nothing", func(t *testing.T) {
		w.created, w.calls = nil, nil
		again, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{ConnectorID: res.Connector.ID})
		require.NoError(t, err)
		assert.Empty(t, again.Created)
		assert.Equal(t, []string{"contacted", "Replied", "Meeting booked", "Lost: not a fit"}, again.Present)
		assert.Empty(t, w.created)
		assert.Equal(t, []string{"attio/status.list@1", "attio/workspace_member.list@1"}, w.calls, "reads only")
	})

	t.Run("the deal stage rows render with the stages and the owner", func(t *testing.T) {
		c := f.prospectCampaign(t)
		p := f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
		cc := f.campaignContact(t, c.ID, p.ContactID)
		_, err := f.svc.SetCampaignContactStatus(ctx(), person, SetCampaignContactStatusInput{CampaignID: c.ID, ContactID: p.ContactID, ExpectedRevision: cc.Revision, Status: ProspectReplied})
		require.NoError(t, err)
		cc = f.campaignContact(t, c.ID, p.ContactID)
		_, err = f.svc.SetCampaignContactStatus(ctx(), person, SetCampaignContactStatusInput{CampaignID: c.ID, ContactID: p.ContactID, ExpectedRevision: cc.Revision, Status: ProspectMeeting})
		require.NoError(t, err)

		attio := res.Connector
		_, err = f.svc.UpsertCrmConnector(ctx(), person, UpsertCrmConnectorInput{
			ID: attio.ID, ExpectedRevision: attio.Revision, Name: attio.Name, Kind: attio.Kind, ServerOrIntegration: attio.ServerOrIntegration,
			CRMSystem: attio.CRMSystem, MappingJSON: attio.MappingJSON, InstructionsMD: attio.InstructionsMD, Enabled: true,
		})
		require.NoError(t, err)
		var stages []CRMOutboxRow
		for _, r := range f.outbox(t, CRMPending) {
			if r.Kind == CRMStageChange {
				stages = append(stages, r)
			}
		}
		require.Len(t, stages, 2)
		replied, meeting := stages[0].Rendered, stages[1].Rendered
		assert.Equal(t, []string{"Replied", "", "wm-jared"}, []string{replied.CRMStage, replied.CRMStageFrom, replied.CRMOwner}, "GTM set no stage for the from-status")
		assert.Equal(t, []string{"Meeting booked", "Replied", "wm-jared"}, []string{meeting.CRMStage, meeting.CRMStageFrom, meeting.CRMOwner})
		assert.Contains(t, meeting.InstructionsMD, "crm_stage_from")

		stored, err := f.store.GetCRMConnector(ctx(), orgA, attio.ID)
		require.NoError(t, err)
		assert.JSONEq(t, res.Connector.SetupStateJSON, string(stored.SetupState), "a person's edit keeps the setup's state")
	})
}

// An archived stage of the same title is reported, never recreated (the
// CRM would refuse the duplicate title).
func TestSetupCrmConnector_ArchivedStageIsNotDuplicated(t *testing.T) {
	w := attioDefaults()
	w.statuses = append(w.statuses,
		map[string]any{"id": "st-old-replied", "title": "Replied", "archived": true},
		map[string]any{"id": "st-mb", "title": "Meeting booked", "archived": true},
		map[string]any{"id": "st-mb2", "title": "meeting booked", "archived": false},
	)
	f := newSetupFixture(t, w)
	res, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"Contacted", "Lost: not a fit"}, res.Created)
	assert.Equal(t, []string{"meeting booked"}, res.Present, "a live status wins over an archived one of the title")
	assert.Equal(t, []string{"Replied"}, res.Archived)
	var state CRMSetupState
	require.NoError(t, json.Unmarshal([]byte(res.Connector.SetupStateJSON), &state))
	_, has := state.Stages["Replied"]
	assert.False(t, has, "an archived stage is no stage a deal can use")
}

// The owner must be an active member: none, or a suspended one, fails
// before anything is created.
func TestSetupCrmConnector_OwnerMustBeAnActiveMember(t *testing.T) {
	for name, members := range map[string][]map[string]any{
		"no such member": {{"id": "wm-other", "email": "someone@reliantlabs.io", "access_level": "admin"}},
		"suspended":      {{"id": "wm-jared", "email": "jared@reliantlabs.io", "access_level": "suspended"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := attioDefaults()
			w.members = members
			f := newSetupFixture(t, w)
			_, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{})
			require.ErrorIs(t, err, ErrCRMOwnerNotFound)
			assert.Empty(t, w.created, "nothing is created for a setup that cannot finish")
			list, err := f.svc.ListCrmConnectors(ctx(), person)
			require.NoError(t, err)
			assert.Equal(t, "{}", list[0].SetupStateJSON)
		})
	}
}

func TestSetupCrmConnector_Refusals(t *testing.T) {
	t.Run("no CRM actions on this server", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{})
		require.ErrorIs(t, err, ErrCRMSetupUnavailable)
	})
	t.Run("a connector with no setup block", func(t *testing.T) {
		w := attioDefaults()
		f := newSetupFixture(t, w)
		mine := f.enableCRM(t, testCRMMapping)
		_, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{ConnectorID: mine.ID})
		require.ErrorIs(t, err, ErrCRMNoSetup)
		assert.Empty(t, w.calls)
	})
	t.Run("the CRM's refusal is the error, and what was made stays", func(t *testing.T) {
		w := attioDefaults()
		w.refuse = map[string]error{"attio/workspace_member.list@1": &CRMRefusalError{Detail: "the token needs the user_management scope"}}
		f := newSetupFixture(t, w)
		_, err := f.svc.SetupCrmConnector(ctx(), agent, setupRun, SetupCrmConnectorInput{})
		require.ErrorIs(t, err, ErrCRMRefused)
		var refusal *CRMRefusalError
		require.ErrorAs(t, err, &refusal)
		assert.Contains(t, refusal.CallerDetail(), "user_management")
	})
	t.Run("another org's connector is missing", func(t *testing.T) {
		w := attioDefaults()
		f := newSetupFixture(t, w)
		list, err := f.svc.ListCrmConnectors(ctx(), person)
		require.NoError(t, err)
		b := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-b"}
		_, err = f.svc.SetupCrmConnector(ctx(), b, setupRun, SetupCrmConnectorInput{ConnectorID: list[0].ID})
		require.ErrorIs(t, err, ErrNotFound)
		assert.Empty(t, w.calls)
	})
}

func TestParseCRMMapping_Setup(t *testing.T) {
	ok := `{"setup":{"integration":"attio","owner_email":"jared@reliantlabs.io","target":"objects","identifier":"deals","attribute":"stage"}}`
	m, err := ParseCRMMapping(ok)
	require.NoError(t, err)
	assert.Equal(t, "attio/status.create@1", m.Setup.uses(crmSetupCreateStatus))
	for name, bad := range map[string]string{
		"integration":   `{"setup":{"integration":"../http","owner_email":"a@b.co","target":"objects","identifier":"deals","attribute":"stage"}}`,
		"email":         `{"setup":{"integration":"attio","owner_email":"not an email","target":"objects","identifier":"deals","attribute":"stage"}}`,
		"target":        `{"setup":{"integration":"attio","owner_email":"a@b.co","target":"records","identifier":"deals","attribute":"stage"}}`,
		"identifier":    `{"setup":{"integration":"attio","owner_email":"a@b.co","target":"objects","identifier":"deals/../x","attribute":"stage"}}`,
		"attribute":     `{"setup":{"integration":"attio","owner_email":"a@b.co","target":"objects","identifier":"deals","attribute":""}}`,
		"unknown key":   `{"setup":{"integration":"attio","owner_email":"a@b.co","target":"objects","identifier":"deals","attribute":"stage","url":"https://x"}}`,
		"WON is no key": `{"deal_stage":{"stage_map":{"WON":"Won"}}}`,
	} {
		_, err := ParseCRMMapping(bad)
		require.ErrorIs(t, err, ErrInvalidArgument, name)
	}
}
