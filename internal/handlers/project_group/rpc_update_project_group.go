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
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// UpdateProjectGroup changes a group the caller sees. Changing it takes the
// edit right (authz.ProjectGroupEditDenial), except that with folder_rules
// (folders.go) a project is added by its owner, and taken out by its owner or
// an editor, so someone without the edit right may send members alone.
//
// The edit right is decided first, on the group as read (an admin check asks
// control-plane, which no row lock should wait on). The edit itself then
// reads the group again under its row lock, refuses with ABORTED if what the
// decision rested on (its creator, org or visibility) moved in between, and
// writes: two edits never interleave. The projects the edit moves out of
// other groups (folders.go) and the shares it makes (share.go) land in the
// same transaction.
//
// The write replaces the whole member list, so it holds every current
// member's project lock too: a merge or move cannot be undone by a list read
// before it. Projects are locked before the group, so if the group gained a
// member between the read and its lock, the transaction starts again.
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
	// Members alone need no edit right with folder_rules, but a folder seen
	// only through a name takes no change at all.
	if !authz.CanSeeProjectGroup(ctx, userID, decided, readsToChange(members)) {
		return nil, errNamedOnly()
	}
	editDenial := authz.ProjectGroupEditDenial(ctx, userID, decided, readsToChange(members))
	if editDenial != nil && (!msg.GetFolderRules() || needsEditRight(msg)) {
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
	stored := decided.MemberIDs
	// READ COMMITTED: correctness comes from the row locks, not from snapshot
	// isolation.
	write := func(ctx context.Context) error {
		locking := uniqueIDs(listed, asked, stored)
		if err := s.lockProjects(ctx, locking); err != nil {
			return err
		}
		g, err := s.deps.Groups.LockProjectGroup(ctx, decided.ID)
		if errors.Is(err, store.ErrProjectGroupNotFound) {
			return svcerr.NotFound("project group")
		}
		if err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to read the project group"))
		}
		if !covers(locking, g.MemberIDs) {
			stored = g.MemberIDs
			return errMembersMoved
		}
		seen, err := s.resolveOne(ctx, userID, g)
		if err != nil {
			return err
		}
		if !authz.CanSeeProjectGroup(ctx, userID, g, len(seen) > 0) {
			return svcerr.NotFound("project group")
		}
		if !authz.CanSeeProjectGroup(ctx, userID, g, readsToChange(seen)) {
			return errNamedOnly()
		}
		if g.CreatedBy != decided.CreatedBy || orgOf(g.OrgID) != orgOf(decided.OrgID) ||
			authz.ProjectGroupVisibility(g) != authz.ProjectGroupVisibility(decided) {
			return svcerr.Aborted("the folder changed while you were editing it; try again")
		}
		before := append([]string(nil), g.MemberIDs...)
		added, err := s.applyUpdate(ctx, userID, g, msg, editDenial)
		if err != nil {
			return err
		}
		if err := shareAddedFlag(g, msg.ShareAddedProjects); err != nil {
			return err
		}
		if msg.GetFolderRules() {
			// Out of their other groups: a project is in one folder.
			if err := s.deps.Groups.RemoveProjectsFromOtherGroups(ctx, added, g.ID); err != nil {
				return svcerr.WrapOr(err, svcerr.Internal("failed to move the projects"))
			}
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
		// share_added_projects is not acted on with folder_rules: the folder
		// screens never offer it, so whoever adds through them was not told.
		// Without it the caller has the edit right.
		if !msg.GetFolderRules() {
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
	}
	const attempts = 3
	for attempt := 1; ; attempt++ {
		err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted, write)
		if !errors.Is(err, errMembersMoved) {
			break
		}
		if attempt == attempts {
			return nil, svcerr.Aborted("the folder changed while you were editing it; try again")
		}
	}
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

// errNamedOnly refuses a change to a folder the caller sees only because they
// were named on a project in it.
func errNamedOnly() error {
	return svcerr.PermissionDenied("being named on a project in this folder lets you see it, not change it")
}

// errMembersMoved: the group gained a member after the projects to lock were
// read.
var errMembersMoved = errors.New("the group's members changed before it was locked")

// covers reports whether every one of ids is among locked.
func covers(locked, ids []string) bool {
	held := make(map[string]bool, len(locked))
	for _, id := range locked {
		held[id] = true
	}
	for _, id := range ids {
		if !held[id] {
			return false
		}
	}
	return true
}

// applyUpdate applies msg to g. editDenial is the caller's edit right on it,
// decided before the lock: nil, or folder_rules with only members set
// (needsEditRight). It returns the projects the change adds.
func (s *Service) applyUpdate(ctx context.Context, userID string, g *core.ProjectGroup, msg *pb.UpdateProjectGroupRequest, editDenial error) ([]string, error) {
	if msg.Name != nil {
		name, err := groupName(msg.GetName())
		if err != nil {
			return nil, err
		}
		g.Name = name
	}
	if requested, ok := requestedVisibility(msg); ok {
		visibility, err := visibilityFrom(requested)
		if err != nil {
			return nil, err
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
			return nil, err
		}
		if membership == core.ProjectGroupTagRule && g.Membership != core.ProjectGroupTagRule && msg.GetFolderRules() {
			return nil, errTagRule()
		}
		g.Membership = membership
	}
	var added []string
	if msg.Members != nil {
		if g.Membership != core.ProjectGroupExplicit {
			return nil, svcerr.InvalidArgument("a tag-rule group lists no projects: set membership to EXPLICIT to list them")
		}
		var err error
		if added, err = s.changeMembers(ctx, userID, g, uniqueIDs(msg.GetMembers().GetProjectIds()), msg.GetFolderRules(), editDenial); err != nil {
			return nil, err
		}
	}
	if requested := msg.GetTagRule(); requested != nil { //nolint:staticcheck // SA1019: a deprecated rule is still written.
		if g.Membership != core.ProjectGroupTagRule {
			return nil, svcerr.InvalidArgument("an explicit group has no tag rule: set membership to TAG_RULE to give it one")
		}
		rule, err := tagRule(requested.GetTags())
		if err != nil {
			return nil, err
		}
		g.TagRule = rule
	}
	if g.Membership == core.ProjectGroupTagRule && len(g.TagRule) == 0 {
		return nil, svcerr.InvalidArgument("a tag-rule group needs at least one tag")
	}
	return added, nil
}

// changeMembers replaces g's members with listed, each difference from the
// stored list decided: an addition is the project's owner's with folderRules,
// else anyone's who reads it (an editor, as is everyone without folderRules);
// a removal is its owner's or an editor's. The stored members the caller
// cannot read are never dropped. It returns the ids added.
//
// An editor's list is the new order, the unseen members after it. Anyone
// else's change keeps the stored order, their additions after it.
func (s *Service) changeMembers(ctx context.Context, userID string, g *core.ProjectGroup, listed []string, folderRules bool, editDenial error) ([]string, error) {
	org := orgOf(g.OrgID)
	readable, err := s.memberList(ctx, userID, org, listed)
	if err != nil {
		return nil, err
	}
	stored, err := s.deps.Members.Readable(ctx, userID, g.MemberIDs)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the group's projects"))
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
				return nil, memberRefusal(err, "only the owner of "+m.Project.Name+", or someone who can rename this folder, can take it out")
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
	if folderRules {
		if err := addable(ctx, userID, added, readable); err != nil {
			return nil, err
		}
	}
	members := append(append([]string(nil), listed...), unseen...)
	if editDenial != nil {
		members = append(staying, added...)
	}
	if len(members) > core.MaxProjectGroupMembers {
		return nil, svcerr.InvalidArgument("a folder lists at most 200 projects")
	}
	g.MemberIDs = members
	return added, nil
}
