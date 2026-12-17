// Copyright (c) 2025 Reliant Labs
package temporal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

// PollerRecencyWindow bounds how old a poller's LastAccessTime may be to
// still count as active. Temporal's DescribeTaskQueue keeps poller history
// for ~5 minutes after the last poll, so a dead worker is still listed for a
// while; a live worker long-polls at least once a minute, so 2 minutes
// comfortably covers a live worker while aging out a dead one sooner.
const PollerRecencyWindow = 2 * time.Minute

// TaskQueueDescriber is the one Temporal read HasActivePoller needs. A
// client.Client satisfies it.
type TaskQueueDescriber interface {
	DescribeTaskQueue(ctx context.Context, taskQueue string, taskQueueType enums.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error)
}

// HasActivePoller reports whether taskQueue has at least one poller of
// taskQueueType that polled within PollerRecencyWindow of now: a worker that
// is serving the queue, not one Temporal still lists after it died.
func HasActivePoller(ctx context.Context, c TaskQueueDescriber, taskQueue string, taskQueueType enums.TaskQueueType, now time.Time) (bool, error) {
	resp, err := c.DescribeTaskQueue(ctx, taskQueue, taskQueueType)
	if err != nil {
		return false, fmt.Errorf("DescribeTaskQueue(%s, %s): %w", taskQueue, taskQueueType, err)
	}
	cutoff := now.Add(-PollerRecencyWindow)
	for _, p := range resp.GetPollers() {
		if p.GetLastAccessTime().AsTime().After(cutoff) {
			return true, nil
		}
	}
	return false, nil
}

// QueueHealthChecker is what TaskQueueServed asks Temporal. A client.Client
// satisfies it.
type QueueHealthChecker interface {
	TaskQueueDescriber
	CheckHealth(ctx context.Context, request *client.CheckHealthRequest) (*client.CheckHealthResponse, error)
}

// ErrNoActivePoller is TaskQueueServed's answer for a queue no live worker
// polls.
var ErrNoActivePoller = errors.New("no worker polled the task queue recently")

// TaskQueueServed returns nil when work put on taskQueue now would run: the
// Temporal frontend answers its health check, and a worker polled the queue
// for both workflow and activity tasks within PollerRecencyWindow of now
// (DescribeTaskQueue also proves the namespace and the matching service). The
// error says which part failed, for a log line; it is not for a caller
// outside the process.
func TaskQueueServed(ctx context.Context, c QueueHealthChecker, taskQueue string, now time.Time) error {
	if _, err := c.CheckHealth(ctx, &client.CheckHealthRequest{}); err != nil {
		return fmt.Errorf("temporal health check: %w", err)
	}
	for _, t := range []enums.TaskQueueType{enums.TASK_QUEUE_TYPE_WORKFLOW, enums.TASK_QUEUE_TYPE_ACTIVITY} {
		active, err := HasActivePoller(ctx, c, taskQueue, t, now)
		if err != nil {
			return err
		}
		if !active {
			return fmt.Errorf("%s %s: %w", taskQueue, t, ErrNoActivePoller)
		}
	}
	return nil
}
