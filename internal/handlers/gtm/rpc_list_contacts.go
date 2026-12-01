// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListContacts lists the org's contacts, each flagged suppressed when
// computed so; naming a campaign lists its contacts with their status there.
func (s *Service) ListContacts(ctx context.Context, req *connect.Request[pb.ListContactsRequest]) (*connect.Response[pb.ListContactsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListContacts(ctx, a, gtmsvc.ListContactsInput{
		CampaignID: m.GetCampaignId(), Status: enumIn[gtmsvc.ProspectStatus](m.GetStatus()), Segment: m.Segment,
		Query: m.GetQ(), AccountID: m.GetAccountId(), SourceRef: m.GetSourceRef(),
		PageSize: int(m.GetPageSize()), PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmContact, 0, len(res.Contacts))
	for _, c := range res.Contacts {
		out = append(out, contactOut(c))
	}
	return connect.NewResponse(&pb.ListContactsResponse{Contacts: out, NextPageToken: res.NextPageToken}), nil
}
