// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertContact creates a contact or replaces one at the revision read.
func (s *Service) UpsertContact(ctx context.Context, req *connect.Request[pb.UpsertContactRequest]) (*connect.Response[pb.UpsertContactResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpsertContact(ctx, a, gtmsvc.UpsertContactInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), AccountID: m.GetAccountId(), Name: m.GetName(), Title: m.GetTitle(),
		Email: m.GetEmail(), LinkedInURL: m.GetLinkedinUrl(), Segment: m.GetSegment(), NotesMD: m.GetNotesMd(), ResearchMD: m.GetResearchMd(),
		Source: enumIn[gtmsvc.ProspectSource](m.GetSource()), SourceRef: m.GetSourceRef(), SourceURL: m.GetSourceUrl(),
		CRMSystem: m.CrmSystem, CRMID: m.CrmId,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertContactResponse{Contact: contactOut(res.Contact), Created: res.Created}), nil
}
