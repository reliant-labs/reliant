// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// orgTrigger is an enabled integration trigger of the fixture's project in org
// acme.
func (f *receiptFixture) orgTrigger(t *testing.T, id, config string, connectionID *string) *core.Trigger {
	t.Helper()
	tr := &core.Trigger{ID: id, Name: id, UserID: "alice", OrgID: ptr.Of("acme"), ProjectID: "receipt-project", Kind: core.TriggerKindIntegration,
		Enabled: true, Workflow: "builtin://agent", Config: json.RawMessage(config), ConnectionID: connectionID, NoMachine: true, CreatedAt: f.now, UpdatedAt: f.now}
	require.NoError(t, triggertest.Create(t.Context(), f.Repo, tr))
	return tr
}

// moveProject moves the fixture's project from acme to globex and turns
// the named triggers on again, as the move does for those that check out.
func (f *receiptFixture) moveProject(t *testing.T, resume ...string) {
	t.Helper()
	ctx, orm := t.Context(), f.Repo.ORM()
	_, err := f.SQL.ExecContext(ctx, `UPDATE projects SET org_id = 'acme' WHERE id = 'receipt-project'`)
	require.NoError(t, err)
	move, _, err := store.InsertProjectOrgMove(ctx, orm, &core.ProjectOrgMove{ID: "move", ProjectID: "receipt-project",
		OwnerUserID: "alice", ActorUserID: "alice", FromOrgID: "acme", ToOrgID: "globex", RequestKey: "move"})
	require.NoError(t, err)
	_, err = store.TransitionProjectOrgMove(ctx, orm, move.ID, []core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", nil)
	require.NoError(t, err)
	_, err = store.CommitProjectOrgMove(ctx, orm, core.ProjectOrgMoveCommit{MoveID: move.ID}, nil)
	require.NoError(t, err)
	for _, id := range resume {
		moved, err := store.GetTrigger(ctx, orm, id)
		require.NoError(t, err)
		on, err := store.ResumePausedTrigger(ctx, orm, id, core.TriggerPausedOrgMove, moved.UpdatedAt)
		require.NoError(t, err)
		require.True(t, on)
	}
}

// outcomes is each of the trigger's events, oldest first, as "outcome: detail".
func (f *receiptFixture) outcomes(t *testing.T, triggerID string) []string {
	t.Helper()
	rows, err := f.SQL.QueryContext(t.Context(), `SELECT outcome || ': ' || outcome_detail FROM trigger_events WHERE trigger_id = $1 ORDER BY created_at, id`, triggerID)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

const movedOutcome = "skipped: " + core.TriggerEventOrgMovedDetail

// A delivery an org's GitHub App installation made before the project left that
// org, still in the inbox at the move, starts nothing once the trigger is on
// again. One through the owner's own access does, and so does a later one.
func TestDeliveryInboxSkipsTheOldOrgsInstallationAfterAMove(t *testing.T) {
	f := newReceiptFixture(t)
	f.orgTrigger(t, "through-org", `{"integration":"github","events":["issues.*"],"installation":"98765"}`, nil)
	f.orgTrigger(t, "through-owner", `{"integration":"github","events":["issues.*"]}`, nil)
	f.grant(t)
	require.Equal(t, http.StatusOK, f.github("issues", "before", gitHubFixture(t, "issues.opened")).Code)
	f.moveProject(t, "through-org", "through-owner")
	f.drain(t, 1)
	assert.Equal(t, []string{movedOutcome}, f.outcomes(t, "through-org"))
	assert.Equal(t, []string{"pending: "}, f.outcomes(t, "through-owner"))

	f.now = time.Now().UTC().Add(time.Second)
	require.Equal(t, http.StatusOK, f.github("issues", "after", gitHubFixture(t, "issues.opened")).Code)
	f.drain(t, 1)
	assert.Equal(t, []string{movedOutcome, "pending: "}, f.outcomes(t, "through-org"))
}

// An item polled through the org's connection before the move, still in the
// inbox, starts nothing, and the trigger's history says why. Without a move
// a cleared connection is no news, as before.
func TestDeliveryInboxSkipsAPolledItemOfTheOldOrgAfterAMove(t *testing.T) {
	f := newReceiptFixture(t)
	_, err := f.SQL.ExecContext(t.Context(), `INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', 'alice', 'acme', 'test', 'api_key', 'Org', 'active')`)
	require.NoError(t, err)
	poll := func(tr *core.Trigger, item string) {
		t.Helper()
		ev := triggers.InboundEvent{Kind: core.TriggerEventKindIntegration, DedupeKey: tr.ID + ":" + item, Payload: map[string]any{}, Sender: &core.TriggerSender{}}
		require.NoError(t, PollInbox{Store: NewStores(f.Repo)}.RecordPolledDelivery(t.Context(), tr, "test", "conn-org", triggers.PollItem{ID: item, Type: "item"}, ev, f.now))
	}
	const config = `{"integration":"test","events":["item"]}`
	unbound := f.orgTrigger(t, "unbound", config, ptr.Of("conn-org"))
	poll(unbound, "cleared")
	_, err = f.SQL.ExecContext(t.Context(), `UPDATE triggers SET connection_id = NULL WHERE id = 'unbound'`)
	require.NoError(t, err)
	f.drain(t, 1)
	assert.Empty(t, f.outcomes(t, "unbound"))

	moved := f.orgTrigger(t, "moved", config, ptr.Of("conn-org"))
	poll(moved, "waiting")
	f.moveProject(t)
	f.drain(t, 1)
	assert.Equal(t, []string{movedOutcome}, f.outcomes(t, "moved"))
}

// The move stamps its history before it commits, so a delivery received in
// between looks later than the move. Until the trigger was on again it is
// still the old organization's.
func TestDeliveryInboxSkipsADeliveryReceivedDuringAMove(t *testing.T) {
	f := newReceiptFixture(t)
	f.orgTrigger(t, "through-org", `{"integration":"github","events":["issues.*"],"installation":"98765"}`, nil)
	f.grant(t)
	require.Equal(t, http.StatusOK, f.github("issues", "during", gitHubFixture(t, "issues.opened")).Code)
	f.moveProject(t, "through-org")
	_, err := f.SQL.ExecContext(t.Context(), `UPDATE trigger_changes SET created_at = $1 WHERE operation = $2`, f.now.Add(-time.Second), core.TriggerChangeOrgMoved)
	require.NoError(t, err)
	f.drain(t, 1)
	assert.Equal(t, []string{movedOutcome}, f.outcomes(t, "through-org"))
}

// An event whose trigger was read before the move and recorded after it is
// skipped, though the move turned the trigger on again.
func TestIntakeSkipsAnEventAcceptedAcrossAMove(t *testing.T) {
	f := newReceiptFixture(t)
	read := f.orgTrigger(t, "through-org", `{"integration":"github","events":["issues.*"],"installation":"98765"}`, nil)
	f.moveProject(t, "through-org")
	accept := func(tr *core.Trigger, key string) core.TriggerEventOutcome {
		t.Helper()
		res, err := f.intake.Accept(t.Context(), tr, triggers.InboundEvent{Kind: core.TriggerEventKindIntegration, DedupeKey: tr.ID + ":" + key,
			Payload: map[string]any{}, Sender: &core.TriggerSender{}}, triggers.AcceptOptions{})
		require.NoError(t, err)
		return res.Outcome
	}
	assert.Equal(t, core.TriggerEventSkipped, accept(read, "across"))
	assert.Equal(t, []string{movedOutcome}, f.outcomes(t, "through-org"))

	now, err := store.GetTrigger(t.Context(), f.Repo.ORM(), "through-org")
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventPending, accept(now, "later"))
}
