// Copyright (c) 2027 Reliant Labs
package temporal

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
)

func TestStopsAsked(t *testing.T) {
	t.Parallel()
	signal := func(name string) *historypb.HistoryEvent {
		return &historypb.HistoryEvent{
			EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionSignaledEventAttributes{
				WorkflowExecutionSignaledEventAttributes: &historypb.WorkflowExecutionSignaledEventAttributes{SignalName: name},
			},
		}
	}
	event := func(kind enums.EventType) *historypb.HistoryEvent { return &historypb.HistoryEvent{EventType: kind} }
	pause, resume := signal(signalPause), signal(signalResume)
	started := event(enums.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED)

	for name, tc := range map[string]struct {
		history []*historypb.HistoryEvent
		want    StopRequests
	}{
		"nothing asked":          {[]*historypb.HistoryEvent{started, signal("machine_wait")}, StopRequests{}},
		"paused":                 {[]*historypb.HistoryEvent{started, pause}, StopRequests{Paused: true}},
		"paused twice":           {[]*historypb.HistoryEvent{started, pause, pause}, StopRequests{Paused: true}},
		"paused and resumed":     {[]*historypb.HistoryEvent{started, pause, resume}, StopRequests{}},
		"paused again after all": {[]*historypb.HistoryEvent{started, pause, resume, pause}, StopRequests{Paused: true}},
		"and resumed again":      {[]*historypb.HistoryEvent{started, pause, resume, pause, resume}, StopRequests{}},
		"asked to cancel":        {[]*historypb.HistoryEvent{started, event(enums.EVENT_TYPE_WORKFLOW_EXECUTION_CANCEL_REQUESTED)}, StopRequests{Cancelled: true}},
		"terminated":             {[]*historypb.HistoryEvent{started, pause, event(enums.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED)}, StopRequests{Paused: true, Cancelled: true}},
	} {
		got, err := StopsAsked(context.Background(), &events{list: tc.history}, "wf", "run")
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}

	unreachable := errors.New("unreachable")
	_, err := StopsAsked(context.Background(), &events{list: []*historypb.HistoryEvent{pause}, err: unreachable}, "wf", "run")
	assert.ErrorIs(t, err, unreachable)
}
