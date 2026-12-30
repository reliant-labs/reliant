// Copyright (c) 2026 Reliant Labs
package temporal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// events is a history: its events, then err if there is one.
type events struct {
	list []*historypb.HistoryEvent
	err  error
	read int
}

func (e *events) GetWorkflowHistory(context.Context, string, string, bool, enums.HistoryEventFilterType) client.HistoryEventIterator {
	return e
}
func (e *events) HasNext() bool { return e.read < len(e.list) || e.err != nil }
func (e *events) Next() (*historypb.HistoryEvent, error) {
	if e.read == len(e.list) {
		return nil, e.err
	}
	e.read++
	return e.list[e.read-1], nil
}

func TestStartInput(t *testing.T) {
	t.Parallel()
	input, err := NewFlexibleDataConverter().ToPayloads("the input")
	require.NoError(t, err)
	at := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	started := &historypb.HistoryEvent{
		EventTime: timestamppb.New(at),
		EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{Input: input},
		},
	}
	other := &historypb.HistoryEvent{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED}

	history := &events{list: []*historypb.HistoryEvent{started, other}}
	got, err := StartInput(context.Background(), history, "wf", "")
	require.NoError(t, err)
	assert.Equal(t, input, got)
	assert.Equal(t, 1, history.read, "only the first event is read")

	got, startedAt, err := Start(context.Background(), &events{list: []*historypb.HistoryEvent{started}}, "wf", "")
	require.NoError(t, err)
	assert.Equal(t, input, got)
	assert.Equal(t, at, startedAt)
	started.EventTime = nil
	_, startedAt, err = Start(context.Background(), &events{list: []*historypb.HistoryEvent{started}}, "wf", "")
	require.NoError(t, err)
	assert.True(t, startedAt.IsZero(), "a history that does not say when")

	for name, history := range map[string]*events{"empty": {}, "begins later": {list: []*historypb.HistoryEvent{other}}} {
		_, err := StartInput(context.Background(), history, "wf", "")
		assert.ErrorIs(t, err, ErrNoStartEvent, name)
	}
	unreachable := errors.New("unreachable")
	_, err = StartInput(context.Background(), &events{err: unreachable}, "wf", "")
	assert.ErrorIs(t, err, unreachable)
	assert.NotErrorIs(t, err, ErrNoStartEvent)
}
