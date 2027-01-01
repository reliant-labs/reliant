package project_group

import (
	"context"
	"errors"
	"sort"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/store"
)

// A PROJECT IS IN ONE GROUP, AND ITS OWNER PICKS IT.
//
// Adding a project takes the project's owner. Every group change locks the
// projects it lists before any group, so two requests adding one project take
// turns: the second sees the first's row. Then the groups it touches are
// locked in id order. A project added to a group leaves every other: one the
// caller can see needs move_members (FAILED_PRECONDITION without it); one
// they cannot see never stands in their way.

// lockGroups locks, for ctx's transaction, the rows of projects and then, in
// id order, groupID (the group being changed; "" for a new one) and every
// group listing one of listed. A group that is gone is absent.
func (s *Service) lockGroups(ctx context.Context, groupID string, projects, listed []string) (map[string]*core.ProjectGroup, error) {
	if err := s.deps.Groups.LockListedProjects(ctx, projects); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	ids, err := s.deps.Groups.ListProjectGroupIDsListing(ctx, listed)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects' folders"))
	}
	if groupID != "" {
		ids = uniqueIDs(ids, []string{groupID})
	}
	sort.Strings(ids)
	out := make(map[string]*core.ProjectGroup, len(ids))
	for _, id := range ids {
		g, err := s.deps.Groups.LockProjectGroup(ctx, id)
		if errors.Is(err, store.ErrProjectGroupNotFound) {
			continue
		}
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the project group"))
		}
		out[id] = g
	}
	return out, nil
}

// addable refuses a project among added that the caller does not own.
func addable(ctx context.Context, userID string, added []string, readable map[string]projectgroups.Member) error {
	for _, id := range added {
		p := readable[id].Project
		if err := authz.ProjectFolderChange(ctx, userID, p, true, nil); err != nil {
			return memberRefusal(err, "only the owner of "+p.Name+" can add it to a folder")
		}
	}
	return nil
}

// memberRefusal is the answer to a member change authz refused.
func memberRefusal(err error, message string) error {
	if errors.Is(err, authz.ErrMembershipUnavailable) {
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	}
	return svcerr.PermissionDenied(message)
}

// alreadyElsewhere refuses, without move_members, a project among added that
// is in another group of g's org that the caller can see. locked holds every
// group listing one of them.
func (s *Service) alreadyElsewhere(ctx context.Context, userID string, g *core.ProjectGroup, added []string,
	readable map[string]projectgroups.Member, locked map[string]*core.ProjectGroup,
) error {
	isAdded := make(map[string]bool, len(added))
	for _, id := range added {
		isAdded[id] = true
	}
	var others []*core.ProjectGroup
	for id, other := range locked {
		// A tag-rule group's rows are not its members, and another org's
		// group is not one the project can be in.
		if id != g.ID && other.Membership == core.ProjectGroupExplicit && orgOf(other.OrgID) == orgOf(g.OrgID) {
			others = append(others, other)
		}
	}
	if len(others) == 0 {
		return nil
	}
	sort.Slice(others, func(i, j int) bool { return others[i].ID < others[j].ID })
	resolved, err := s.deps.Members.Resolve(ctx, userID, others)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the projects' folders"))
	}
	for _, other := range others {
		for _, id := range other.MemberIDs {
			if isAdded[id] && authz.CanSeeProjectGroup(ctx, userID, other, len(resolved[other.ID]) > 0) {
				return svcerr.FailedPrecondition(readable[id].Project.Name + " is already in the folder “" +
					other.Name + "”; take it out of that folder first, or ask someone who can edit that folder to")
			}
		}
	}
	return nil
}
