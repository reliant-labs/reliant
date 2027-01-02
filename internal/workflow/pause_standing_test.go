// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
)

func TestLatestPauseStanding(t *testing.T) {
	t.Parallel()
	started := makeEvent(1, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED)
	task := makeEvent(2, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED)
	pause, resume, other := signaled(3, SignalPause), signaled(4, SignalResume), signaled(5, "thread_wake")

	for name, tc := range map[string]struct {
		forward []*historypb.HistoryEvent
		want    PauseStanding
	}{
		"no signal":                        {[]*historypb.HistoryEvent{started, task}, NoPauseStands},
		"only other signals":               {[]*historypb.HistoryEvent{started, other, task}, NoPauseStands},
		"paused":                           {[]*historypb.HistoryEvent{started, pause}, PauseStands},
		"paused, and another signal since": {[]*historypb.HistoryEvent{started, pause, other, task, task, task}, PauseStands},
		"paused and resumed":               {[]*historypb.HistoryEvent{started, pause, resume, task}, NoPauseStands},
		"paused again after a resume":      {[]*historypb.HistoryEvent{started, pause, resume, task, pause, task}, PauseStands},
		"resumed, and paused long before":  {[]*historypb.HistoryEvent{started, pause, task, task, task, resume, task, task, task}, NoPauseStands},
		"closed, its last signal a pause":  {[]*historypb.HistoryEvent{started, pause, makeEvent(9, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED)}, PauseUnknown},
		"closed, its last signal a resume": {[]*historypb.HistoryEvent{started, resume, makeEvent(9, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED)}, PauseUnknown},
		"a successor started in its place": {[]*historypb.HistoryEvent{started, makeEvent(9, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_CONTINUED_AS_NEW)}, PauseUnknown},
		"a history without a single event": {nil, PauseUnknown},
	} {
		for _, pageSize := range []int{1, 2, 100} {
			got, err := LatestPauseStanding(context.Background(), &reverseHistoryReader{forward: tc.forward, pageSize: pageSize}, "default", "wf-1")
			assert.Equal(t, tc.want, got, "%s, pages of %d", name, pageSize)
			assert.Equal(t, tc.want == PauseUnknown, err != nil, "%s, pages of %d: %v", name, pageSize, err)
		}
	}
}

// It stops at the signal it looks for, and gives up after a bounded number of
// events without calling that "no pause".
func TestLatestPauseStanding_ReadsNoMoreThanItNeeds(t *testing.T) {
	t.Parallel()
	task := makeEvent(2, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED)
	near := &reverseHistoryReader{pageSize: 2, forward: []*historypb.HistoryEvent{task, task, task, task, signaled(3, SignalPause), task}}
	got, err := LatestPauseStanding(context.Background(), near, "default", "wf-1")
	require.NoError(t, err)
	assert.Equal(t, PauseStands, got)
	assert.Equal(t, 1, near.calls)

	endless := &endlessHistory{}
	got, err = LatestPauseStanding(context.Background(), endless, "default", "wf-1")
	assert.Equal(t, PauseUnknown, got)
	require.ErrorIs(t, err, errStandingUnknown)
	assert.Equal(t, standingScanLimit/standingPageSize, endless.calls)

	got, err = LatestPauseStanding(context.Background(), failingReverseReader{}, "default", "wf-1")
	assert.Equal(t, PauseUnknown, got)
	assert.Error(t, err)
}

// endlessHistory serves full pages without a signal, each with a next one.
type endlessHistory struct{ calls int }

func (r *endlessHistory) GetWorkflowExecutionHistoryReverse(
	_ context.Context, req *workflowservice.GetWorkflowExecutionHistoryReverseRequest, _ ...grpc.CallOption,
) (*workflowservice.GetWorkflowExecutionHistoryReverseResponse, error) {
	r.calls++
	page := make([]*historypb.HistoryEvent, req.GetMaximumPageSize())
	for i := range page {
		page[i] = makeEvent(2, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED)
	}
	return &workflowservice.GetWorkflowExecutionHistoryReverseResponse{
		History: &historypb.History{Events: page}, NextPageToken: []byte{1},
	}, nil
}
