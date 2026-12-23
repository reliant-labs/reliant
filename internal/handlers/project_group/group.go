package project_group

import (
	"context"
	"errors"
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

// visibleGroup reads a group the caller may see; any other is NOT_FOUND, so a
// caller cannot probe which ids exist.
func (s *Service) visibleGroup(ctx context.Context, userID, id string, read func(context.Context, string) (*core.ProjectGroup, error)) (*core.ProjectGroup, error) {
	g, err := read(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrProjectGroupNotFound) {
			return nil, svcerr.NotFound("project group")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the project group"))
	}
	if !authz.CanSeeProjectGroup(ctx, userID, g) {
		return nil, svcerr.NotFound("project group")
	}
	return g, nil
}

// refusal is the answer to an edit authz refused, for a caller who may see
// the group.
func refusal(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	case errors.Is(err, authz.ErrPersonRequired):
		return auth.RequirePerson(ctx, "change a project group your organization shares")
	case errors.Is(err, authz.ErrNotOrgAdmin):
		return svcerr.PermissionDenied("only an admin or owner of the organization can change a group everyone in it sees")
	default:
		return svcerr.PermissionDenied("only the group's creator can change it")
	}
}

// createRefusal is the answer to a create authz refused.
func createRefusal(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	case errors.Is(err, authz.ErrPersonRequired):
		return auth.RequirePerson(ctx, "create a project group your organization shares")
	case errors.Is(err, authz.ErrNotOrgAdmin):
		return svcerr.PermissionDenied("only an admin or owner of the organization can create a group everyone in it sees")
	default:
		return svcerr.PermissionDenied("you cannot create a project group in this organization")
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
	case pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE:
		return core.ProjectGroupTagRule, nil
	default:
		return "", svcerr.InvalidArgument("membership must be EXPLICIT or TAG_RULE")
	}
}

func groupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > core.MaxProjectGroupNameLength {
		return "", svcerr.InvalidArgument("a group's name is 1 to 100 characters")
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

// memberList checks an explicit group's requested members: each a project of
// org the caller may read, listed once. One that is not is NOT_FOUND, the
// same answer for a project that does not exist, so a caller cannot probe
// ids. It returns the ids in order.
func (s *Service) memberList(ctx context.Context, userID, org string, ids []string) ([]string, error) {
	if len(ids) > core.MaxProjectGroupMembers {
		return nil, svcerr.InvalidArgument("a group lists at most 200 projects")
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	readable, err := s.deps.Members.Readable(ctx, userID, out)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	for _, id := range out {
		m, ok := readable[id]
		if !ok || orgOf(m.Project.OrgID) != org {
			return nil, svcerr.NotFound("project " + id)
		}
	}
	return out, nil
}

// resolveOne resolves one group's members for the caller.
func (s *Service) resolveOne(ctx context.Context, userID string, g *core.ProjectGroup) (projectgroups.Resolved, error) {
	resolved, err := s.deps.Members.ResolveGroups(ctx, userID, []*core.ProjectGroup{g})
	if err != nil {
		return projectgroups.Resolved{}, svcerr.WrapOr(err, svcerr.Internal("failed to resolve the project group"))
	}
	return resolved[g.ID], nil
}

// groupProto is g as the caller sees it, with its members resolved for them.
func groupProto(ctx context.Context, userID string, g *core.ProjectGroup, resolved projectgroups.Resolved) *pb.ProjectGroup {
	members := resolved.Members
	out := &pb.ProjectGroup{
		Id:               g.ID,
		OrgId:            g.OrgID,
		CreatedByUserId:  g.CreatedBy,
		Name:             g.Name,
		Visibility:       pb.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE,
		Membership:       pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT,
		TagRule:          []string{},
		MemberProjectIds: make([]string, 0, len(members)),
		MemberCount:      int32(len(members)),
		CanEdit:          authz.ProjectGroupEditDenial(ctx, userID, g) == nil,
		CreatedAt:        g.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        g.UpdatedAt.UTC().Format(time.RFC3339),

		ShareAddedProjects:   sharesAdded(g),
		HasUnreadableMembers: resolved.Unreadable,
	}
	if authz.ProjectGroupVisibility(g) == core.ProjectGroupOrg {
		out.Visibility = pb.ResourceVisibility_RESOURCE_VISIBILITY_ORG
	}
	if g.Membership == core.ProjectGroupTagRule {
		out.Membership = pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE
		out.TagRule = append(out.TagRule, g.TagRule...)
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
