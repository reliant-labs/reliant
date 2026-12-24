// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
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

// inboxAnnouncements is how many times user was told to read their Inbox by
// AnnounceInbox; a chat's own announcements carry its id.
func inboxAnnouncements(t *testing.T, repo *db.TestDB, user string) int {
	t.Helper()
	updates, err := store.UserUpdatesSince(context.Background(), repo.ORM(), user, 0, 1000)
	require.NoError(t, err)
	n := 0
	for _, u := range updates {
		if u.EntityID == string(core.RefetchInbox) && u.ChatID == nil {
			n++
		}
	}
	return n
}

// A person's edit is announced once it has committed, and not at all when its
// transaction rolls back.
func TestOwnerWritesAnnounceAnEditOnceItCommits(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	trigger := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.UserID, tr.ProjectID = "test-user", "test-project"
	})
	require.NoError(t, triggertest.Create(context.Background(), repo, trigger))
	writes := NewOwnerWrites(repo, repo.UpdatePublisher())
	boom := errors.New("boom")
	edit := func(end error) error {
		return repo.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
			tr, err := store.GetTrigger(ctx, repo, trigger.ID)
			require.NoError(t, err)
			tr.Name = "renamed"
			require.NoError(t, writes.UpdateTriggerInOrg(ctx, tr))
			require.Zero(t, inboxAnnouncements(t, repo, trigger.UserID), "announced before the commit")
			return end
		})
	}

	require.ErrorIs(t, edit(boom), boom)
	require.Zero(t, inboxAnnouncements(t, repo, trigger.UserID), "rolled back")

	require.NoError(t, edit(nil))
	require.Equal(t, 1, inboxAnnouncements(t, repo, trigger.UserID), "committed")
	stored, err := store.GetTrigger(context.Background(), repo, trigger.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", stored.Name)
}

// One sweep of expired waiting firings tells each owner once, however many of
// theirs it ended, and tells nobody when nothing expired.
func TestExpiredFiringsTellEachOwnerOnce(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	s := NewStores(repo)
	now := time.Now().UTC()
	mine := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.UserID, tr.ProjectID = "test-user", "test-project"
	})
	require.NoError(t, triggertest.Create(ctx, repo, mine))
	other, project := "other-"+uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: project, UserID: other, Name: "Other", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now}))
	theirs := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) { tr.UserID, tr.ProjectID = other, project })
	require.NoError(t, triggertest.Create(ctx, repo, theirs))

	old := now.Add(-48 * time.Hour).Truncate(time.Microsecond)
	for i, tr := range []*core.Trigger{mine, mine, theirs} {
		ev := &core.TriggerEvent{ID: uuid.NewString(), TriggerID: &tr.ID, UserID: tr.UserID, Kind: core.TriggerEventKindIntegration,
			DedupeKey: uuid.NewString(), OccurredAt: old, CreatedAt: old, Payload: map[string]any{}, Outcome: core.TriggerEventPending}
		created, err := s.CreateTriggerEvent(ctx, ev)
		require.NoError(t, err)
		require.True(t, created)
		_, err = repo.ORM().Exec(ctx, `UPDATE trigger_events SET capacity_order = $1, capacity_project_id = $2, capacity_workflow_ref = 'wf', created_at = $3 WHERE id = $4`, i+1, tr.ProjectID, old, ev.ID)
		require.NoError(t, err)
	}
	expire := func() int {
		expired, err := s.ExpirePendingTriggerCapacityEvents(ctx, now.Add(-24*time.Hour), "too old", 10)
		require.NoError(t, err)
		return len(expired)
	}

	require.Equal(t, 3, expire())
	require.Equal(t, 1, inboxAnnouncements(t, repo, mine.UserID), "two of theirs expired, told once")
	require.Equal(t, 1, inboxAnnouncements(t, repo, other), "the other owner is told too")

	require.Zero(t, expire())
	require.Equal(t, 1, inboxAnnouncements(t, repo, mine.UserID))
	require.Equal(t, 1, inboxAnnouncements(t, repo, other))
}

// Through the real launcher's transaction: the launch after a failed firing
// tells the Inbox once, for its "launch failed" item goes; the next does not.
func TestALaunchThatEndsFailuresTellsTheInboxOnce(t *testing.T) {
	f := newFireFixture(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) { cfg.Overlap = core.ScheduleOverlapAllow })
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	created, err := NewStores(f.repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{ID: uuid.NewString(), TriggerID: &f.trigger.ID, UserID: f.trigger.UserID,
		Kind: core.TriggerEventKindSchedule, DedupeKey: uuid.NewString(), OccurredAt: at, CreatedAt: at, Payload: map[string]any{}, Outcome: core.TriggerEventFailed})
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, 1, inboxAnnouncements(t, f.repo, f.trigger.UserID), "the failure")
	launch := func(day int) {
		t.Helper()
		out, err := f.firer.Fire(context.Background(), f.fireAt(day))
		require.NoError(t, err)
		require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	}

	launch(2)
	require.Equal(t, 2, inboxAnnouncements(t, f.repo, f.trigger.UserID), "the launch that ended it")
	launch(3)
	require.Equal(t, 2, inboxAnnouncements(t, f.repo, f.trigger.UserID), "nothing left to end")
}
