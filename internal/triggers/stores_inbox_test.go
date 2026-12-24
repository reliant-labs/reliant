// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// The writes that move an automation's item tell its owner's Inbox once; the
// same writes that move none tell it nothing.
func TestStoresAnnounceTheInbox(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	trigger := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.UserID, tr.ProjectID = "test-user", "test-project"
	})
	require.NoError(t, triggertest.Create(ctx, repo, trigger))
	s := NewStores(repo)
	ledger := NewLaunchLedger(repo, repo.UpdatePublisher())
	pauser := NewPauser(repo, repo.UpdatePublisher())

	seen := 0
	step := func(name string, want int, write func()) {
		t.Helper()
		write()
		updates, err := store.UserUpdatesSince(ctx, repo.ORM(), trigger.UserID, 0, 1000)
		require.NoError(t, err)
		n := 0
		for _, u := range updates {
			if u.EntityID == string(core.RefetchInbox) {
				n++
			}
		}
		require.Equal(t, want, n-seen, name)
		seen = n
	}
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	event := func(outcome core.TriggerEventOutcome) *core.TriggerEvent {
		at = at.Add(time.Minute)
		return &core.TriggerEvent{ID: uuid.NewString(), TriggerID: &trigger.ID, UserID: trigger.UserID, Kind: core.TriggerEventKindSchedule,
			DedupeKey: uuid.NewString(), OccurredAt: at, CreatedAt: at, Payload: map[string]any{}, Outcome: outcome}
	}
	create := func(ev *core.TriggerEvent) {
		created, err := s.CreateTriggerEvent(ctx, ev)
		require.NoError(t, err)
		require.True(t, created)
	}
	settle := func(id string, outcome core.TriggerEventOutcome) {
		_, err := s.SettlePendingTriggerEvent(ctx, id, outcome, "why", nil)
		require.NoError(t, err)
	}

	step("recorded skipped", 0, func() { create(event(core.TriggerEventSkipped)) })
	failed := event(core.TriggerEventFailed)
	step("recorded failed", 1, func() { create(failed) })
	step("the same firing again", 0, func() {
		created, err := s.CreateTriggerEvent(ctx, failed)
		require.NoError(t, err)
		require.False(t, created)
	})
	step("refused on arrival", 1, func() {
		_, _, err := s.AdmitTriggerEvent(ctx, event(core.TriggerEventFailed), core.TriggerEventAdmission{})
		require.NoError(t, err)
	})

	pending := event(core.TriggerEventPending)
	step("waiting", 0, func() { create(pending) })
	step("settled failed", 1, func() { settle(pending.ID, core.TriggerEventFailed) })
	step("settled already", 0, func() { settle(pending.ID, core.TriggerEventFailed) })

	launch := func() {
		ev := event(core.TriggerEventLaunched)
		create(ev)
		require.NoError(t, ledger.UpdateTriggerEventOutcome(ctx, ev.ID, core.TriggerEventLaunched, "", nil))
	}
	step("launched after failures", 1, launch)
	step("launched after a launch", 0, launch)

	source := func(status string) func() {
		return func() {
			require.NoError(t, s.UpsertTriggerRegistration(ctx, &core.TriggerRegistration{TriggerID: trigger.ID, Provider: "github", Status: status}))
		}
	}
	step("first poll", 0, source(core.TriggerRegistrationActive))
	step("needs a sign-in", 1, source(core.TriggerRegistrationNeedsReauth))
	step("still needs it", 0, source(core.TriggerRegistrationNeedsReauth))
	step("signed in", 1, source(core.TriggerRegistrationActive))

	pause := func() {
		_, err := pauser.SystemPauseTrigger(ctx, trigger.ID, core.TriggerPausedNoOrgAccount)
		require.NoError(t, err)
	}
	step("paused", 1, pause)
	step("paused already", 0, pause)

	writes, rows := NewOwnerWrites(repo, repo.UpdatePublisher()), NewOwnerTriggers(repo, repo.UpdatePublisher())
	step("resumed by its owner", 1, func() { require.NoError(t, writes.EnableTrigger(ctx, trigger.ID, true)) })
	step("an edit that is refused", 0, func() { require.Error(t, writes.EnableTrigger(ctx, "no-such-trigger", true)) })
	remove := func() { require.NoError(t, rows.RemoveTrigger(ctx, trigger.ID)) }
	step("deleted", 1, remove)
	step("deleted already", 0, remove)
}
