// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"errors"
	"sync"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// PROJECT GROUPS (ProjectGroupService), which the app calls folders.
//
// A group is a named list (or, for older ones, a tag rule) of projects. Who
// may see and change the group itself is decided here; what a group's members
// ARE for a caller is not a decision about the group at all: each member is a
// project, read through CanReadProject / ReadProjectAccess like any other, so
// a group grants nothing (internal/projectgroups).
//
//   - A PRIVATE group is its creator's: seen and changed by them alone, as a
//     row they own (the owner rule, deny), so a creator who has left the
//     group's org loses it. A group stored as private stays so, even when it
//     holds a shared project.
//   - An ORG group is seen by its creator and by the live members of its org
//     who can read a project in it. It is changed by its creator, or by an
//     owner or admin of the org who can see it (RequireOrgAdmin, asked
//     fresh). Every write to one is a person's act (ProjectGroupPersonDenial):
//     its name is shown to other people, and an agent's shell holds its
//     user's CLI login.
//
// (An ORG group is not stored as 'org': see internal/store
// project_group_repo_ext.go. A row read from the store says ORG either way.)
//
// Whether the caller can read a project of a group (readsMember below) is
// internal/projectgroups' to say. For a change (ProjectGroupEditDenial, and a
// change to its members) it counts only a project read as their own or as
// shared with the org: being named on one shows the folder and no more.

func projectGroupResource(g *core.ProjectGroup) resource {
	if g == nil {
		return resource{}
	}
	return resource{present: true, ownerUserID: g.CreatedBy, orgID: orgOf(g.OrgID)}
}

// orgGroup reports whether g is an ORG group.
func orgGroup(g *core.ProjectGroup) bool {
	return g != nil && g.Visibility == core.ProjectGroupOrg && orgOf(g.OrgID) != ""
}

// CanSeeProjectGroup reports whether userID may see g: its name, and the
// members of it they can read. readsMember says they can read at least one
// (for a change, see above). nil is false.
func CanSeeProjectGroup(ctx context.Context, userID string, g *core.ProjectGroup, readsMember bool) bool {
	if g == nil {
		return false
	}
	if orgGroup(g) {
		return (g.CreatedBy == userID || readsMember) && OrgMemberDenial(ctx, userID, orgOf(g.OrgID)) == nil
	}
	return decide(ctx, userID, projectGroupResource(g))
}

// ProjectGroupPersonDenial is ErrPersonRequired for a write to an ORG group
// (one that is, or is becoming, visibility) by anything but a person.
func ProjectGroupPersonDenial(ctx context.Context, visibility core.ProjectGroupVisibility) error {
	if visibility == core.ProjectGroupOrg && !personCredential(ctx) {
		return ErrPersonRequired
	}
	return nil
}

// ProjectGroupEditDenial is why userID may not rename or delete g, or change
// who sees it: nil when they may. Its creator may, while a live member of its
// org; so may an owner or admin of an ORG group's org who can see it
// (RequireOrgAdmin's refusals). An ORG group takes a person
// (ProjectGroupPersonDenial). The caller first decides whether userID may see
// g at all (CanSeeProjectGroup), so one who cannot is told nothing more.
func ProjectGroupEditDenial(ctx context.Context, userID string, g *core.ProjectGroup, readsMember bool) error {
	if g == nil || !CanSeeProjectGroup(ctx, userID, g, readsMember) {
		return ErrDenied
	}
	if !orgGroup(g) {
		return deny(ctx, userID, projectGroupResource(g))
	}
	if g.CreatedBy == userID {
		if err := ProjectGroupPersonDenial(ctx, core.ProjectGroupOrg); err != nil {
			return err
		}
		return deny(ctx, userID, projectGroupResource(g))
	}
	return projectGroupAdmin(ctx, userID, orgOf(g.OrgID))
}

// ProjectGroupCreateDenial is why userID may not create a group of
// visibility in orgID, or make one ORG: nil when they may. Any live member of
// the org may (OrgMemberDenial), an ORG one as a person
// (ProjectGroupPersonDenial); with no org (a deployment without orgs) anyone
// may make a PRIVATE one, and an ORG one is ErrDenied.
func ProjectGroupCreateDenial(ctx context.Context, userID, orgID string, visibility core.ProjectGroupVisibility) error {
	if userID == "" || endUserBound(ctx) {
		return ErrDenied
	}
	if orgID == "" {
		if visibility == core.ProjectGroupOrg {
			return ErrDenied
		}
		return nil
	}
	if err := ProjectGroupPersonDenial(ctx, visibility); err != nil {
		return err
	}
	return OrgMemberDenial(ctx, userID, orgID)
}

// ProjectFolderChange is why userID may not put project in a group (add), or
// take it out of one: nil when they may. Only an owner of the project picks
// its group (ManageProjectDenial). They, and whoever may rename the group
// (groupEdit, ProjectGroupEditDenial's answer, is nil), may take it out.
func ProjectFolderChange(ctx context.Context, userID string, project *core.Project, add bool, groupEdit error) error {
	owner := ManageProjectDenial(ctx, userID, project)
	if owner == nil {
		return nil
	}
	if add {
		return owner
	}
	return groupEdit
}

type projectGroupAdminKey struct{}

type projectGroupAdmins struct {
	mu      sync.Mutex
	answers map[[2]string]error
}

// WithProjectGroupAdminOnce returns ctx on which ProjectGroupEditDenial asks
// for a person's org role once per org, for a request that answers can_edit
// for many groups. Keep it to the one request; it never expires.
func WithProjectGroupAdminOnce(ctx context.Context) context.Context {
	return context.WithValue(ctx, projectGroupAdminKey{}, &projectGroupAdmins{answers: map[[2]string]error{}})
}

func projectGroupAdmin(ctx context.Context, userID, orgID string) error {
	once, ok := ctx.Value(projectGroupAdminKey{}).(*projectGroupAdmins)
	if !ok {
		return RequireOrgAdmin(ctx, userID, orgID)
	}
	once.mu.Lock()
	defer once.mu.Unlock()
	key := [2]string{userID, orgID}
	answer, asked := once.answers[key]
	if !asked {
		answer = RequireOrgAdmin(ctx, userID, orgID)
		once.answers[key] = answer
	}
	return answer
}

// ProjectTagsDenial is why userID may not set project's tags: nil when they
// may (owner decision, 2026-11-30). Tags are what an org group's tag rule
// selects by, so the org's administrators curate them on what the org sees:
//
//   - An owner of the project, while they may manage it (ManageProjectDenial;
//     its refusals otherwise).
//   - An owner or admin of the project's org, acting as a person, asked
//     fresh (RequireOrgAdmin's refusals), but only while it is shared with
//     the org.
//   - Anyone else, an admin of the org on a project not shared with it
//     included, is ErrDenied.
func ProjectTagsDenial(ctx context.Context, userID string, project *core.Project) error {
	r := projectResource(project)
	owner := ManageProjectDenial(ctx, userID, project)
	if owner == nil || !r.present || userID == "" || r.ownerUserID == userID {
		return owner
	}
	if r.orgID == "" || r.visibility != core.VisibilityOrg {
		return owner
	}
	admin := RequireOrgAdmin(ctx, userID, r.orgID)
	if admin != nil && errors.Is(owner, ErrMembershipUnavailable) {
		return owner
	}
	return admin
}

// ProjectGroupVisibility is who a group is for, PRIVATE or ORG, for display
// (the editor's "Who sees it" choice) and for whether it shares projects.
// Deciding who sees it from this is this package's alone.
func ProjectGroupVisibility(g *core.ProjectGroup) core.ProjectGroupVisibility {
	if orgGroup(g) {
		return core.ProjectGroupOrg
	}
	return core.ProjectGroupPrivate
}
