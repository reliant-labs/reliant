// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// What is stored for the owner is one of our sentences, whatever the control
// plane or the network said.
func TestAFailedAlertConnectionIsRecordedInOurWords(t *testing.T) {
	const raw = "dial tcp 10.0.0.7:443: secret-host refused"
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"no organization": {&controlplane.AutopilotError{Reason: controlplane.ReasonAutopilotNoOrg, Message: raw}, alertsNoOrg},
		"unsupported":     {controlplane.ErrAutopilotUnsupported, alertsUnsupported},
		"refused":         {&controlplane.AutopilotError{Code: "invalid_argument", Message: raw}, alertsNotConnected},
		"unknown":         {errors.New(raw), alertsNotConnected},
	} {
		t.Run(name, func(t *testing.T) {
			a, rec, st := newAlertingFixture()
			tr := alertingTrigger("t", true, time.Time{})
			rec.upsertErr = c.err
			require.Error(t, a.Provision(context.Background(), tr, true))
			assert.Equal(t, c.want, st.failures["t"])

			rec.upsertErr = nil
			require.NoError(t, a.Provision(context.Background(), tr, true))
			assert.Empty(t, st.failures["t"], "a connection that works clears it")
		})
	}
}

// A request that ends while its connection fails still leaves the failure
// recorded.
func TestAnAlertConnectionIsRecordedAfterItsRequestEnded(t *testing.T) {
	a, rec, st := newAlertingFixture()
	ctx, cancel := context.WithCancel(context.Background())
	st.beforeStage = cancel
	rec.upsertErr = context.Canceled
	require.Error(t, a.Provision(ctx, alertingTrigger("t", true, time.Time{}), true))
	assert.Equal(t, alertsNotConnected, st.failures["t"])
}

// The connection does not depend on its record: with every read and write of
// the record failing, provisions and the sweep do what they did without it.
func TestAlertsConnectWhenTheRecordCannotBeKept(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.connErr = errors.New("database is gone")
	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}), true))
	assert.True(t, WebhookTokenMatches(st.hashes["t1"], rec.held["t1"].Token))

	st.activations = []*core.Trigger{alertingTrigger("t1", true, a.now().Add(-time.Hour)), alertingTrigger("t2", true, a.now().Add(-time.Hour))}
	rep, err := a.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Provisioned)
	assert.Equal(t, []string{"t1", "t2"}, rec.ids())
}

// Only the write of the record fails: what the person is told is how the
// connection went, and nothing about the record.
func TestAFailedRecordDoesNotChangeHowTheAlertConnectionWent(t *testing.T) {
	a, rec, st := newAlertingFixture()
	st.recordErr = errors.New("database is gone")
	require.NoError(t, a.Provision(context.Background(), alertingTrigger("t1", true, time.Time{}), true))
	assert.True(t, WebhookTokenMatches(st.hashes["t1"], rec.held["t1"].Token))

	rec.upsertErr = errors.New("down")
	err := a.Provision(context.Background(), alertingTrigger("t2", true, time.Time{}), true)
	require.ErrorIs(t, err, rec.upsertErr)
	assert.NotErrorIs(t, err, st.recordErr)
}

// A connection recorded as failed is repeated on every sweep until it works,
// although its receiver is there and its trigger was changed a moment ago. One
// that works is left alone.
func TestSweepRepeatsAFailedAlertConnectionUntilItWorks(t *testing.T) {
	ctx := context.Background()
	a, rec, st := newAlertingFixture()
	recent := a.now().Add(-time.Minute)
	st.activations = []*core.Trigger{alertingTrigger("failed", true, recent), alertingTrigger("works", true, recent)}
	for _, tr := range st.activations {
		require.NoError(t, a.Provision(ctx, tr, true))
	}
	// It failed before a token was staged: nothing else says so.
	st.failures["failed"] = alertsNotConnected
	rec.calls = nil
	rep, err := a.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Reconnected)
	assert.Zero(t, rep.Provisioned+rep.Refiltered+rep.Unpromoted+rep.Removed)
	assert.Equal(t, []string{"list", "activations", "upsert:failed"}, rec.calls)
	assert.Empty(t, st.failures["failed"])

	// It fails while its token is handed over, twice.
	st.failures["failed"] = alertsNotConnected
	rec.upsertErr = errors.New("down")
	for range 2 {
		rec.calls = nil
		_, err = a.Sweep(ctx)
		require.Error(t, err)
		assert.Equal(t, []string{"list", "activations", "upsert:failed"}, rec.calls)
		assert.Equal(t, alertsNotConnected, st.failures["failed"])
	}
	rec.upsertErr = nil
	rep, err = a.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Unpromoted)
	assert.Empty(t, st.failures["failed"])

	rec.calls = nil
	_, err = a.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"list", "activations"}, rec.calls, "one that works is left alone")
}

func TestAlertConnectionInHealth(t *testing.T) {
	failed := &core.TriggerRegistration{Provider: core.TriggerProviderAlerts, Status: core.TriggerRegistrationError, StatusDetail: alertsNotConnected}
	works := &core.TriggerRegistration{Provider: core.TriggerProviderAlerts, Status: core.TriggerRegistrationActive}
	render := func(t *testing.T, tr *core.Trigger, reg *core.TriggerRegistration, firings ...*core.TriggerEventWithRun) *reliantv1.TriggerHealth {
		t.Helper()
		out, err := ToProto(tr, nil, firings, reg)
		require.NoError(t, err)
		return out.Health
	}
	on := alertingTrigger("t", true, time.Time{})
	ok := launched(core.RunDisplayCompleted)
	broke := outcomeOnly(core.TriggerEventFailed, "launch broke")

	for name, firings := range map[string][]*core.TriggerEventWithRun{"never fired": nil, "ran well": {ok}, "an older failure": {ok, broke}} {
		got := render(t, on, failed, firings...)
		assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, got.Status, name)
		assert.Equal(t, alertsNotConnected, got.LastFailureDetail, name)
	}
	assert.Equal(t, "launch broke", render(t, on, failed, broke, broke).LastFailureDetail, "a streak of failed runs keeps its own detail")

	for name, got := range map[string]*reliantv1.TriggerHealth{
		"works":              render(t, on, works, ok),
		"nothing recorded":   render(t, on, nil, ok),
		"switched off":       render(t, alertingTrigger("t", false, time.Time{}), failed, ok),
		"no longer alerting": render(t, &core.Trigger{ID: "t", Enabled: true, Kind: core.TriggerKindWebhook, Config: []byte(`{}`)}, failed, ok),
	} {
		assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_HEALTHY, got.Status, name)
		assert.Empty(t, got.LastFailureDetail, name)
	}

	// A polled trigger reads as before.
	polled := render(t, &core.Trigger{ID: "t", Enabled: true, Kind: core.TriggerKindIntegration, Config: []byte(`{"integration":"gmail"}`)},
		&core.TriggerRegistration{Provider: "gmail", Status: core.TriggerRegistrationError, StatusDetail: "Gmail returned HTTP 503"}, ok)
	assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, polled.Status)
	assert.Equal(t, "Polling failed: Gmail returned HTTP 503", polled.LastFailureDetail)
}

// The owner's Inbox is told when the item appears, ten minutes into a failure,
// and when it goes; nothing else about a connection tells it anything.
func TestAlertConnectionAnnouncesTheInbox(t *testing.T) {
	testkit.Slow(t, "DB-backed")
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Now().UTC()
	tr := &core.Trigger{ID: uuid.NewString(), UserID: "test-user", ProjectID: "test-project", Name: "oncall", Kind: core.TriggerKindWebhook,
		Enabled: true, Workflow: "oncall", WorkflowTrigger: ptr.Of("alerts"), Config: json.RawMessage(`{"source":"alerting"}`),
		Presets: map[string]string{}, Params: map[string]any{}, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, triggertest.Create(ctx, repo, tr))
	s := NewStores(repo)

	seen := 0
	step := func(name string, want int, failure string) {
		t.Helper()
		started, err := s.AlertConnectionClock(ctx)
		require.NoError(t, err)
		_, err = s.RecordAlertConnection(ctx, tr.ID, started, failure)
		require.NoError(t, err)
		n := 0
		updates, err := store.UserUpdatesSince(ctx, repo.ORM(), tr.UserID, 0, 1000)
		require.NoError(t, err)
		for _, u := range updates {
			if u.EntityID == string(core.RefetchInbox) {
				n++
			}
		}
		require.Equal(t, want, n-seen, name)
		seen = n
	}
	// age moves what is recorded into the past.
	age := func(d time.Duration) {
		t.Helper()
		_, err := repo.ORM().Exec(ctx, `UPDATE trigger_registrations SET status_since = status_since - $1::interval,
			updated_at = updated_at - $1::interval WHERE trigger_id = $2`, d.String(), tr.ID)
		require.NoError(t, err)
	}

	step("connected", 0, "")
	step("failed", 0, alertsNotConnected)
	step("still failing", 0, alertsNotConnected)
	step("works again before it was listed", 0, "")
	step("failed again", 0, alertsNotConnected)
	age(AlertConnectionInboxAfter)
	step("failed for ten minutes", 1, alertsNotConnected)
	step("still failing after that", 0, alertsNotConnected)
	step("works again", 1, "")
	step("still works", 0, "")
}
