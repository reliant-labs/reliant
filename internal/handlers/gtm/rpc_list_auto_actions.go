// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListAutoActions lists what the rules did.
func (s *Service) ListAutoActions(ctx context.Context, req *connect.Request[pb.ListAutoActionsRequest]) (*connect.Response[pb.ListAutoActionsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListAutoActions(ctx, a, gtmsvc.ListAutoActionsInput{Days: int(m.GetDays())})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListAutoActionsResponse{Truncated: res.Truncated, Actions: make([]*pb.GtmAutoAction, 0, len(res.Actions))}
	for _, x := range res.Actions {
		out.Actions = append(out.Actions, autoActionOut(x))
	}
	return connect.NewResponse(out), nil
}
