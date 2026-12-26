// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// An activation's own schedule is what every consumer of a schedule reads; the
// declaration's config stays beside it.
func TestOwnScheduleReplacesTheDeclaredOne(t *testing.T) {
	trigger := testTrigger(t, func(_ *core.Trigger, cfg *core.ScheduleConfig) {
		cfg.Interval, cfg.Overlap, cfg.CatchupWindow = "1h", core.ScheduleOverlapAllow, "30m"
	})
	trigger.OwnSchedule = &core.OwnSchedule{Cron: []string{"0 7 * * 1"}, Timezone: "Europe/London"}

	sched, err := resolveSchedule(context.Background(), newFakeRepo(), trigger)
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, sched.Spec.CronExpressions)
	assert.Empty(t, sched.Spec.Intervals, "the declared interval is replaced with the times")
	assert.Equal(t, "Europe/London", sched.Spec.TimeZoneName)
	assert.Equal(t, core.ScheduleOverlapAllow, sched.Overlap, "overlap stays the declaration's")
	assert.Equal(t, "30m0s", sched.CatchupWindow.String())

	wire, err := ToProto(trigger, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"0 7 * * 1"}, wire.GetSchedule().GetCron())
	assert.Equal(t, "Europe/London", wire.GetSchedule().GetTimezone())
	assert.Equal(t, []string{"0 7 * * 1"}, wire.GetOwnSchedule().GetCron())
	assert.Equal(t, []string{"0 9 * * *"}, wire.GetDeclaredSchedule().GetCron())
	assert.Equal(t, "1h", wire.GetDeclaredSchedule().GetInterval())
}

// A change of the owner's time zone moves an own schedule in "owner" and
// leaves one in a named zone where it is, whatever the declaration says.
func TestOwnerZoneChangeMovesAnOwnOwnerSchedule(t *testing.T) {
	ctx := context.Background()
	repo := newFakeRepo()
	following := testTrigger(t, func(tr *core.Trigger, cfg *core.ScheduleConfig) { cfg.Timezone = "UTC" })
	following.OwnSchedule = &core.OwnSchedule{Cron: []string{"0 7 * * *"}, Timezone: triggerspec.OwnerTimezone}
	pinned := ownerZoneTrigger(t, nil)
	pinned.OwnSchedule = &core.OwnSchedule{Cron: []string{"0 7 * * *"}, Timezone: "Asia/Tokyo"}
	repo.triggers[following.ID], repo.triggers[pinned.ID] = following, pinned
	syncs := &recordedSyncs{}

	require.NoError(t, NewTimezones(repo, repo, syncs).RecordTimezone(ctx, "user-1", "Europe/Berlin"))

	assert.Equal(t, []string{following.ID}, syncs.ids)
	for trigger, zone := range map[*core.Trigger]string{following: "Europe/Berlin", pinned: "Asia/Tokyo"} {
		sched, err := resolveSchedule(ctx, repo, trigger)
		require.NoError(t, err)
		assert.Equal(t, zone, sched.Spec.TimeZoneName)
	}
}

// The column the own schedule is stored in is new, so "owner" is stored as
// written: no older reader parses it.
func TestOwnScheduleKeepsTheOwnerZone(t *testing.T) {
	raw, err := json.Marshal(core.OwnSchedule{Cron: []string{"0 7 * * *"}, Timezone: triggerspec.OwnerTimezone})
	require.NoError(t, err)
	assert.JSONEq(t, `{"cron":["0 7 * * *"],"timezone":"owner"}`, string(raw))
}
