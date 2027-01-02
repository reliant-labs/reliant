package project_group

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// DeleteProjectGroup deletes a group the caller may rename. Chats started on
// it keep the projects they were started with.
func (s *Service) DeleteProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.DeleteProjectGroupRequest],
) (*connect.Response[pb.DeleteProjectGroupResponse], error) {
	userID := auth.MustGetUserID(ctx)
	g, members, err := s.visibleGroup(ctx, userID, req.Msg.GetGroupId(), s.deps.Groups.GetProjectGroup)
	if err != nil {
		return nil, err
	}
	if err := authz.ProjectGroupEditDenial(ctx, userID, g, readsToChange(members)); err != nil {
		return nil, refusal(ctx, err)
	}
	// Like an update, deletion must not act on an authorization snapshot
	// another editor changed. Keep the admin lookup outside the row lock.
	err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		locked, members, err := s.visibleGroup(ctx, userID, g.ID, s.deps.Groups.LockProjectGroup)
		if err != nil {
			return err
		}
		if !authz.CanSeeProjectGroup(ctx, userID, locked, readsToChange(members)) {
			return errNamedOnly()
		}
		if locked.CreatedBy != g.CreatedBy || orgOf(locked.OrgID) != orgOf(g.OrgID) ||
			authz.ProjectGroupVisibility(locked) != authz.ProjectGroupVisibility(g) {
			return svcerr.Aborted("the folder changed while you were deleting it; try again")
		}
		if err := s.deps.Groups.RemoveProjectGroup(ctx, g.ID); err != nil {
			if errors.Is(err, store.ErrProjectGroupNotFound) {
				return svcerr.NotFound("project group")
			}
			return svcerr.WrapOr(err, svcerr.Internal("failed to delete the project group"))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.DeleteProjectGroupResponse{}), nil
}
