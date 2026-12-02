// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ImportContactsCSV upserts the contacts of a CSV (a person's act) and
// reports each row.
func (s *Service) ImportContactsCSV(ctx context.Context, req *connect.Request[pb.ImportContactsCSVRequest]) (*connect.Response[pb.ImportContactsCSVResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ImportContactsCSV(ctx, a, gtmsvc.ImportContactsCSVInput{CSV: m.GetCsv(), CampaignID: m.GetCampaignId(), Segment: m.GetSegment()})
	if err != nil {
		return nil, wireErr(err)
	}
	rows := make([]*pb.GtmProspectImportRow, 0, len(res.Rows))
	for _, r := range res.Rows {
		rows = append(rows, &pb.GtmProspectImportRow{
			Line: count32(r.Line), Outcome: enumOut[pb.GtmProspectOutcome](r.Outcome, pb.GtmProspectOutcome_value),
			AccountId: r.AccountID, ContactId: r.ContactID, Suppressed: r.Suppressed, Error: r.Error,
		})
	}
	return connect.NewResponse(&pb.ImportContactsCSVResponse{
		Rows: rows, Created: count32(res.Created), Updated: count32(res.Updated), Unchanged: count32(res.Unchanged), Failed: count32(res.Failed),
	}), nil
}
