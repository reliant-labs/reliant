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
	"github.com/reliant-labs/reliant/internal/projectgroups"
)

// UpdateProjectGroup changes a group the caller sees. Name, who sees it, its
// tag rule and sharing take the edit right (authz.ProjectGroupEditDenial); a
// project is added by its owner, and taken out by its owner or an editor, so
// someone without the edit right may send members alone.
//
// The edit right is decided first, on the group as read (an admin check asks
// control-plane, which no row lock should wait on). The edit itself then
// reads the group again under its row lock, refuses with ABORTED if what the
// decision rested on (its creator, org or visibility) moved in between, and
// writes: two edits never interleave. The projects the edit moves out of
// other groups (folders.go) and the shares it makes (share.go) land in the
// same transaction.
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
	decided, members, err := s.visibleGroup(ctx, userID, msg.GetGroupId(), s.deps.Groups.GetProjectGroup)
	if err != nil {
		return nil, err
	}
	editDenial := authz.ProjectGroupEditDenial(ctx, userID, decided, len(members) > 0)
	if editDenial != nil && needsEditRight(msg) {
		return nil, refusal(ctx, editDenial)
	}
	// A member change alone is a person's act on an ORG group too.
	if err := authz.ProjectGroupPersonDenial(ctx, authz.ProjectGroupVisibility(decided)); err != nil {
		return nil, refusal(ctx, err)
	}
	if requested, ok := requestedVisibility(msg); ok {
		visibility, err := visibilityFrom(requested)
		if err != nil {
			return nil, err
		}
		if visibility == core.ProjectGroupOrg && authz.ProjectGroupVisibility(decided) != core.ProjectGroupOrg {
			// Making a private group ORG is creating an ORG group.
			org := orgOf(decided.OrgID)
			if org == "" {
				return nil, svcerr.FailedPrecondition("this folder belongs to no organization, so there is no one to share it with")
			}
			if err := authz.ProjectGroupCreateDenial(ctx, userID, org, core.ProjectGroupOrg); err != nil {
				return nil, createRefusal(ctx, err)
			}
		}
	}
	listed, asked := uniqueIDs(msg.GetMembers().GetProjectIds()), uniqueIDs(msg.GetShareProjectIds())
	if err := boundedIDs(listed, asked); err != nil {
		return nil, err
	}
	var updated *core.ProjectGroup
	var shared []string
	// READ COMMITTED: correctness comes from the row locks (lockGroups), not
	// from snapshot isolation.
	err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// The stored members are locked with the listed ones: a move or
		// merge of one cannot run while the list is rewritten.
		locked, err := s.lockGroups(ctx, decided.ID, uniqueIDs(listed, asked, decided.MemberIDs), listed)
		if err != nil {
			return err
		}
		g := locked[decided.ID]
		if g == nil {
			return svcerr.NotFound("project group")
		}
		seen, err := s.resolveOne(ctx, userID, g)
		if err != nil {
			return err
		}
		if !authz.CanSeeProjectGroup(ctx, userID, g, len(seen) > 0) {
			return svcerr.NotFound("project group")
		}
		if g.CreatedBy != decided.CreatedBy || orgOf(g.OrgID) != orgOf(decided.OrgID) ||
			authz.ProjectGroupVisibility(g) != authz.ProjectGroupVisibility(decided) {
			return svcerr.Aborted("the folder changed while you were editing it; try again")
		}
		before := append([]string(nil), g.MemberIDs...)
		added, readable, err := s.applyUpdate(ctx, userID, g, msg, editDenial)
		if err != nil {
			return err
		}
		if !msg.GetMoveMembers() {
			if err := s.alreadyElsewhere(ctx, userID, g, added, readable, locked); err != nil {
				return err
			}
		}
		if err := shareAddedFlag(g, msg.ShareAddedProjects); err != nil {
			return err
		}
		// Out of their other groups first: a project is in one at a time.
		if err := s.deps.Groups.RemoveProjectsFromOtherGroups(ctx, added, g.ID); err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to move the projects"))
		}
		if err := s.deps.Groups.ReplaceProjectGroup(ctx, g); err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to update the project group"))
		}
		// The shares land in this transaction too: the projects asked for,
		// then the caller's own projects this edit added while the group
		// shares what is added. Only a project's owner shares it.
		shares, err := s.requestedShares(ctx, userID, g, msg.GetShareProjectIds())
		if err != nil {
			return err
		}
		// share_added_projects is not acted on for someone without the edit
		// right, who may not know the group shares what is added, nor with
		// move_members, which only a client that never offers it sends.
		if editDenial == nil && !msg.GetMoveMembers() {
			own, err := s.addedOwnShares(ctx, userID, g, before, kept)
			if err != nil {
				return err
			}
			shares = append(shares, own...)
		}
		if shared, err = s.shareProjects(ctx, userID, shares); err != nil {
			return err
		}
		updated = g
		return nil
	})
	if err != nil {
		return nil, err
	}
	members, err = s.resolveOne(ctx, userID, updated)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.UpdateProjectGroupResponse{
		Group:            groupProto(ctx, userID, updated, members),
		SharedProjectIds: nonNil(shared),
	}), nil
}

// applyUpdate applies msg to g. editDenial is the caller's edit right on it,
// decided before the lock: nil, or only members are set (needsEditRight). It
// returns the projects the change adds and the listed ones as the caller
// reads them.
func (s *Service) applyUpdate(ctx context.Context, userID string, g *core.ProjectGroup, msg *pb.UpdateProjectGroupRequest, editDenial error) ([]string, map[string]projectgroups.Member, error) {
	if msg.Name != nil {
		name, err := groupName(msg.GetName())
		if err != nil {
			return nil, nil, err
		}
		g.Name = name
	}
	if requested, ok := requestedVisibility(msg); ok {
		visibility, err := visibilityFrom(requested)
		if err != nil {
			return nil, nil, err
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
			return nil, nil, err
		}
		if membership == core.ProjectGroupTagRule && g.Membership != core.ProjectGroupTagRule {
			return nil, nil, errTagRule()
		}
		g.Membership = membership
	}
	var added []string
	var readable map[string]projectgroups.Member
	if msg.Members != nil {
		if g.Membership != core.ProjectGroupExplicit {
			return nil, nil, svcerr.InvalidArgument("a tag-rule group lists no projects: set membership to EXPLICIT to list them")
		}
		var err error
		if added, readable, err = s.changeMembers(ctx, userID, g, uniqueIDs(msg.GetMembers().GetProjectIds()), editDenial); err != nil {
			return nil, nil, err
		}
	}
	if msg.TagRule != nil {
		if g.Membership != core.ProjectGroupTagRule {
			return nil, nil, svcerr.InvalidArgument("an explicit group has no tag rule: set membership to TAG_RULE to give it one")
		}
		rule, err := tagRule(msg.GetTagRule().GetTags())
		if err != nil {
			return nil, nil, err
		}
		g.TagRule = rule
	}
	if g.Membership == core.ProjectGroupTagRule && len(g.TagRule) == 0 {
		return nil, nil, svcerr.InvalidArgument("a tag-rule group needs at least one tag")
	}
	return added, readable, nil
}

// changeMembers replaces g's members with listed, each difference from the
// stored list decided: an addition is the project's owner's, a removal its
// owner's or an editor's. The stored members the caller cannot read are
// never dropped.
//
// An editor's list is the new order, the unseen members after it. Anyone
// else's change keeps the stored order, their additions after it.
func (s *Service) changeMembers(ctx context.Context, userID string, g *core.ProjectGroup, listed []string, editDenial error) ([]string, map[string]projectgroups.Member, error) {
	org := orgOf(g.OrgID)
	readable, err := s.memberList(ctx, userID, org, listed)
	if err != nil {
		return nil, nil, err
	}
	stored, err := s.deps.Members.Readable(ctx, userID, g.MemberIDs)
	if err != nil {
		return nil, nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the group's projects"))
	}
	inList := make(map[string]bool, len(listed))
	for _, id := range listed {
		inList[id] = true
	}
	had := make(map[string]bool, len(g.MemberIDs))
	var staying, unseen []string
	for _, id := range g.MemberIDs {
		had[id] = true
		m, seen := stored[id]
		// The caller was shown this member (projectgroups.Resolve) and left
		// it out.
		if seen && orgOf(m.Project.OrgID) == org && !inList[id] {
			if err := authz.ProjectFolderChange(ctx, userID, m.Project, false, editDenial); err != nil {
				return nil, nil, memberRefusal(err, "only the owner of "+m.Project.Name+", or someone who can rename this folder, can take it out")
			}
			continue
		}
		staying = append(staying, id)
		if !seen && !inList[id] {
			unseen = append(unseen, id)
		}
	}
	var added []string
	for _, id := range listed {
		if !had[id] {
			added = append(added, id)
		}
	}
	if err := addable(ctx, userID, added, readable); err != nil {
		return nil, nil, err
	}
	members := append(append([]string(nil), listed...), unseen...)
	if editDenial != nil {
		members = append(staying, added...)
	}
	if len(members) > core.MaxProjectGroupMembers {
		return nil, nil, svcerr.InvalidArgument("a folder lists at most 200 projects")
	}
	g.MemberIDs = members
	return added, readable, nil
}
