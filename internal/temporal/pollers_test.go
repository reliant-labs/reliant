// Copyright (c) 2025 Reliant Labs
package temporal_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/reliant/internal/temporal"
)

type describer struct {
	pollers []*taskqueuepb.PollerInfo
	err     error
}

func (d describer) DescribeTaskQueue(context.Context, string, enums.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
	if d.err != nil {
		return nil, d.err
	}
	return &workflowservice.DescribeTaskQueueResponse{Pollers: d.pollers}, nil
}

// A poller counts only while its last poll is within PollerRecencyWindow:
// Temporal keeps listing a dead worker for minutes.
func TestHasActivePoller(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	at := func(ago time.Duration) *taskqueuepb.PollerInfo {
		return &taskqueuepb.PollerInfo{LastAccessTime: timestamppb.New(now.Add(-ago))}
	}
	tests := []struct {
		name    string
		d       describer
		want    bool
		wantErr bool
	}{
		{name: "no pollers", d: describer{}},
		{name: "a recent poller", d: describer{pollers: []*taskqueuepb.PollerInfo{at(30 * time.Second)}}, want: true},
		{name: "only stale pollers", d: describer{pollers: []*taskqueuepb.PollerInfo{at(temporal.PollerRecencyWindow + time.Second), at(5 * time.Minute)}}},
		{name: "a stale and a recent poller", d: describer{pollers: []*taskqueuepb.PollerInfo{at(5 * time.Minute), at(time.Second)}}, want: true},
		{name: "describe fails", d: describer{err: errors.New("unavailable")}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := temporal.HasActivePoller(context.Background(), tt.d, "reliant-workflows", enums.TASK_QUEUE_TYPE_WORKFLOW, now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("HasActivePoller = %v, want %v", got, tt.want)
			}
		})
	}
}
