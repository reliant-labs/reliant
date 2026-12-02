// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListAccounts lists the org's accounts, each flagged suppressed when its
// domain is on the suppression list.
func (s *Service) ListAccounts(ctx context.Context, req *connect.Request[pb.ListAccountsRequest]) (*connect.Response[pb.ListAccountsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListAccounts(ctx, a, gtmsvc.ListAccountsInput{Query: m.GetQ(), PageSize: int(m.GetPageSize()), PageToken: m.GetPageToken()})
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmAccount, 0, len(res.Accounts))
	for _, acct := range res.Accounts {
		out = append(out, accountOut(acct))
	}
	return connect.NewResponse(&pb.ListAccountsResponse{Accounts: out, NextPageToken: res.NextPageToken}), nil
}
