package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// UpdateProjectGroup changes a group the caller may change.
//
// Who may change it is decided first, on the group as read (an org group's
// admin check asks control-plane, which no row lock should wait on). The edit
// itself then reads the group again under its row lock, refuses with ABORTED
// if what the decision rested on (its creator, org or visibility) moved in
// between, and writes: two edits never interleave. The shares an edit makes
// (share.go) land in the same transaction.
func (s *Service) UpdateProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.UpdateProjectGroupRequest],
) (*connect.Response[pb.UpdateProjectGroupResponse], error) {
	userID := auth.MustGetUserID(ctx)
	msg := req.Msg
	// The projects the person chose to keep private: never shared by this edit.
	kept, err := keepPrivate(msg.GetShareProjectIds(), msg.GetKeepPrivateProjectIds())
	if err != nil {
		return nil, err
	}
	decided, err := s.visibleGroup(ctx, userID, msg.GetGroupId(), s.deps.Groups.GetProjectGroup)
	if err != nil {
		return nil, err
	}
	if err := authz.ProjectGroupEditDenial(ctx, userID, decided); err != nil {
		return nil, refusal(ctx, err)
	}
	if requested, ok := requestedVisibility(msg); ok {
		visibility, err := visibilityFrom(requested)
		if err != nil {
			return nil, err
		}
		if visibility == core.ProjectGroupOrg && authz.ProjectGroupVisibility(decided) != core.ProjectGroupOrg {
			// Sharing a private group with the org is creating an org
			// group: an owner's or admin's act (its creator already may
			// edit it).
			org := orgOf(decided.OrgID)
			if org == "" {
				return nil, svcerr.FailedPrecondition("this group belongs to no organization, so there is no one to share it with")
			}
			if err := authz.ProjectGroupCreateDenial(ctx, userID, org, core.ProjectGroupOrg); err != nil {
				return nil, createRefusal(ctx, err)
			}
		}
	}
	var updated *core.ProjectGroup
	var shared []string
	// READ COMMITTED: correctness comes from the group's row lock
	// (LockProjectGroup), not from snapshot isolation.
	err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		g, err := s.visibleGroup(ctx, userID, msg.GetGroupId(), s.deps.Groups.LockProjectGroup)
		if err != nil {
			return err
		}
		if g.CreatedBy != decided.CreatedBy || orgOf(g.OrgID) != orgOf(decided.OrgID) ||
			authz.ProjectGroupVisibility(g) != authz.ProjectGroupVisibility(decided) {
			return svcerr.Aborted("the group changed while you were editing it; try again")
		}
		before := append([]string(nil), g.MemberIDs...)
		if err := s.applyUpdate(ctx, userID, g, msg); err != nil {
			return err
		}
		if err := shareAddedFlag(g, msg.ShareAddedProjects); err != nil {
			return err
		}
		if err := s.deps.Groups.ReplaceProjectGroup(ctx, g); err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to update the project group"))
		}
		// The shares land in this transaction too: the projects asked for,
		// then the caller's own projects this edit added while the group
		// shares what is added. Only a project's owner shares it.
		asked, err := s.requestedShares(ctx, userID, g, msg.GetShareProjectIds())
		if err != nil {
			return err
		}
		added, err := s.addedOwnShares(ctx, userID, g, before, kept)
		if err != nil {
			return err
		}
		if shared, err = s.shareProjects(ctx, userID, append(asked, added...)); err != nil {
			return err
		}
		updated = g
		return nil
	})
	if err != nil {
		return nil, err
	}
	resolved, err := s.resolveOne(ctx, userID, updated)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.UpdateProjectGroupResponse{
		Group:            groupProto(ctx, userID, updated, resolved),
		SharedProjectIds: nonNil(shared),
	}), nil
}

// applyUpdate applies msg to g, which the caller may change.
func (s *Service) applyUpdate(ctx context.Context, userID string, g *core.ProjectGroup, msg *pb.UpdateProjectGroupRequest) error {
	if msg.Name != nil {
		name, err := groupName(msg.GetName())
		if err != nil {
			return err
		}
		g.Name = name
	}
	org := orgOf(g.OrgID)
	// Who may make the change was decided before the lock (UpdateProjectGroup).
	if requested, ok := requestedVisibility(msg); ok {
		visibility, err := visibilityFrom(requested)
		if err != nil {
			return err
		}
		if visibility == core.ProjectGroupPrivate && authz.ProjectGroupVisibility(g) == core.ProjectGroupOrg {
			// An admin making an org group private takes it as their own: a
			// private group is its creator's alone, and one an admin hid
			// from everyone else must not become invisible to them too.
			g.CreatedBy = userID
		}
		g.Visibility = visibility
	}
	if msg.Membership != nil {
		membership, err := membershipFrom(msg.GetMembership())
		if err != nil {
			return err
		}
		g.Membership = membership
	}
	if msg.Members != nil {
		if g.Membership != core.ProjectGroupExplicit {
			return svcerr.InvalidArgument("a tag-rule group lists no projects: set membership to EXPLICIT to list them")
		}
		listed, err := s.memberList(ctx, userID, org, msg.GetMembers().GetProjectIds())
		if err != nil {
			return err
		}
		kept, err := s.unseenMembers(ctx, userID, g.MemberIDs, listed)
		if err != nil {
			return err
		}
		if len(listed)+len(kept) > core.MaxProjectGroupMembers {
			return svcerr.InvalidArgument("a group lists at most 200 projects")
		}
		g.MemberIDs = append(listed, kept...)
	}
	if msg.TagRule != nil {
		if g.Membership != core.ProjectGroupTagRule {
			return svcerr.InvalidArgument("an explicit group has no tag rule: set membership to TAG_RULE to give it one")
		}
		rule, err := tagRule(msg.GetTagRule().GetTags())
		if err != nil {
			return err
		}
		g.TagRule = rule
	}
	if g.Membership == core.ProjectGroupTagRule && len(g.TagRule) == 0 {
		return svcerr.InvalidArgument("a tag-rule group needs at least one tag")
	}
	return nil
}

// unseenMembers is the stored members the caller cannot read, in their
// stored order, minus any listed: an editor replaces the members they can
// see and never drops the ones someone else added that they cannot.
func (s *Service) unseenMembers(ctx context.Context, userID string, stored, listed []string) ([]string, error) {
	readable, err := s.deps.Members.Readable(ctx, userID, stored)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the group's projects"))
	}
	inList := make(map[string]bool, len(listed))
	for _, id := range listed {
		inList[id] = true
	}
	var kept []string
	for _, id := range stored {
		if _, seen := readable[id]; !seen && !inList[id] {
			kept = append(kept, id)
		}
	}
	return kept, nil
}
