// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
)

// triggeringSchedules records each immediate action asked of a schedule.
type triggeringSchedules struct {
	ScheduleClient
	asked []string
	opts  []client.ScheduleTriggerOptions
	err   error
}

type triggeringHandle struct {
	client.ScheduleHandle
	id string
	s  *triggeringSchedules
}

func (s *triggeringSchedules) GetHandle(_ context.Context, id string) client.ScheduleHandle {
	return &triggeringHandle{id: id, s: s}
}

func (h *triggeringHandle) Trigger(_ context.Context, opts client.ScheduleTriggerOptions) error {
	h.s.asked = append(h.s.asked, h.id)
	h.s.opts = append(h.s.opts, opts)
	return h.s.err
}

// PollNow runs the trigger's own poll schedule once now, buffered behind a
// poll already running, so the one that follows sees what it missed.
func TestPollNowTriggersThePollScheduleBufferingOne(t *testing.T) {
	s := &triggeringSchedules{}
	syncer := NewSyncer(s, nil, "")
	require.NoError(t, syncer.PollNow(context.Background(), "trg-1"))
	assert.Equal(t, []string{ScheduleID("trg-1")}, s.asked)
	assert.Equal(t, enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE, s.opts[0].Overlap)

	s.err = errors.New("schedule not found")
	err := syncer.PollNow(context.Background(), "trg-2")
	require.ErrorContains(t, err, "poll trigger trg-2 now")
}
