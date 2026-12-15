// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// PROJECT GROUPS (ProjectGroupService).
//
// A group is a named list (or tag rule) of projects. Who may see and change
// the group itself is decided here; what a group's members ARE for a caller
// is not a decision about the group at all: each member is a project, read
// through CanReadProject / ReadProjectAccess like any other, so a group never
// widens what anyone can read (internal/projectgroups).
//
//   - A PRIVATE group is its creator's: seen and changed by them alone, as a
//     row they own (the owner rule, deny), so a creator who has left the
//     group's org loses it.
//   - An ORG group is seen by every live member of its org (OrgMemberDenial)
//     and changed only by an owner or admin of the org, acting as a person
//     (RequireOrgAdmin, asked fresh).

func projectGroupResource(g *core.ProjectGroup) resource {
	if g == nil {
		return resource{}
	}
	return resource{present: true, ownerUserID: g.CreatedBy, orgID: orgOf(g.OrgID)}
}

// orgGroup reports whether g is seen by its whole org.
func orgGroup(g *core.ProjectGroup) bool {
	return g != nil && g.Visibility == core.ProjectGroupOrg && orgOf(g.OrgID) != ""
}

// CanSeeProjectGroup reports whether userID may see g (its name, rule and
// member list, which is then resolved for them). nil is false.
func CanSeeProjectGroup(ctx context.Context, userID string, g *core.ProjectGroup) bool {
	if g == nil {
		return false
	}
	if orgGroup(g) {
		return OrgMemberDenial(ctx, userID, orgOf(g.OrgID)) == nil
	}
	return decide(ctx, userID, projectGroupResource(g))
}

// ProjectGroupEditDenial is why userID may not change or delete g: nil when
// they may. A private group is its creator's (ErrDenied, ErrNotOrgMember or
// ErrMembershipUnavailable otherwise); an org group its org's owners' and
// admins' (RequireOrgAdmin's refusals). The caller first decides whether
// userID may see g at all (CanSeeProjectGroup), so one who cannot is told
// nothing more.
func ProjectGroupEditDenial(ctx context.Context, userID string, g *core.ProjectGroup) error {
	if g == nil {
		return ErrDenied
	}
	if orgGroup(g) {
		return RequireOrgAdmin(ctx, userID, orgOf(g.OrgID))
	}
	return deny(ctx, userID, projectGroupResource(g))
}

// ProjectGroupCreateDenial is why userID may not create a group of
// visibility in orgID: nil when they may. An org group needs an owner or
// admin of the org (RequireOrgAdmin); a private group needs a live member of
// it (OrgMemberDenial), or, with no org (a deployment without orgs), anyone.
// An org group with no org is ErrDenied.
func ProjectGroupCreateDenial(ctx context.Context, userID, orgID string, visibility core.ProjectGroupVisibility) error {
	if userID == "" || endUserBound(ctx) {
		return ErrDenied
	}
	if visibility == core.ProjectGroupOrg {
		if orgID == "" {
			return ErrDenied
		}
		return RequireOrgAdmin(ctx, userID, orgID)
	}
	if orgID == "" {
		return nil
	}
	return OrgMemberDenial(ctx, userID, orgID)
}

// ProjectTagsDenial is why userID may not set project's tags: nil when they
// may (owner decision, 2026-11-30). Tags are what an org group's tag rule
// selects by, so the org's administrators curate them on what the org sees:
//
//   - The project's owner, while they may write it (CanWriteProject's rule;
//     its refusals otherwise).
//   - An owner or admin of the project's org, acting as a person, asked
//     fresh (RequireOrgAdmin's refusals), but only while the owner shares it
//     with the org.
//   - Anyone else, an admin of the org on a project not shared with it
//     included, is ErrDenied.
func ProjectTagsDenial(ctx context.Context, userID string, project *core.Project) error {
	r := projectResource(project)
	if !r.present || userID == "" || r.ownerUserID == userID {
		return deny(ctx, userID, r)
	}
	if r.orgID == "" || r.visibility != core.VisibilityOrg {
		return ErrDenied
	}
	return RequireOrgAdmin(ctx, userID, r.orgID)
}

// ProjectGroupVisibility is who sees g, for display (the editor's "Who sees
// it" choice). Deciding from it is this package's alone.
func ProjectGroupVisibility(g *core.ProjectGroup) core.ProjectGroupVisibility {
	if orgGroup(g) {
		return core.ProjectGroupOrg
	}
	return core.ProjectGroupPrivate
}
