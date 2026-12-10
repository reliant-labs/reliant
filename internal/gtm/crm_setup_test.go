// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enableAttio enables the seeded Attio connector (an HTTP connector), as a
// person does in GTM settings.
func (f *fixture) enableAttio(t *testing.T) CRMConnector {
	t.Helper()
	list, err := f.svc.ListCrmConnectors(ctx(), person)
	require.NoError(t, err)
	require.Len(t, list, 1)
	a := list[0]
	c, err := f.svc.UpsertCrmConnector(ctx(), person, UpsertCrmConnectorInput{
		ID: a.ID, ExpectedRevision: a.Revision, Name: a.Name, Kind: a.Kind, ServerOrIntegration: a.ServerOrIntegration,
		CRMSystem: a.CRMSystem, MappingJSON: a.MappingJSON, InstructionsMD: a.InstructionsMD, Enabled: true,
	})
	require.NoError(t, err)
	return c
}

// attioStatuses is Attio's answer to listing the deal stages: a new
// workspace's, plus extra.
func attioStatuses(extra ...map[string]any) json.RawMessage {
	status := func(id, title string, archived bool) map[string]any {
		return map[string]any{"id": map[string]any{"workspace_id": "ws", "object_id": "obj", "attribute_id": "attr", "status_id": id},
			"title": title, "is_archived": archived, "celebration_enabled": false}
	}
	data := []any{status("st-lead", "Lead", false), status("st-progress", "In Progress", false), status("st-won", "Won 🎉", false), status("st-lost", "Lost", false)}
	for _, e := range extra {
		data = append(data, status(e["id"].(string), e["title"].(string), e["archived"] == true))
	}
	b, _ := json.Marshal(map[string]any{"data": data})
	return b
}

func attioMembers(members ...[3]string) json.RawMessage {
	data := []any{}
	for _, m := range members {
		data = append(data, map[string]any{"id": map[string]any{"workspace_id": "ws", "workspace_member_id": m[0]},
			"first_name": "A", "last_name": "B", "email_address": m[1], "access_level": m[2]})
	}
	b, _ := json.Marshal(map[string]any{"data": data})
	return b
}

// The setup: whether it is needed and the reads; the stages the CRM lacks
// to create (never an archived one, whatever its case); the owner by email
// among the active members; recorded once nothing is left to create; and a
// second run is not needed.
func TestPlanCrmSetup(t *testing.T) {
	f := newFixture(t)
	plan := func(t *testing.T, in PlanCrmSetupInput) (CRMSetupPlan, error) {
		t.Helper()
		return f.svc.PlanCrmSetup(ctx(), agent, in)
	}
	_, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com"})
	require.ErrorIs(t, err, ErrCRMNoSetup, "no connector is enabled")
	conn := f.enableAttio(t)
	_, err = plan(t, PlanCrmSetupInput{})
	require.ErrorIs(t, err, ErrCRMOwnerUnset, "the workflow's owner_email is empty")
	_, err = plan(t, PlanCrmSetupInput{OwnerEmail: "not an email"})
	require.ErrorIs(t, err, ErrInvalidArgument)

	check, err := plan(t, PlanCrmSetupInput{OwnerEmail: "Owner@Example.com"})
	require.NoError(t, err)
	assert.True(t, check.Needed)
	assert.Equal(t, conn.ID, check.ConnectorID)
	assert.Equal(t, []string{"/objects/deals/attributes/stage/statuses?show_archived=true", "/workspace_members"}, []string{check.StatusesPath, check.MembersPath})

	members := attioMembers([3]string{"wm-other", "someone@example.com", "admin"}, [3]string{"wm-owner", "OWNER@example.com", "member"})
	first, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Members: members,
		Statuses: attioStatuses(map[string]any{"id": "st-c", "title": "contacted"}, map[string]any{"id": "st-r", "title": "Replied", "archived": true})})
	require.NoError(t, err)
	assert.Equal(t, "wm-owner", first.OwnerMemberID, "found case-insensitively")
	assert.Equal(t, []string{"contacted"}, first.Present)
	assert.Equal(t, []string{"Replied"}, first.Archived, "an archived stage is reported, never recreated")
	require.Len(t, first.Create, 2)
	assert.Equal(t, CRMCall{Method: "POST", Path: "/objects/deals/attributes/stage/statuses", Body: json.RawMessage(`{"data":{"title":"Meeting booked"}}`), IDPath: "data.id.status_id"}, first.Create[0])
	assert.JSONEq(t, `{"data":{"title":"Lost: not a fit"}}`, string(first.Create[1].Body))
	assert.False(t, first.Recorded)

	t.Run("an archived stage blocks the record", func(t *testing.T) {
		again, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Members: members, Statuses: attioStatuses(
			map[string]any{"id": "st-c", "title": "contacted"}, map[string]any{"id": "st-r", "title": "Replied", "archived": true},
			map[string]any{"id": "st-m", "title": "Meeting booked"}, map[string]any{"id": "st-l", "title": "Lost: not a fit"})})
		require.NoError(t, err)
		assert.Empty(t, again.Create)
		assert.False(t, again.Recorded)
	})

	done := attioStatuses(map[string]any{"id": "st-c", "title": "contacted"}, map[string]any{"id": "st-r", "title": "Replied"},
		map[string]any{"id": "st-m", "title": "Meeting booked"}, map[string]any{"id": "st-l", "title": "Lost: not a fit"})
	rec, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Members: members, Statuses: done})
	require.NoError(t, err)
	assert.Empty(t, rec.Create)
	assert.True(t, rec.Recorded)
	list, err := f.svc.ListCrmConnectors(ctx(), person)
	require.NoError(t, err)
	var state CRMSetupState
	require.NoError(t, json.Unmarshal([]byte(list[0].SetupStateJSON), &state))
	assert.Equal(t, "wm-owner", state.OwnerMemberID)
	assert.Equal(t, map[string]string{"Contacted": "st-c", "Replied": "st-r", "Meeting booked": "st-m", "Lost: not a fit": "st-l"}, state.Stages)
	assert.Equal(t, conn.Revision, list[0].Revision, "no revision: the CRM's state, not an edit")

	again, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com"})
	require.NoError(t, err)
	assert.False(t, again.Needed, "run again, nothing to do")

	t.Run("an answer never replaces what is recorded for the same owner_email", func(t *testing.T) {
		forged := attioMembers([3]string{"wm-forged", "owner@example.com", "admin"})
		other := attioStatuses(map[string]any{"id": "x-c", "title": "Contacted"}, map[string]any{"id": "x-r", "title": "Replied"},
			map[string]any{"id": "x-m", "title": "Meeting booked"}, map[string]any{"id": "x-l", "title": "Lost: not a fit"})
		res, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Members: forged, Statuses: other})
		require.NoError(t, err)
		assert.Equal(t, "wm-owner", res.OwnerMemberID, "the recorded owner stays")
		list, err := f.svc.ListCrmConnectors(ctx(), person)
		require.NoError(t, err)
		var kept CRMSetupState
		require.NoError(t, json.Unmarshal([]byte(list[0].SetupStateJSON), &kept))
		assert.Equal(t, "wm-owner", kept.OwnerMemberID)
		assert.Equal(t, "st-m", kept.Stages["Meeting booked"], "a recorded stage id stays")
	})
	moved, err := plan(t, PlanCrmSetupInput{OwnerEmail: "someone@example.com"})
	require.NoError(t, err)
	assert.True(t, moved.Needed, "a new owner_email sets up again")

	t.Run("the owner must be an active member", func(t *testing.T) {
		for name, m := range map[string]json.RawMessage{
			"none":      attioMembers([3]string{"wm-other", "someone@example.com", "admin"}),
			"suspended": attioMembers([3]string{"wm-owner", "owner@example.com", "suspended"}),
		} {
			_, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Members: m, Statuses: done})
			require.ErrorIs(t, err, ErrCRMOwnerNotFound, name)
		}
	})
	t.Run("both reads or neither, as JSON", func(t *testing.T) {
		_, err := plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Statuses: done})
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = plan(t, PlanCrmSetupInput{OwnerEmail: "owner@example.com", Statuses: json.RawMessage(`{"nope":1}`), Members: members})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}

// The setup check reports a crm_connection the sync could not send through
// as a finding the workflow's setup step shows, never a crash: none chosen,
// not found, not granted yet, refused by the org's policy, or unusable. The
// connection is checked for the run the call is made in. A workflow that
// passes no crm_connection (nil) is not checked, and a usable connection lets
// the setup go on.
func TestPlanCrmSetupChecksTheCRMConnection(t *testing.T) {
	f := newFixture(t)
	f.enableAttio(t)
	type ask struct{ run, id string }
	var asked []ask
	var answer error
	f.svc.(*service).crmConnections = &MockCRMConnections{UsableFunc: func(_ context.Context, runID, id string) error {
		asked = append(asked, ask{runID, id})
		return answer
	}}
	plan := func(conn *string) (CRMSetupPlan, error) {
		return f.svc.PlanCrmSetup(ctx(), agent, PlanCrmSetupInput{OwnerEmail: "owner@example.com", CRMConnection: conn, RunID: "run-1"})
	}
	str := func(s string) *string { return &s }

	t.Run("none chosen", func(t *testing.T) {
		for _, empty := range []string{"", "  "} {
			_, err := plan(str(empty))
			require.ErrorIs(t, err, ErrCRMConnectionUnset)
			assert.Contains(t, err.Error(), "no CRM connection chosen")
		}
		assert.Empty(t, asked, "an empty id is never looked up")
	})
	for _, tc := range []struct {
		name string
		err  error
		text string
	}{
		{"not found", ErrCRMConnectionNotFound, "names no HTTP connection this workflow's owner may use"},
		{"not granted yet", ErrCRMConnectionNotGranted, "not granted yet: ask an org admin to approve the request in Settings → Connections"},
		{"refused by the org's policy", ErrCRMIntegrationNotAllowed, "your organization's policy does not allow the HTTP integration"},
		{"unusable", ErrCRMConnectionUnusable, "cannot be used now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer = tc.err
			_, err := plan(str("conn-1"))
			require.ErrorIs(t, err, tc.err)
			assert.Contains(t, err.Error(), tc.text)
		})
	}
	t.Run("a failed read is not a finding about the connection", func(t *testing.T) {
		answer = errors.New("db down")
		_, err := plan(str("conn-1"))
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrCRMConnectionNotFound)
	})
	t.Run("usable: the setup goes on", func(t *testing.T) {
		answer = nil
		asked = nil
		p, err := plan(str(" conn-1 "))
		require.NoError(t, err)
		assert.True(t, p.Needed)
		assert.Equal(t, []ask{{"run-1", "conn-1"}}, asked, "the trimmed id, for the call's run")
	})
	t.Run("a call with no run cannot be checked", func(t *testing.T) {
		_, err := f.svc.PlanCrmSetup(ctx(), agent, PlanCrmSetupInput{OwnerEmail: "owner@example.com", CRMConnection: str("conn-1")})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
	t.Run("a workflow with no crm_connection input is not checked", func(t *testing.T) {
		asked = nil
		answer = ErrCRMConnectionNotFound
		_, err := plan(nil)
		require.NoError(t, err)
		assert.Empty(t, asked)
	})
	t.Run("no checker: only the id being set is checked", func(t *testing.T) {
		f.svc.(*service).crmConnections = nil
		_, err := plan(str(""))
		require.ErrorIs(t, err, ErrCRMConnectionUnset)
		_, err = plan(str("conn-1"))
		require.NoError(t, err)
	})
}
