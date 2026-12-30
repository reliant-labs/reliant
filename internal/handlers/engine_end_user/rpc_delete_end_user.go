package engine_end_user

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// DeleteEndUser deletes an end user of the app key's org, in the order that
// can never leave a live session token for a deleted end user:
//
//  1. revoke its session tokens (Tokens.RevokeEndUserTokens);
//  2. destroy its sealed data (Shredder; slice 2's vault TenantEndUser);
//  3. delete the row. Its chats and runs keep its id and stay limited as an
//     end user's; nothing clears it, and the id is never used again.
//
// A failure at any step stops before the row goes, and a retry repeats the
// steps before it, each idempotent. A deployment that cannot mint session
// tokens (an older control plane, a self-hosted server) has none to revoke.
func (s *Service) DeleteEndUser(
	ctx context.Context,
	req *connect.Request[pb.DeleteEndUserRequest],
) (*connect.Response[pb.DeleteEndUserResponse], error) {
	key, err := s.appKey(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	eu, err := s.lookup(ctx, key.OrgID, req.Msg)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to delete the end user"))
	}
	var revoked int64
	err = s.deps.Lifecycle.WithEngineEndUserLifecycle(ctx, key.OrgID, eu.ID, func(ctx context.Context) error {
		var err error
		revoked, err = s.deps.Tokens.RevokeEndUserTokens(ctx, key.OrgID, eu.ID)
		switch {
		case err == nil:
		case errors.Is(err, accesstokenclient.ErrEndUserTokensUnsupported), errors.Is(err, tokenauthority.ErrEndUserTokensSelfHosted):
			// No session token can exist here to revoke.
			revoked = 0
		default:
			return svcerr.WrapOr(err, svcerr.Unavailable("could not revoke the end user's session tokens; nothing was deleted"))
		}
		if err := s.deps.Shredder.ShredEndUser(ctx, key.OrgID, eu.ID); err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("could not destroy the end user's data; nothing was deleted"))
		}
		deleted, err := s.deps.EndUsers.Delete(ctx, key.OrgID, eu.ID)
		if err != nil {
			return err
		}
		if !deleted {
			return svcerr.NotFound("end user")
		}
		return nil
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to delete the end user"))
	}
	return connect.NewResponse(&pb.DeleteEndUserResponse{EndUserId: eu.ID, RevokedTokens: revoked}), nil
}
