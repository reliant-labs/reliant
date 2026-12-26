// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

func ownerZoneTrigger(t *testing.T, mutate func(*core.Trigger)) *core.Trigger {
	return testTrigger(t, func(tr *core.Trigger, cfg *core.ScheduleConfig) {
		cfg.Cron = []string{"0 8 * * *"}
		cfg.Timezone = triggerspec.OwnerTimezone
		if mutate != nil {
			mutate(tr)
		}
	})
}

// `timezone: owner` runs in the owner's setting, UTC until there is one, and
// follows it. The stored config keeps the word.
func TestOwnerScheduleFollowsItsOwnersTimezone(t *testing.T) {
	repo := newFakeRepo()
	trigger := ownerZoneTrigger(t, nil)
	stored := string(trigger.Config)

	for _, step := range []struct{ setting, want string }{
		{"", "UTC"},
		{"Asia/Tokyo", "Asia/Tokyo"},
		{"Europe/Berlin", "Europe/Berlin"},
		// A setting that is no zone never breaks the schedule.
		{"Mars/Olympus", "UTC"},
		{"Local", "UTC"},
	} {
		if step.setting != "" {
			repo.zones[trigger.UserID] = step.setting
		}
		sched, err := resolveSchedule(context.Background(), repo, trigger)
		require.NoError(t, err)
		assert.Equal(t, step.want, sched.Spec.TimeZoneName, "setting %q", step.setting)
		assert.Equal(t, step.want, sched.Location.String())
	}
	assert.Equal(t, stored, string(trigger.Config))
}

// A schedule that names no zone, or names one, is what it was: the owner's
// setting is not even read.
func TestScheduleWithoutOwnerZoneIsUnchanged(t *testing.T) {
	for zone, want := range map[string]string{"": "UTC", "UTC": "UTC", "America/New_York": "America/New_York"} {
		repo := newFakeRepo()
		repo.zones["user-1"] = "Asia/Tokyo"
		trigger := testTrigger(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) { cfg.Timezone = zone })
		sched, err := resolveSchedule(context.Background(), repo, trigger)
		require.NoError(t, err)
		assert.Equal(t, want, sched.Spec.TimeZoneName, "zone %q", zone)
		assert.Equal(t, []string{"0 9 * * *"}, sched.Spec.CronExpressions)
		assert.Zero(t, repo.zoneReads, "zone %q read a setting", zone)
	}
}

// A setting that cannot be read is retried, never silently UTC.
func TestOwnerScheduleDoesNotGuessOnAFailedRead(t *testing.T) {
	repo := newFakeRepo()
	repo.zoneErr = errors.New("store down")
	_, err := resolveSchedule(context.Background(), repo, ownerZoneTrigger(t, nil))
	require.ErrorIs(t, err, repo.zoneErr)
	var invalid *ConfigError
	assert.False(t, errors.As(err, &invalid), "a failed read is not a verdict on the config")
}

// 08:00 stays 08:00 where the owner is across a daylight saving change: the
// spec names the zone, not an offset.
func TestOwnerScheduleKeepsWallClockAcrossDaylightSaving(t *testing.T) {
	repo := newFakeRepo()
	repo.zones["user-1"] = "America/New_York"
	sched, err := resolveSchedule(context.Background(), repo, ownerZoneTrigger(t, nil))
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", sched.Spec.TimeZoneName)
	winter := time.Date(2026, 1, 15, 8, 0, 0, 0, sched.Location).UTC()
	summer := time.Date(2026, 7, 15, 8, 0, 0, 0, sched.Location).UTC()
	assert.Equal(t, 13, winter.Hour())
	assert.Equal(t, 12, summer.Hour())
}

// A declared trigger and an activation's own schedule store the same word, and
// both are accepted wherever a schedule is declared or stored.
func TestOwnerZoneIsAcceptedWhereSchedulesAreDeclared(t *testing.T) {
	require.NoError(t, triggerspec.ValidateSchedule(core.ScheduleConfig{Cron: []string{"0 8 * * 1-5"}, Timezone: "owner"}))
	require.Error(t, triggerspec.ValidateSchedule(core.ScheduleConfig{Cron: []string{"0 8 * * 1-5"}, Timezone: "Owner/Nowhere"}))
}

type recordedSyncs struct {
	ids  []string
	fail map[string]error
}

func (s *recordedSyncs) Sync(_ context.Context, id string) error {
	s.ids = append(s.ids, id)
	return s.fail[id]
}

// Recording a zone moves that person's enabled `owner` schedules and nothing
// else, and never replaces a zone they have.
func TestRecordTimezone(t *testing.T) {
	ctx := context.Background()
	repo := newFakeRepo()
	declared := ownerZoneTrigger(t, func(tr *core.Trigger) {
		name := "daily"
		tr.WorkflowTrigger = &name
	})
	own := ownerZoneTrigger(t, nil)
	paused := ownerZoneTrigger(t, func(tr *core.Trigger) { tr.Enabled = false })
	other := ownerZoneTrigger(t, func(tr *core.Trigger) { tr.UserID = "user-2" })
	explicit := testTrigger(t, nil)
	unnamed := testTrigger(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) { cfg.Timezone = "" })
	webhook := ownerZoneTrigger(t, func(tr *core.Trigger) { tr.Kind = core.TriggerKindWebhook })
	for _, tr := range []*core.Trigger{declared, own, paused, other, explicit, unnamed, webhook} {
		repo.triggers[tr.ID] = tr
	}
	syncs := &recordedSyncs{}
	zones := NewTimezones(repo, repo, syncs)

	for _, unknown := range []string{"", "Mars/Olympus", "Local", "owner"} {
		require.NoError(t, zones.RecordTimezone(ctx, "user-1", unknown))
	}
	assert.Empty(t, repo.zones, "an unknown zone is not recorded")
	assert.Empty(t, syncs.ids)

	require.NoError(t, zones.RecordTimezone(ctx, "user-1", "Asia/Tokyo"))
	assert.Equal(t, "Asia/Tokyo", repo.zones["user-1"])
	want := []string{declared.ID, own.ID}
	sort.Strings(want)
	sort.Strings(syncs.ids)
	assert.Equal(t, want, syncs.ids)

	syncs.ids = nil
	require.NoError(t, zones.RecordTimezone(ctx, "user-1", "Europe/Berlin"))
	assert.Equal(t, "Asia/Tokyo", repo.zones["user-1"], "a zone they have is never overwritten")
	assert.Empty(t, syncs.ids)
}

// One schedule that cannot be moved does not stop the rest, and the caller is
// told. Without a schedule backend there is nothing to move.
func TestRescheduleReportsWhatItCouldNotMove(t *testing.T) {
	ctx := context.Background()
	repo := newFakeRepo()
	first, second := ownerZoneTrigger(t, nil), ownerZoneTrigger(t, nil)
	repo.triggers[first.ID], repo.triggers[second.ID] = first, second
	down := errors.New("temporal down")
	syncs := &recordedSyncs{fail: map[string]error{first.ID: down}}

	require.ErrorIs(t, NewTimezones(repo, repo, syncs).Reschedule(ctx, "user-1"), down)
	assert.Len(t, syncs.ids, 2)
	require.NoError(t, NewTimezones(repo, repo, nil).Reschedule(ctx, "user-1"))
}

// The payload names the zone the fire's schedule ran in, manual fires too, so
// a workflow can work out its local date.
func TestSchedulePayloadNamesTheResolvedZone(t *testing.T) {
	for _, tc := range []struct{ name, zone, setting, want string }{
		{"owner", "owner", "Asia/Tokyo", "Asia/Tokyo"},
		{"owner with no setting", "owner", "", "UTC"},
		{"explicit", "America/New_York", "Asia/Tokyo", "America/New_York"},
		{"empty", "", "Asia/Tokyo", "UTC"},
	} {
		for _, manual := range []bool{false, true} {
			repo := newFakeRepo()
			if tc.setting != "" {
				repo.zones["user-1"] = tc.setting
			}
			trigger := testTrigger(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) { cfg.Timezone = tc.zone })
			repo.triggers[trigger.ID] = trigger
			launcher := &fakeLauncher{}
			req := fireReq(trigger.ID)
			req.Manual = manual

			_, err := NewFirer(repo, launcher).Fire(context.Background(), req)
			require.NoError(t, err, tc.name)
			calls := launcher.snapshot()
			require.Len(t, calls, 1, tc.name)
			assert.Equal(t, tc.want, calls[0].Event.Payload["timezone"], "%s, manual %v", tc.name, manual)

			loc, err := time.LoadLocation(tc.want)
			require.NoError(t, err)
			require.NotNil(t, calls[0].Spec.Title)
			assert.Contains(t, *calls[0].Spec.Title, req.ScheduledAt.In(loc).Format("2006-01-02 15:04 MST"), tc.name)

			var cfg core.ScheduleConfig
			require.NoError(t, json.Unmarshal(trigger.Config, &cfg))
			assert.Equal(t, tc.zone, cfg.Timezone, "the stored config is never rewritten")
		}
	}
}

// A fire retried after its launch was recorded keeps the zone it launched in,
// so the run it resumes is titled and told the same, whatever its owner's
// setting says now.
func TestResumedFireKeepsItsZone(t *testing.T) {
	repo := newFakeRepo()
	repo.zones["user-1"] = "Europe/Berlin"
	trigger := ownerZoneTrigger(t, nil)
	repo.triggers[trigger.ID] = trigger
	req := fireReq(trigger.ID)
	_, err := repo.CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: "ev-1", TriggerID: &trigger.ID, UserID: trigger.UserID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: req.FireWorkflowID, Outcome: core.TriggerEventLaunched,
		Payload: map[string]any{"timezone": "Asia/Tokyo"},
	})
	require.NoError(t, err)
	launcher := &fakeLauncher{}

	_, err = NewFirer(repo, launcher).Fire(context.Background(), req)
	require.NoError(t, err)
	calls := launcher.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, "Asia/Tokyo", calls[0].Event.Payload["timezone"])
	require.NotNil(t, calls[0].Spec.Title)
	assert.Contains(t, *calls[0].Spec.Title, "JST")
	assert.Zero(t, repo.zoneReads)
}

// A declared trigger's `timezone: owner` is resolved the same way as an
// activation's own schedule, from the declaration as it is now.
func TestDeclaredOwnerScheduleFiresInTheOwnersZone(t *testing.T) {
	const declared = `name: standup
entry: done
triggers:
  - name: daily
    schedule: {cron: ["0 8 * * 1-5"], timezone: owner}
nodes:
  - id: done
    run: "true"
`
	repo := newFakeRepo()
	repo.zones["user-1"] = "Asia/Tokyo"
	trigger := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		name := "daily"
		tr.WorkflowTrigger, tr.Workflow, tr.Params = &name, "standup", nil
	})
	repo.triggers[trigger.ID] = trigger
	launcher := &fakeLauncher{}

	_, err := NewFirer(repo, launcher).WithWorkflows(yamlWorkflow{t: t, yaml: declared}).Fire(context.Background(), fireReq(trigger.ID))
	require.NoError(t, err)
	calls := launcher.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, "Asia/Tokyo", calls[0].Event.Payload["timezone"])
}

// Against the real stores and launcher: the zone is claimed once, only that
// person's `owner` schedules are moved, the stored config keeps the word and
// the recorded firing names the zone.
func TestRecordTimezoneAgainstTheRealStores(t *testing.T) {
	f := newFireFixture(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) { cfg.Timezone = triggerspec.OwnerTimezone })
	ctx := context.Background()
	syncs := &recordedSyncs{}
	zones := NewTimezones(store.NewSettingExtStore(f.repo.ORM()), store.NewTriggerExtStore(f.repo.ORM()), syncs)

	// No setting yet: the store's "not found" reads as UTC, not as a failure.
	before, err := resolveSchedule(ctx, NewStores(f.repo), f.trigger)
	require.NoError(t, err)
	assert.Equal(t, "UTC", before.Spec.TimeZoneName)

	require.NoError(t, zones.RecordTimezone(ctx, f.trigger.UserID, "Asia/Tokyo"))
	require.NoError(t, zones.RecordTimezone(ctx, f.trigger.UserID, "Europe/Berlin"))
	assert.Equal(t, []string{f.trigger.ID}, syncs.ids)

	stored, err := store.GetTrigger(ctx, f.repo.ORM(), f.trigger.ID)
	require.NoError(t, err)
	var cfg core.ScheduleConfig
	require.NoError(t, json.Unmarshal(stored.Config, &cfg))
	assert.Equal(t, "owner", cfg.Timezone)
	sched, err := resolveSchedule(ctx, NewStores(f.repo), stored)
	require.NoError(t, err)
	assert.Equal(t, "Asia/Tokyo", sched.Spec.TimeZoneName)

	out, err := f.firer.Fire(ctx, fireReq(f.trigger.ID))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, out.Reason)
	ev, err := store.GetTriggerEventByDedupe(ctx, f.repo.ORM(), core.TriggerEventKindSchedule, fireReq(f.trigger.ID).FireWorkflowID)
	require.NoError(t, err)
	assert.Equal(t, "Asia/Tokyo", ev.Payload["timezone"])
}
