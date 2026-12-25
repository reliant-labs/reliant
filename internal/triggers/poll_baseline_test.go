// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A polled trigger's first poll is its baseline, and anything that arrives
// before that poll is swallowed by it. So the syncer runs the poll at once
// whenever an enabled trigger has no cursor to resume from through its
// connection, and otherwise leaves it to the interval.

// memSchedules is enough of Temporal's Schedules for converge, in memory:
// each schedule's paused state, and each immediate poll asked of one.
type memSchedules struct {
	ScheduleClient
	mu     sync.Mutex
	paused map[string]bool
	polls  []string
}

type memSchedule struct {
	client.ScheduleHandle
	id string
	s  *memSchedules
}

func newMemSchedules() *memSchedules { return &memSchedules{paused: map[string]bool{}} }

func (s *memSchedules) Create(_ context.Context, o client.ScheduleOptions) (client.ScheduleHandle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused[o.ID] = o.Paused
	return &memSchedule{id: o.ID, s: s}, nil
}

func (s *memSchedules) GetHandle(_ context.Context, id string) client.ScheduleHandle {
	return &memSchedule{id: id, s: s}
}

func (s *memSchedules) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.polls...)
}

func (h *memSchedule) Describe(context.Context) (*client.ScheduleDescription, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	paused, ok := h.s.paused[h.id]
	if !ok {
		return nil, serviceerror.NewNotFound("schedule not found")
	}
	return &client.ScheduleDescription{Schedule: client.Schedule{State: &client.ScheduleState{Paused: paused}}}, nil
}

func (h *memSchedule) Update(ctx context.Context, o client.ScheduleUpdateOptions) error {
	desc, err := h.Describe(ctx)
	if err != nil {
		return err
	}
	upd, err := o.DoUpdate(client.ScheduleUpdateInput{Description: *desc})
	if err != nil {
		return err
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	h.s.paused[h.id] = upd.Schedule.State.Paused
	return nil
}

func (h *memSchedule) Trigger(context.Context, client.ScheduleTriggerOptions) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if _, ok := h.s.paused[h.id]; !ok {
		return serviceerror.NewNotFound("schedule not found")
	}
	h.s.polls = append(h.s.polls, h.id)
	return nil
}

func (h *memSchedule) Delete(context.Context) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	delete(h.s.paused, h.id)
	return nil
}

// mailboxPoller is a poller like Gmail's: its cursor is a position in one
// connection's account, and a resumed trigger starts from the present.
type mailboxPoller struct{ *scriptedPoller }

func (mailboxPoller) CursorPerConnection() bool { return true }
func (mailboxPoller) ResumesFromPresent() bool  { return true }

func TestSyncPollsAPolledTriggerAtOnceOnlyWithoutACursorToResumeFrom(t *testing.T) {
	cases := []struct {
		name string
		// reg is the stored registration; nil when none is.
		reg          *core.TriggerRegistration
		disabled     bool
		noConnection bool
		// perConnection is a poller like Gmail's (mailboxPoller); otherwise
		// one like reliant_cloud's, which declares neither.
		perConnection bool
		want          bool
	}{
		{name: "a new trigger takes its baseline at once", perConnection: true, want: true},
		{name: "a trigger whose baseline poll failed takes it at once", perConnection: true, want: true,
			reg: &core.TriggerRegistration{Status: core.TriggerRegistrationError, RegistrationID: "conn-1"}},
		{name: "a trigger with a cursor on its connection waits for its interval", perConnection: true,
			reg: &core.TriggerRegistration{Cursor: "7", RegistrationID: "conn-1"}},
		{name: "a cursor stored before its connection was recorded is resumed, not reset", perConnection: true,
			reg: &core.TriggerRegistration{Cursor: "7"}},
		{name: "a trigger moved to another mailbox takes a baseline there at once", perConnection: true, want: true,
			reg: &core.TriggerRegistration{Cursor: "7", RegistrationID: "conn-0"}},
		{name: "a cursor that is not per connection is kept across a move",
			reg: &core.TriggerRegistration{Cursor: "7", RegistrationID: "conn-0"}},
		{name: "a paused trigger that resumes from the present is polled once, to forget its cursor", perConnection: true, disabled: true, want: true,
			reg: &core.TriggerRegistration{Cursor: "7", RegistrationID: "conn-1"}},
		// A poll may still be running (a baseline, with no registration or no
		// cursor saved yet): only a poll behind it can forget what it saves.
		{name: "a paused trigger that resumes from the present is polled behind a running baseline", perConnection: true, disabled: true, want: true},
		{name: "a paused trigger that resumes from the present is polled even with no cursor saved yet", perConnection: true, disabled: true, want: true,
			reg: &core.TriggerRegistration{RegistrationID: "conn-1"}},
		{name: "a paused trigger that resumes from its cursor is not polled before its first poll", disabled: true},
		{name: "a paused trigger that resumes from its cursor keeps it", disabled: true,
			reg: &core.TriggerRegistration{Cursor: "7", RegistrationID: "conn-1"}},
		{name: "a trigger whose connection was deleted is not polled", perConnection: true, noConnection: true},
	}
	for _, path := range []string{"creating its schedule", "resuming its paused schedule"} {
		for _, tc := range cases {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				repo := &pollRepo{fakeRepo: newFakeRepo(), regs: map[string]*core.TriggerRegistration{}}
				trigger := pollTrigger(t)
				trigger.Enabled = !tc.disabled
				if tc.noConnection {
					trigger.ConnectionID = nil
				}
				repo.triggers[trigger.ID] = trigger
				if tc.reg != nil {
					reg := *tc.reg
					reg.TriggerID = trigger.ID
					repo.regs[trigger.ID] = &reg
				}
				var poller Poller = &scriptedPoller{}
				if tc.perConnection {
					poller = mailboxPoller{&scriptedPoller{}}
				}
				schedules := newMemSchedules()
				if path == "resuming its paused schedule" {
					schedules.paused[ScheduleID(trigger.ID)] = true
				}
				s := NewSyncer(schedules, repo, "q").WithPollers(fakePollers{"feed": poller}, repo)

				require.NoError(t, s.Sync(context.Background(), trigger.ID))
				assert.Equal(t, tc.disabled, schedules.paused[ScheduleID(trigger.ID)], "paused exactly when disabled")
				if tc.want {
					assert.Equal(t, []string{ScheduleID(trigger.ID)}, schedules.asked(), "polled at once")
				} else {
					assert.Empty(t, schedules.asked(), "left to the interval")
				}
			})
		}
	}
}

// Without a place to read cursors from, the syncer converges schedules as
// before and polls nothing at once.
func TestSyncWithoutPollStateOnlyConvergesTheSchedule(t *testing.T) {
	repo := newFakeRepo()
	trigger := pollTrigger(t)
	repo.triggers[trigger.ID] = trigger
	schedules := newMemSchedules()
	s := NewSyncer(schedules, repo, "q").WithPollers(fakePollers{"feed": &scriptedPoller{}}, nil)
	require.NoError(t, s.Sync(context.Background(), trigger.ID))
	assert.Contains(t, schedules.paused, ScheduleID(trigger.ID))
	assert.Empty(t, schedules.asked())
}

// polledTriggerOnTemporal is a polled trigger with a day-long interval on the
// dev server's schedules, so any action it takes in a test is one Sync asked
// for, never its interval.
func polledTriggerOnTemporal(t *testing.T, poller Poller) (*Syncer, *pollRepo, *core.Trigger) {
	t.Helper()
	c := temporalForTest(t)
	repo := &pollRepo{fakeRepo: newFakeRepo(), regs: map[string]*core.TriggerRegistration{}}
	trigger := pollTrigger(t)
	raw, err := json.Marshal(core.IntegrationConfig{Integration: "feed", Events: []string{"*"}, PollInterval: "24h"})
	require.NoError(t, err)
	trigger.Config = raw
	repo.triggers[trigger.ID] = trigger
	s := NewSyncer(c.ScheduleClient(), repo, "triggers-test-queue").
		WithPollers(fakePollers{"feed": poller}, repo)
	cleanupSchedule(t, s, trigger.ID)
	return s, repo, trigger
}

// pollsTaken waits until the trigger's schedule has taken want actions, each
// a run of the poll workflow, and fails if it takes more.
func pollsTaken(t *testing.T, s *Syncer, triggerID string, want int) {
	t.Helper()
	var desc *client.ScheduleDescription
	testkit.Eventually(t, "the schedule takes its immediate poll", func() bool {
		var err error
		desc, err = s.schedules.GetHandle(context.Background(), ScheduleID(triggerID)).Describe(context.Background())
		require.NoError(t, err)
		return desc.Info.NumActions >= want
	})
	assert.Equal(t, want, desc.Info.NumActions)
	for _, a := range desc.Info.RecentActions {
		require.NotNil(t, a.StartWorkflowResult)
		assert.True(t, strings.HasPrefix(a.StartWorkflowResult.WorkflowID, PollWorkflowID(triggerID)), a.StartWorkflowResult.WorkflowID)
	}
}

// Against Temporal itself: a new polled trigger's schedule runs its first
// poll now, not a day from now.
func TestSyncOfANewPolledTriggerRunsItsBaselinePollAtOnce(t *testing.T) {
	s, _, trigger := polledTriggerOnTemporal(t, mailboxPoller{&scriptedPoller{}})
	require.NoError(t, s.Sync(context.Background(), trigger.ID))
	pollsTaken(t, s, trigger.ID, 1)
}

// Against Temporal itself: a trigger created paused takes no poll, and
// resuming it runs its baseline poll now. The poller is one that resumes from
// its cursor: one like Gmail's is polled once on a pause too (see below),
// and with no worker here that poll would stay running ahead of the
// baseline. The Gmail end-to-end test resumes a trigger created paused.
func TestSyncOfAResumedPolledTriggerRunsItsBaselinePollAtOnce(t *testing.T) {
	s, repo, trigger := polledTriggerOnTemporal(t, &scriptedPoller{})
	ctx := context.Background()
	repo.triggers[trigger.ID].Enabled = false
	require.NoError(t, s.Sync(ctx, trigger.ID))
	desc, err := s.schedules.GetHandle(ctx, ScheduleID(trigger.ID)).Describe(ctx)
	require.NoError(t, err)
	require.True(t, desc.Schedule.State.Paused)
	assert.Zero(t, desc.Info.NumActions, "a paused trigger is not polled")

	repo.triggers[trigger.ID].Enabled = true
	require.NoError(t, s.Sync(ctx, trigger.ID))
	pollsTaken(t, s, trigger.ID, 1)
}

// Against Temporal itself: pausing a trigger that resumes from the present
// runs one poll although its schedule is paused, so the poll can forget the
// cursor; no other poll runs while it is paused.
func TestSyncOfAPausedPolledTriggerRunsOnePollToForgetItsCursor(t *testing.T) {
	s, repo, trigger := polledTriggerOnTemporal(t, mailboxPoller{&scriptedPoller{}})
	ctx := context.Background()
	repo.regs[trigger.ID] = &core.TriggerRegistration{TriggerID: trigger.ID, Cursor: "7", RegistrationID: "conn-1"}
	require.NoError(t, s.Sync(ctx, trigger.ID))
	desc, err := s.schedules.GetHandle(ctx, ScheduleID(trigger.ID)).Describe(ctx)
	require.NoError(t, err)
	assert.Zero(t, desc.Info.NumActions, "a trigger with a cursor waits for its interval")

	repo.triggers[trigger.ID].Enabled = false
	require.NoError(t, s.Sync(ctx, trigger.ID))
	pollsTaken(t, s, trigger.ID, 1)
	desc, err = s.schedules.GetHandle(ctx, ScheduleID(trigger.ID)).Describe(ctx)
	require.NoError(t, err)
	assert.True(t, desc.Schedule.State.Paused)
}
