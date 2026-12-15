package engine_end_user

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/endusers"
)

// UpsertEndUser creates the app key's org's end user with this external id,
// or replaces its display name and metadata.
func (s *Service) UpsertEndUser(
	ctx context.Context,
	req *connect.Request[pb.UpsertEndUserRequest],
) (*connect.Response[pb.UpsertEndUserResponse], error) {
	key, err := s.appKey(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	eu, created, err := s.deps.EndUsers.Upsert(ctx, key.OrgID, endusers.Upsert{
		ExternalID:  req.Msg.GetExternalId(),
		DisplayName: req.Msg.DisplayName,
		Metadata:    req.Msg.GetMetadata(),
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to upsert the end user"))
	}
	return connect.NewResponse(&pb.UpsertEndUserResponse{EndUser: endUserToProto(eu), Created: created}), nil
}
