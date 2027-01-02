package project_group

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/projectproto"
	"github.com/reliant-labs/reliant/internal/store"
)

// actingOrg is the org a list or a create acts in: the request's, verified,
// else the caller's default. "" in a deployment with no orgs.
func (s *Service) actingOrg(ctx context.Context, userID string, requested *string) (string, error) {
	if s.deps.Orgs == nil {
		return "", nil
	}
	req := ""
	if requested != nil {
		req = *requested
	}
	named, err := s.deps.Orgs.Named(ctx, userID, req)
	if err != nil || named != "" {
		return named, err
	}
	def, err := s.deps.Orgs.DefaultOrg(ctx, userID)
	if err != nil {
		return "", svcerr.WithCause(svcerr.Unavailable("could not resolve your default organization; try again"), err)
	}
	return def, nil
}

// visibleGroup reads a group the caller may see, with its members resolved
// for them (who sees an ORG group turns on whether they read one of them);
// any other is NOT_FOUND, so a caller cannot probe which ids exist.
func (s *Service) visibleGroup(ctx context.Context, userID, id string, read func(context.Context, string) (*core.ProjectGroup, error)) (*core.ProjectGroup, []projectgroups.Member, error) {
	g, err := read(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrProjectGroupNotFound) {
			return nil, nil, svcerr.NotFound("project group")
		}
		return nil, nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the project group"))
	}
	members, err := s.resolveOne(ctx, userID, g)
	if err != nil {
		return nil, nil, err
	}
	if !authz.CanSeeProjectGroup(ctx, userID, g, len(members) > 0) {
		return nil, nil, svcerr.NotFound("project group")
	}
	return g, members, nil
}

// refusal is the answer to a rename, delete or sharing authz refused, for a
// caller who may see the group.
func refusal(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	case errors.Is(err, authz.ErrPersonRequired):
		return auth.RequirePerson(ctx, "change a folder your organization shares")
	default:
		return svcerr.PermissionDenied("only the folder's creator, or an admin of the organization, can rename, share or delete it")
	}
}

// createRefusal is the answer to a create authz refused.
func createRefusal(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	case errors.Is(err, authz.ErrPersonRequired):
		return auth.RequirePerson(ctx, "create a folder your organization shares")
	default:
		return svcerr.PermissionDenied("you cannot create a folder in this organization")
	}
}

func visibilityFrom(v pb.ResourceVisibility) (core.ProjectGroupVisibility, error) {
	switch v {
	case pb.ResourceVisibility_RESOURCE_VISIBILITY_ORG:
		return core.ProjectGroupOrg, nil
	case pb.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE:
		return core.ProjectGroupPrivate, nil
	default:
		return "", svcerr.InvalidArgument("visibility must be ORG or PRIVATE")
	}
}

func membershipFrom(m pb.ProjectGroupMembership) (core.ProjectGroupMembership, error) {
	switch m {
	case pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT:
		return core.ProjectGroupExplicit, nil
	case pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE: //nolint:staticcheck // SA1019: deprecated, still accepted without folder_rules.
		return core.ProjectGroupTagRule, nil
	default:
		return "", svcerr.InvalidArgument("membership must be EXPLICIT or TAG_RULE")
	}
}

func groupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > core.MaxProjectGroupNameLength {
		return "", svcerr.InvalidArgument("a folder's name is 1 to 100 characters")
	}
	return name, nil
}

func tagRule(tags []string) ([]string, error) {
	rule, err := core.NormalizeProjectTags(tags)
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	return rule, nil
}

// errTagRule refuses making a tag-rule group with folder_rules.
func errTagRule() error {
	return svcerr.FailedPrecondition("tag rules are no longer used; list the projects in the folder")
}

// lockProjects locks, for ctx's transaction, the projects a group change
// lists, shares or rewrites, before it locks any group.
func (s *Service) lockProjects(ctx context.Context, ids []string) error {
	if err := s.deps.Groups.LockListedProjects(ctx, ids); err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	return nil
}

// uniqueIDs is ids trimmed, each once, in order.
func uniqueIDs(ids ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range ids {
		for _, id := range list {
			if id = strings.TrimSpace(id); id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// boundedIDs refuses a member or share list over the limit, before an edit
// locks the projects it names.
func boundedIDs(listed, share []string) error {
	if len(listed) > core.MaxProjectGroupMembers {
		return svcerr.InvalidArgument("a folder lists at most 200 projects")
	}
	if len(share) > core.MaxProjectGroupMembers {
		return svcerr.InvalidArgument("share at most 200 projects at once")
	}
	return nil
}

// memberList checks an explicit group's requested members (uniqueIDs): each a
// project of org the caller may read. One that is not is NOT_FOUND, the same
// answer for a project that does not exist, so a caller cannot probe ids. It
// returns them by id.
func (s *Service) memberList(ctx context.Context, userID, org string, ids []string) (map[string]projectgroups.Member, error) {
	readable, err := s.deps.Members.Readable(ctx, userID, ids)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	for _, id := range ids {
		m, ok := readable[id]
		if !ok || orgOf(m.Project.OrgID) != org {
			return nil, svcerr.NotFound("project " + id)
		}
	}
	return readable, nil
}

// readsToChange is authz's readsMember for a change to a folder: one of
// members is read as the caller's own or as shared with the org. Being named
// on a project shows the folder holding it and gives no say in it.
func readsToChange(members []projectgroups.Member) bool {
	return slices.ContainsFunc(members, func(m projectgroups.Member) bool { return !m.NamedOnly })
}

// resolveOne resolves one group's members for the caller.
func (s *Service) resolveOne(ctx context.Context, userID string, g *core.ProjectGroup) ([]projectgroups.Member, error) {
	resolved, err := s.deps.Members.Resolve(ctx, userID, []*core.ProjectGroup{g})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve the project group"))
	}
	return resolved[g.ID], nil
}

// groupProto is g as the caller sees it, with its members resolved for them.
// has_unreadable_members is never set: a group does not say what it lists
// that the caller cannot read.
func groupProto(ctx context.Context, userID string, g *core.ProjectGroup, members []projectgroups.Member) *pb.ProjectGroup {
	out := &pb.ProjectGroup{
		Id:               g.ID,
		OrgId:            g.OrgID,
		CreatedByUserId:  g.CreatedBy,
		Name:             g.Name,
		Visibility:       pb.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE,
		Membership:       pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT,
		TagRule:          []string{}, //nolint:staticcheck // SA1019: a stored rule is still answered.
		MemberProjectIds: make([]string, 0, len(members)),
		MemberCount:      int32(len(members)),
		CanEdit:          authz.ProjectGroupEditDenial(ctx, userID, g, readsToChange(members)) == nil,
		CreatedAt:        g.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        g.UpdatedAt.UTC().Format(time.RFC3339),

		ShareAddedProjects: sharesAdded(g),
	}
	if authz.ProjectGroupVisibility(g) == core.ProjectGroupOrg {
		out.Visibility = pb.ResourceVisibility_RESOURCE_VISIBILITY_ORG
	}
	if g.Membership == core.ProjectGroupTagRule {
		out.Membership = pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE //nolint:staticcheck // SA1019: a stored rule is still answered.
		out.TagRule = append(out.TagRule, g.TagRule...)                              //nolint:staticcheck // SA1019: a stored rule is still answered.
	}
	for _, m := range members {
		out.MemberProjectIds = append(out.MemberProjectIds, m.Project.ID)
	}
	return out
}

// memberProtos is the members as the caller reads each: a viewer's in the
// viewer's shape.
func memberProtos(members []projectgroups.Member) []*pb.Project {
	out := make([]*pb.Project, 0, len(members))
	for _, m := range members {
		p := projectproto.Project(m.Project)
		if m.Viewer {
			p = projectproto.ForViewer(p)
		}
		out = append(out, p)
	}
	return out
}

// nonNil is ids, or an empty list for none.
func nonNil(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

func orgOf(org *string) string {
	if org == nil {
		return ""
	}
	return *org
}
