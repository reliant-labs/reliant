package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// RecordItemPublication records a post a person made on its network's
// compose page, with the URL they pasted back
// (Service.RecordItemPublication): the item becomes PUBLISHED. A person's
// act only; nothing is posted from here.
func (s *Service) RecordItemPublication(
	ctx context.Context,
	req *connect.Request[pb.RecordItemPublicationRequest],
) (*connect.Response[pb.RecordItemPublicationResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	item, pub, err := s.deps.Service.RecordItemPublication(ctx, a, gtmsvc.RecordItemPublicationInput{
		ItemID:           m.GetId(),
		ChannelID:        m.GetChannelId(),
		PostURL:          m.GetPostUrl(),
		ExpectedRevision: m.ExpectedRevision,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RecordItemPublicationResponse{Item: itemOut(item), Publication: publicationOut(&pub)}), nil
}
