// Copyright (c) 2026 Reliant Labs
package temporal

import (
	"context"
	"errors"
	"fmt"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
)

// ErrNoStartEvent is returned for a run whose history does not begin with its
// start event.
var ErrNoStartEvent = errors.New("temporal: the history does not begin with the run's start event")

// HistoryReader reads a run's history. client.Client satisfies it.
type HistoryReader interface {
	GetWorkflowHistory(ctx context.Context, workflowID, runID string, isLongPoll bool, filterType enums.HistoryEventFilterType) client.HistoryEventIterator
}

// StartInput reads the input the execution runID of workflowID was started
// with ("" is the current one) from the first event of its history. Nothing is
// replayed, so it is cheap for a closed run too.
func StartInput(ctx context.Context, reader HistoryReader, workflowID, runID string) (*commonpb.Payloads, error) {
	iter := reader.GetWorkflowHistory(ctx, workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	if !iter.HasNext() {
		return nil, fmt.Errorf("%s run %s is empty: %w", workflowID, runID, ErrNoStartEvent)
	}
	ev, err := iter.Next()
	if err != nil {
		return nil, fmt.Errorf("read the start of %s run %s: %w", workflowID, runID, err)
	}
	started := ev.GetWorkflowExecutionStartedEventAttributes()
	if started == nil {
		return nil, fmt.Errorf("%s run %s begins with %s: %w", workflowID, runID, ev.GetEventType(), ErrNoStartEvent)
	}
	return started.GetInput(), nil
}
