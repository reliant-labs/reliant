// Copyright (c) 2026 Reliant Labs
package runs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
)

type historicalTemporal struct {
	TemporalClient
	list func(*workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
}

func (c historicalTemporal) ListWorkflow(_ context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	return c.list(req)
}

func TestOpenHistoricalForDelete(t *testing.T) {
	t.Run("bounded queries and every page", func(t *testing.T) {
		ids := make([]string, 201)
		for i := range ids {
			ids[i] = fmt.Sprintf("history-%03d", i)
		}
		ids[0] = "quoted'id"
		calls := 0
		client := historicalTemporal{list: func(req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
			calls++
			require.EqualValues(t, 100, req.PageSize)
			require.Contains(t, req.Query, "ExecutionStatus = 'Running'")
			switch calls {
			case 1:
				require.Contains(t, req.Query, "'quoted''id'")
				require.Contains(t, req.Query, "'history-099'")
				require.NotContains(t, req.Query, "'history-100'")
				return &workflowservice.ListWorkflowExecutionsResponse{NextPageToken: []byte("next")}, nil
			case 2:
				require.Equal(t, []byte("next"), req.NextPageToken)
				return &workflowservice.ListWorkflowExecutionsResponse{Executions: []*workflowpb.WorkflowExecutionInfo{{
					Execution: &commonpb.WorkflowExecution{WorkflowId: ids[1]},
				}}}, nil
			case 3:
				require.Empty(t, req.NextPageToken)
				require.Contains(t, req.Query, "'history-100'")
				require.Contains(t, req.Query, "'history-199'")
				require.NotContains(t, req.Query, "'history-200'")
			case 4:
				require.Empty(t, req.NextPageToken)
				require.Contains(t, req.Query, "'history-200'")
			default:
				t.Fatal("unexpected visibility call")
			}
			return &workflowservice.ListWorkflowExecutionsResponse{}, nil
		}}
		s := &Service{temporal: client}
		open, err := s.OpenHistoricalForDelete(t.Context(), ids)
		require.NoError(t, err)
		require.Equal(t, []string{ids[1]}, open)
		require.Equal(t, 4, calls)
	})
	t.Run("discovery failure refuses closure", func(t *testing.T) {
		unavailable := errors.New("visibility unavailable")
		s := &Service{temporal: historicalTemporal{list: func(*workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
			return nil, unavailable
		}}}
		_, err := s.OpenHistoricalForDelete(t.Context(), []string{"old"})
		require.ErrorIs(t, err, unavailable)
	})
}
