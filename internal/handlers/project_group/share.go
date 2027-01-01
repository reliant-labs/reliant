package project_group

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// SHARING A GROUP'S PROJECTS (owner, 2026-12-22; org-sharing mockup c).
//
// An org group whose projects are private is shown to its creator alone. A
// create or update can share the caller's own member projects with the org in
// the transaction that changes the group (share_project_ids), and an explicit
// org group can share each project an editor adds that the editor owns
// (share_added_projects; UpdateProjectGroup says when that is not acted on).
// Each share is the one SetProjectVisibility
// makes: authz.ProjectShareChange decides it (only a project's owner shares,
// acting as a person), and Shares.ApplyShareChange writes the visibility and
// its share event together, while the org_feed_projects trigger reports it to
// the org's feed. Nothing here ever makes a project private.

// Shares writes a project's visibility with its share event: the writer
// SharingService.SetProjectVisibility uses. store.ShareEventExtStore
// satisfies it. It runs in the edit's transaction (Deps.Tx), so a group's
// change and the shares it makes land together.
type Shares interface {
	ApplyShareChange(ctx context.Context, c core.ShareChange) (bool, error)
}

// The x-forge-error-reason values a share is refused with: the same ones
// SharingService.SetProjectVisibility answers (internal/handlers/sharing).
const (
	reasonNoOrg     = "no_org"
	reasonOwnerOnly = "owner_only"
)

// groupShares reports whether g shares projects with its org at all: an org
// group. share_added_projects further needs an explicit one.
func groupShares(g *core.ProjectGroup) bool {
	return authz.ProjectGroupVisibility(g) == core.ProjectGroupOrg
}

// sharesAdded reports whether g shares the projects an editor adds to it.
func sharesAdded(g *core.ProjectGroup) bool {
	return g.ShareAddedProjects && groupShares(g) && g.Membership == core.ProjectGroupExplicit
}

// requestedShares is the projects a request asks to share, each a member of
// g (as changed) the caller may read, in the order asked. One the caller may
// not read is NOT_FOUND, as memberList answers; one that is not a member of
// g is INVALID_ARGUMENT.
func (s *Service) requestedShares(ctx context.Context, userID string, g *core.ProjectGroup, ids []string) ([]*core.Project, error) {
	var asked []string
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		asked = append(asked, id)
	}
	if len(asked) == 0 {
		return nil, nil
	}
	if !groupShares(g) {
		return nil, svcerr.InvalidArgument("only a group everyone in the organization sees shares its projects: make it ORG to share them")
	}
	if len(asked) > core.MaxProjectGroupMembers {
		return nil, svcerr.InvalidArgument("share at most 200 projects at once")
	}
	readable, err := s.deps.Members.Readable(ctx, userID, asked)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	inList := make(map[string]bool, len(g.MemberIDs))
	for _, id := range g.MemberIDs {
		inList[id] = true
	}
	org := orgOf(g.OrgID)
	out := make([]*core.Project, 0, len(asked))
	for _, id := range asked {
		m, ok := readable[id]
		if !ok || orgOf(m.Project.OrgID) != org {
			return nil, svcerr.NotFound("project " + id)
		}
		if !memberOf(g, m.Project, inList) {
			return nil, svcerr.InvalidArgument("project " + id + " is not in this group, so the group does not share it")
		}
		out = append(out, m.Project)
	}
	return out, nil
}

// memberOf reports whether p is one of g's projects: listed in an explicit
// group, or carrying a tag of a tag-rule group's rule.
func memberOf(g *core.ProjectGroup, p *core.Project, listed map[string]bool) bool {
	if g.Membership != core.ProjectGroupTagRule {
		return listed[p.ID]
	}
	for _, tag := range p.Tags {
		for _, ruled := range g.TagRule {
			if tag == ruled {
				return true
			}
		}
	}
	return false
}

// keepPrivate is the set of a request's keep_private_project_ids: projects
// the person chose not to share. One also asked to be shared is
// INVALID_ARGUMENT: the request contradicts itself.
func keepPrivate(share, keep []string) (map[string]bool, error) {
	out := make(map[string]bool, len(keep))
	for _, id := range keep {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	for _, id := range share {
		if out[strings.TrimSpace(id)] {
			return nil, svcerr.InvalidArgument("project " + id + " is both to share and to keep private: name it in one list")
		}
	}
	return out, nil
}

// addedOwnShares is the projects an edit added to g (its members now, less
// before) that userID owns and has not shared, while g shares what is added
// (sharesAdded), less those the person chose to keep private (kept).
// Another person's project is never among them: only its owner shares it.
func (s *Service) addedOwnShares(ctx context.Context, userID string, g *core.ProjectGroup, before []string, kept map[string]bool) ([]*core.Project, error) {
	if !sharesAdded(g) {
		return nil, nil
	}
	had := make(map[string]bool, len(before))
	for _, id := range before {
		had[id] = true
	}
	var added []string
	for _, id := range g.MemberIDs {
		if !had[id] && !kept[id] {
			added = append(added, id)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	readable, err := s.deps.Members.Readable(ctx, userID, added)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the projects"))
	}
	org := orgOf(g.OrgID)
	var out []*core.Project
	for _, id := range added {
		// Recheck the org: a project may have moved since member validation.
		// Not a viewer's read is the owner's (authz.ReadProjectAccess decided it).
		m, ok := readable[id]
		if !ok || orgOf(m.Project.OrgID) != org || m.Viewer || authz.ProjectVisibility(m.Project) == core.VisibilityOrg {
			continue
		}
		out = append(out, m.Project)
	}
	return out, nil
}

// shareProjects shares each of projects with its org, in ctx's transaction,
// as SetProjectVisibility shares one. One already shared is skipped; one the
// caller may not share refuses the whole edit, so the group's change and its
// shares land together or not at all. It returns the ids it shared.
func (s *Service) shareProjects(ctx context.Context, userID string, projects []*core.Project) ([]string, error) {
	var shared []string
	done := map[string]bool{}
	for _, p := range projects {
		if done[p.ID] {
			continue
		}
		done[p.ID] = true
		if authz.ProjectVisibility(p) == core.VisibilityOrg {
			continue
		}
		change, err := authz.ProjectShareChange(ctx, userID, p, core.VisibilityOrg)
		if err != nil {
			return nil, projectShareRefusal(ctx, p, err)
		}
		changed, err := s.deps.Shares.ApplyShareChange(ctx, change)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to share "+p.Name))
		}
		if changed {
			shared = append(shared, p.ID)
		}
	}
	return shared, nil
}

// projectShareRefusal is the answer to a share authz refused, as
// SetProjectVisibility answers it, naming the project.
func projectShareRefusal(ctx context.Context, p *core.Project, err error) error {
	switch {
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	case errors.Is(err, authz.ErrPersonRequired):
		return auth.RequirePerson(ctx, "share a project with your organization")
	case errors.Is(err, authz.ErrShareNeedsOrg):
		return svcerr.WithReason(svcerr.FailedPrecondition(
			p.Name+" belongs to no organization, so there is no one to share it with"), reasonNoOrg)
	case errors.Is(err, authz.ErrOnlyOwnerShares):
		return svcerr.WithReason(svcerr.PermissionDenied("only the owner of "+p.Name+" can share it"), reasonOwnerOnly)
	default:
		return svcerr.NotFound("project " + p.ID)
	}
}

// shareAddedFlag applies a request's share_added_projects to g (as changed),
// and clears the flag on a group that can no longer share what is added (it
// became PRIVATE or TAG_RULE). requested is nil when the request leaves it.
func shareAddedFlag(g *core.ProjectGroup, requested *bool) error {
	if requested != nil {
		g.ShareAddedProjects = *requested
	}
	if !g.ShareAddedProjects || sharesAdded(g) {
		return nil
	}
	if requested != nil && *requested {
		return svcerr.InvalidArgument("only an explicit group everyone in the organization sees can share the projects added to it")
	}
	g.ShareAddedProjects = false
	return nil
}
