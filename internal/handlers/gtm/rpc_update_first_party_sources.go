package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateFirstPartySources replaces the org's own domains and repos, as a
// person or (an access token) an agent; the domain records which, and
// refuses an agent's change to a list a person set.
func (s *Service) UpdateFirstPartySources(
	ctx context.Context,
	req *connect.Request[pb.UpdateFirstPartySourcesRequest],
) (*connect.Response[pb.UpdateFirstPartySourcesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	f, err := s.deps.Service.UpdateFirstPartySources(ctx, a, gtmsvc.UpdateFirstPartySourcesInput{
		ExpectedRevision: m.GetExpectedRevision(),
		Domains:          m.GetDomains(),
		Repos:            m.GetRepos(),
		ProductNames:     m.GetProductNames(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateFirstPartySourcesResponse{Sources: firstPartySourcesOut(f)}), nil
}
