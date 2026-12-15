// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertAccount creates an account or replaces one at the revision read.
func (s *Service) UpsertAccount(ctx context.Context, req *connect.Request[pb.UpsertAccountRequest]) (*connect.Response[pb.UpsertAccountResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpsertAccount(ctx, a, gtmsvc.UpsertAccountInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Name: m.GetName(), Domain: m.GetDomain(), Website: m.GetWebsite(),
		NotesMD: m.GetNotesMd(), ResearchMD: m.GetResearchMd(), Source: enumIn[gtmsvc.ProspectSource](m.GetSource()),
		SourceRef: m.GetSourceRef(), SourceURL: m.GetSourceUrl(), CRMSystem: m.CrmSystem, CRMID: m.CrmId,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertAccountResponse{Account: accountOut(res.Account), Created: res.Created}), nil
}
