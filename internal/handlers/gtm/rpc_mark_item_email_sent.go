package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// MarkItemEmailSent records an approved email a person sent from their own
// mail app (Service.MarkItemEmailSent): the item becomes SENT, sent_via
// MAIL_APP. A person's act only; nothing is sent from here.
func (s *Service) MarkItemEmailSent(
	ctx context.Context,
	req *connect.Request[pb.MarkItemEmailSentRequest],
) (*connect.Response[pb.MarkItemEmailSentResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	item, err := s.deps.Service.MarkItemEmailSent(ctx, a, gtmsvc.MarkItemEmailSentInput{
		ItemID:           m.GetId(),
		ExpectedRevision: m.GetExpectedRevision(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.MarkItemEmailSentResponse{Item: itemOut(item)}), nil
}
