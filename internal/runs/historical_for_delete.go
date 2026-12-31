// Copyright (c) 2026 Reliant Labs
package runs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.temporal.io/api/workflowservice/v1"
)

// TemporalWorkflowLister is the SDK's paginated visibility read. Keep it
// separate from TemporalClient so ordinary lifecycle readers need only describe.
type TemporalWorkflowLister interface {
	ListWorkflow(context.Context, *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
}

// OpenHistoricalForDelete discovers still-open executions among old terminal
// rows. Visibility is eventually consistent: callers must still check recent,
// unstamped and live rows directly and repeat discovery before purging.
// Closed history costs one RPC per bounded batch, not one terminate/describe
// pair per row. The caller directly terminates and verifies every returned id.
func (s *Service) OpenHistoricalForDelete(ctx context.Context, ids []string) ([]string, error) {
	lister, ok := s.temporal.(TemporalWorkflowLister)
	if !ok {
		return nil, errors.New("temporal client cannot discover historical executions")
	}
	const batchSize = 100
	var open []string
	for start := 0; start < len(ids); start += batchSize {
		batch := ids[start:min(start+batchSize, len(ids))]
		quoted := make([]string, len(batch))
		for i, id := range batch {
			quoted[i] = "'" + strings.ReplaceAll(id, "'", "''") + "'"
		}
		request := &workflowservice.ListWorkflowExecutionsRequest{
			PageSize: batchSize,
			Query:    "ExecutionStatus = 'Running' AND WorkflowId IN (" + strings.Join(quoted, ",") + ")",
		}
		for {
			response, err := lister.ListWorkflow(ctx, request)
			if err != nil {
				return nil, fmt.Errorf("discover historical executions: %w", err)
			}
			if response == nil {
				return nil, errors.New("temporal returned no historical execution response")
			}
			for _, execution := range response.Executions {
				open = append(open, execution.GetExecution().GetWorkflowId())
			}
			if len(response.NextPageToken) == 0 {
				break
			}
			request.NextPageToken = response.NextPageToken
		}
	}
	return open, nil
}
