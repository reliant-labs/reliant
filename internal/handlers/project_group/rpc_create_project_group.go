package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// CreateProjectGroup creates a group in the org the request acts in. An org
// group is an owner's or admin's to create; a private one any member's.
func (s *Service) CreateProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.CreateProjectGroupRequest],
) (*connect.Response[pb.CreateProjectGroupResponse], error) {
	userID := auth.MustGetUserID(ctx)
	msg := req.Msg
	name, err := groupName(msg.GetName())
	if err != nil {
		return nil, err
	}
	visibility, err := visibilityFrom(msg.GetVisibility())
	if err != nil {
		return nil, err
	}
	membership, err := membershipFrom(msg.GetMembership())
	if err != nil {
		return nil, err
	}
	org, err := s.actingOrg(ctx, userID, msg.OrgId)
	if err != nil {
		return nil, err
	}
	if visibility == core.ProjectGroupOrg && org == "" {
		return nil, svcerr.FailedPrecondition("you belong to no organization, so there is no one to share a group with; make it private")
	}
	if err := authz.ProjectGroupCreateDenial(ctx, userID, org, visibility); err != nil {
		return nil, createRefusal(ctx, err)
	}
	g := &core.ProjectGroup{
		ID:         uuid.NewString(),
		CreatedBy:  userID,
		Name:       name,
		Visibility: visibility,
		Membership: membership,
	}
	if org != "" {
		g.OrgID = &org
	}
	switch membership {
	case core.ProjectGroupTagRule:
		if len(msg.GetMemberProjectIds()) > 0 {
			return nil, svcerr.InvalidArgument("a tag-rule group lists no projects: leave member_project_ids empty")
		}
		if g.TagRule, err = tagRule(msg.GetTagRule()); err != nil {
			return nil, err
		}
		if len(g.TagRule) == 0 {
			return nil, svcerr.InvalidArgument("a tag-rule group needs at least one tag")
		}
	default:
		if len(msg.GetTagRule()) > 0 {
			return nil, svcerr.InvalidArgument("an explicit group has no tag rule: leave tag_rule empty")
		}
		if g.MemberIDs, err = s.memberList(ctx, userID, org, msg.GetMemberProjectIds()); err != nil {
			return nil, err
		}
	}
	if err := s.deps.Groups.InsertProjectGroup(ctx, g); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to create the project group"))
	}
	members, err := s.resolveOne(ctx, userID, g)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CreateProjectGroupResponse{Group: groupProto(ctx, userID, g, members)}), nil
}
