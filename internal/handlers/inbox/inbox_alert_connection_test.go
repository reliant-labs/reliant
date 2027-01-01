package inbox

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// An automation its organization's alerts could not be connected to is one item
// after ten minutes, and it goes without anyone dismissing it.
func TestInboxListsAFailedAlertConnection(t *testing.T) {
	const why = "Alerts may not be arriving."
	f := newInboxFixture(t)
	f.trigger(t, "oncall")
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := f.repo.ORM().Exec(f.ctx, query, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE triggers SET kind = 'webhook', config = '{"source":"alerting"}' WHERE id = 'oncall'`)
	record := func(failure string) {
		t.Helper()
		started, err := store.AlertConnectionClock(f.ctx, f.repo.ORM())
		require.NoError(t, err)
		w, err := store.RecordAlertConnection(f.ctx, f.repo.ORM(), "oncall", started, failure)
		require.NoError(t, err)
		require.NotNil(t, w.After)
	}
	failedFor := func(d time.Duration) {
		t.Helper()
		exec(`UPDATE trigger_registrations SET status_since = $1 WHERE trigger_id = 'oncall'`, time.Now().Add(-d))
	}
	items := func() []*reliantv1.InboxItem {
		t.Helper()
		return inboxByKind(f.list(t, nil).Items, reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING)
	}

	record(why)
	failedFor(triggers.AlertConnectionInboxAfter - time.Minute)
	assert.Empty(t, items(), "not for ten minutes yet")

	failedFor(triggers.AlertConnectionInboxAfter + time.Minute)
	got := items()
	require.Len(t, got, 1)
	assert.Equal(t, "oncall", got[0].TriggerId)
	assert.Contains(t, got[0].ItemId, "automation_failing:source:oncall:")
	health := got[0].GetAutomationFailing().Health
	assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, health.Status)
	assert.Equal(t, why, health.LastFailureDetail)

	record(why)
	repeated := items()
	require.Len(t, repeated, 1)
	assert.Equal(t, got[0].ItemId, repeated[0].ItemId, "a repeat is the same item, so a dismissal holds")

	// A failed run is its own item beside it: both are true.
	at := time.Now().UTC().Add(-time.Minute)
	f.launched(t, "event-run", "run", "oncall", at, db.Failed())
	assert.Len(t, items(), 2)
	f.launched(t, "event-run-2", "run-2", "oncall", at.Add(time.Second), db.Completed())
	assert.Len(t, items(), 1)

	exec(`UPDATE triggers SET enabled = false WHERE id = 'oncall'`)
	assert.Empty(t, items(), "switched off")
	exec(`UPDATE triggers SET enabled = true WHERE id = 'oncall'`)
	require.Len(t, items(), 1)

	record("")
	assert.Empty(t, items(), "it works again")

	// The next failure is news, whatever was dismissed before.
	record(why)
	failedFor(triggers.AlertConnectionInboxAfter + 2*time.Minute)
	next := items()
	require.Len(t, next, 1)
	assert.NotEqual(t, got[0].ItemId, next[0].ItemId)
	_, err := f.inbox.DismissInboxItem(f.ctx, connect.NewRequest(&reliantv1.DismissInboxItemRequest{ItemIds: []string{next[0].ItemId}}))
	require.NoError(t, err)
	record(why)
	assert.Empty(t, items(), "a dismissal holds while it keeps failing")

	require.NoError(t, store.NewTriggerExtStore(f.repo.ORM()).RemoveTrigger(f.ctx, "oncall"))
	assert.Empty(t, items(), "deleted")
}

// A polled source whose last poll failed is in no Inbox, as before.
func TestInboxLeavesOutAPollThatFailed(t *testing.T) {
	f := newInboxFixture(t)
	f.trigger(t, "mail")
	require.NoError(t, store.UpsertTriggerRegistration(f.ctx, f.repo.ORM(), &core.TriggerRegistration{TriggerID: "mail", Provider: "gmail",
		Status: core.TriggerRegistrationError, StatusDetail: "Gmail returned HTTP 503"}))
	_, err := f.repo.ORM().Exec(f.ctx, `UPDATE triggers SET kind = 'integration', config = '{"integration":"gmail"}' WHERE id = 'mail'`)
	require.NoError(t, err)
	_, err = f.repo.ORM().Exec(f.ctx, `UPDATE trigger_registrations SET status_since = NOW() - INTERVAL '1 day' WHERE trigger_id = 'mail'`)
	require.NoError(t, err)
	assert.Empty(t, f.list(t, nil).Items)
}
