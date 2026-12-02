// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// TestCrmConnector renders a made-up sample row of every kind with a
// mapping. A person's act.
func (s *Service) TestCrmConnector(ctx context.Context, req *connect.Request[pb.TestCrmConnectorRequest]) (*connect.Response[pb.TestCrmConnectorResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.TestCrmConnector(ctx, a, gtmsvc.TestCrmConnectorInput{MappingJSON: m.GetMappingJson(), InstructionsMD: m.GetInstructionsMd()})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.TestCrmConnectorResponse{MappingError: res.MappingError, Results: make([]*pb.GtmCrmTestResult, 0, len(res.Results))}
	for _, r := range res.Results {
		rendered := r.Rendered
		out.Results = append(out.Results, &pb.GtmCrmTestResult{
			Kind: enumOut[pb.GtmCrmOutboxKind](r.Kind, pb.GtmCrmOutboxKind_value), PayloadJson: string(r.Payload), Rendered: crmRenderedOut(&rendered),
		})
	}
	return connect.NewResponse(out), nil
}
