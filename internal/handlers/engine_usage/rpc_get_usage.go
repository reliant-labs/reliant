package engine_usage

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/engineusage"
)

// GetUsage reads one page of the caller's org's Engine usage. The org is
// never the request's: engineusage resolves it from the caller and refuses
// one without billing:read there.
func (s *Service) GetUsage(
	ctx context.Context,
	req *connect.Request[pb.GetUsageRequest],
) (*connect.Response[pb.GetUsageResponse], error) {
	dims, err := groupBy(req.Msg.GetGroupBy())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	page, err := s.deps.Usage.GetUsage(ctx, engineusage.Query{
		GroupBy:   dims,
		Start:     timeOf(req.Msg.GetStartTime()),
		End:       timeOf(req.Msg.GetEndTime()),
		PageSize:  int(req.Msg.GetPageSize()),
		PageToken: req.Msg.GetPageToken(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	rows := make([]*pb.UsageRow, len(page.Rows))
	for i, r := range page.Rows {
		rows[i] = &pb.UsageRow{
			EndUser:                   r.EndUserID,
			Workflow:                  r.Workflow,
			RunId:                     r.RunID,
			Model:                     r.Model,
			Day:                       r.Day,
			EngineAppId:               r.EngineAppID,
			LlmCostUsdNanos:           r.LLMCostUSDNanos,
			LlmCalls:                  r.LLMCalls,
			InputTokens:               r.InputTokens,
			OutputTokens:              r.OutputTokens,
			NodeExecutions:            r.NodeExecutions,
			NodeExecutionCostUsdNanos: r.NodeExecutionCostUSDNanos,
			TotalCostUsdNanos:         r.TotalCostUSDNanos,
		}
	}
	return connect.NewResponse(&pb.GetUsageResponse{Rows: rows, NextPageToken: page.NextPageToken}), nil
}
