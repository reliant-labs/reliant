// Copyright (c) 2027 Reliant Labs

package core

import "github.com/reliant-labs/forge/pkg/svcerr"

// MaxProjectMembers is the most people one project may name (project_members),
// viewers and added owners together. The database enforces it
// (project_members_cap).
const MaxProjectMembers = 25

// ProjectRole is what a person is on a project (project_members.role). The
// first owner is the project's user_id and holds the owner's role without a
// row. Only internal/authz decides from it, and it reads any value other than
// ProjectRoleOwner, one this build does not know included, as a viewer.
type ProjectRole string

const (
	// ProjectRoleViewer reads the project and the chats that follow it.
	ProjectRoleViewer ProjectRole = "viewer"
	// ProjectRoleOwner owns the project.
	ProjectRoleOwner ProjectRole = "owner"
)

// ReasonProjectHasOtherOwners is the x-forge-error-reason of
// ErrProjectHasOtherOwners.
const ReasonProjectHasOtherOwners = "other_owners"

// ErrProjectHasOtherOwners refuses moving a project to another org while it
// has a second owner, who may not be in that org: the move would take the
// project from them.
var ErrProjectHasOtherOwners = svcerr.WithReason(svcerr.FailedPrecondition(
	"this project has another owner, so it can't move to another organization; remove the other owners, then move it"),
	ReasonProjectHasOtherOwners)
