// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// ReasonWorkflowNotReadable is the error reason of a grant, approval or
// preview of a workflow the administrator cannot read.
const ReasonWorkflowNotReadable = "connection_grant_workflow_not_readable"

// adminReadsRequestedWorkflows is the one switch of the request-gated admin
// read. True: an owner or admin of the connection's organization may read,
// through the grant rpcs only, a workflow of that same organization that its
// owner has not shared, but only while an access request for exactly that
// workflow is pending on the connection, or a grant of it is live. The
// request is the owner's own act of putting the workflow up for review: it is
// filed by a run of it. False: only a workflow the administrator can read
// anyway (their own, or one its owner shared with the organization) can be
// previewed, granted or approved, and the owner shares it first.
//
// It widens no read anywhere else: nothing here changes a workflow's
// visibility, and the definition is returned only to the administrator of the
// connection the request was made on, and only by the grant rpcs.
const adminReadsRequestedWorkflows = true

// errNotShared is the refusal of a workflow the caller may not read.
func errNotShared() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"the workflow's owner must share it with the organization, or run it once so it files an access request"),
		ReasonWorkflowNotReadable)
}

// mayReadWorkflow is whether caller, who administers conn, may read the
// workflow p names, which belongs to ownerID in org workflowOrg (nil: none),
// as readable says the rest of the world would (its owner, or shared).
//
// This is the single place the read rule lives (see
// adminReadsRequestedWorkflows).
func (s *Service) mayReadWorkflow(ctx context.Context, conn *core.Connection, p core.GrantPrincipal, readable bool) error {
	if readable {
		return nil
	}
	if !adminReadsRequestedWorkflows {
		return errNotShared()
	}
	asked, err := s.requestedOrGranted(ctx, conn.ID, p)
	if err != nil {
		return err
	}
	if !asked {
		return errNotShared()
	}
	return nil
}

// requestedOrGranted is whether a request for exactly p's workflow (any
// version) is pending on the connection, or a grant of it is live.
func (s *Service) requestedOrGranted(ctx context.Context, connectionID string, p core.GrantPrincipal) (bool, error) {
	want := identityOf(p)
	reqs, err := s.deps.Requests.ListGrantRequests(ctx, core.GrantRequestFilter{
		ConnectionIDs: []string{connectionID}, Status: core.GrantRequestPending, Limit: 500,
	})
	if err != nil {
		return false, err
	}
	for _, r := range reqs {
		if identityOf(r.Workflow) == want {
			return true, nil
		}
	}
	grants, err := s.deps.Grants.ListGrants(ctx, connectionID, false)
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		if g.Live() && identityOf(g.Principal) == want {
			return true, nil
		}
	}
	return false, nil
}

// gateRoot checks that the workflow p names may be granted on conn by caller,
// and returns its display name. It looks at the workflow's own row, never at
// anything the request claims:
//
//   - a workflow of another organization, or (for a personal connection) of
//     someone else, does not exist for this connection (NotFound);
//   - one that exists is read by the rule above.
func (s *Service) gateRoot(ctx context.Context, caller string, conn *core.Connection, p core.GrantPrincipal) error {
	switch p.Source {
	case core.WorkflowSourceAccount:
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, p.WorkflowID)
		if err != nil {
			if svcerr.IsNotFound(err) {
				return svcerr.NotFound("workflow")
			}
			return err
		}
		if !s.sameOwner(conn, d.OrgID, d.UserID) {
			return svcerr.NotFound("workflow")
		}
		access, derr := authz.ReadWorkflowAccess(authz.WithViewerReads(ctx), caller, d)
		return s.mayReadWorkflow(ctx, conn, p, derr == nil && access != authz.AccessNone)
	case core.WorkflowSourceProject:
		proj, err := s.deps.Projects.GetProject(ctx, p.ProjectID)
		if err != nil || proj == nil {
			if err == nil || svcerr.IsNotFound(err) {
				return svcerr.NotFound("workflow")
			}
			return err
		}
		if !s.sameOwner(conn, proj.OrgID, proj.UserID) {
			return svcerr.NotFound("workflow")
		}
		access, derr := authz.ReadProjectAccess(authz.WithViewerReads(ctx), caller, proj)
		return s.mayReadWorkflow(ctx, conn, p, derr == nil && access != authz.AccessNone)
	}
	return svcerr.InvalidArgument("a workflow is an account or a project workflow")
}

// sameOwner is whether something owned by userID in org belongs with conn: an
// organization's connection takes only that organization's workflows and
// projects, a personal one its owner's.
func (s *Service) sameOwner(conn *core.Connection, org *string, userID string) bool {
	if conn.OwnerKind == core.ConnectionOwnerOrg {
		return conn.OrgID != nil && org != nil && *org == *conn.OrgID
	}
	return userID == conn.UserID
}

// gateChildren checks every definition of the closure but the root, which
// gateRoot has already passed. A child is the same owner's, so it is shown on
// the root's gate, but only when it belongs with the connection too: a
// workflow of another organization, or another account, that the root runs
// is never shown, and a grant that depends on it is refused rather than
// approved unseen.
func (s *Service) gateChildren(ctx context.Context, conn *core.Connection, cl *Closure) error {
	for i := 1; i < len(cl.Defs); i++ {
		d := cl.Defs[i]
		switch d.Source {
		case workflowref.SourceUser:
			slug := workflowref.ProjectSlug(d.Resolved.Ref.Name)
			draft, err := s.deps.Drafts.FindWorkflowDraftBySlug(ctx, cl.OwnerID, slug)
			if err != nil {
				return err
			}
			if draft == nil || !s.sameOwner(conn, draft.OrgID, draft.UserID) {
				return svcerr.WithReason(svcerr.FailedPrecondition(
					"the workflow runs another workflow that does not belong to this connection's "+ownerWord(conn)+"; it cannot be granted"),
					ReasonWorkflowNotReadable)
			}
		case workflowref.SourceProject:
			proj, err := s.deps.Projects.GetProject(ctx, cl.ProjectID)
			if err != nil || proj == nil || !s.sameOwner(conn, proj.OrgID, proj.UserID) {
				return svcerr.WithReason(svcerr.FailedPrecondition(
					"the workflow runs a workflow of a project that does not belong to this connection's "+ownerWord(conn)+"; it cannot be granted"),
					ReasonWorkflowNotReadable)
			}
		}
	}
	return nil
}

func ownerWord(conn *core.Connection) string {
	if conn.OwnerKind == core.ConnectionOwnerOrg {
		return "organization"
	}
	return "owner"
}

// gateProjectHint checks the project an account workflow's digest is to be
// computed in: it must belong with the connection and be one the caller can
// read, or it looks absent. A project workflow names its own project, and a
// hint beside one is ignored.
func (s *Service) gateProjectHint(ctx context.Context, a Access, conn *core.Connection, p core.GrantPrincipal) error {
	if a.ProjectHint == "" || p.Source != core.WorkflowSourceAccount {
		return nil
	}
	proj, err := s.deps.Projects.GetProject(ctx, a.ProjectHint)
	if err != nil || proj == nil {
		if err == nil || svcerr.IsNotFound(err) {
			return svcerr.NotFound("project")
		}
		return err
	}
	access, derr := authz.ReadProjectAccess(authz.WithViewerReads(ctx), a.Caller, proj)
	if derr != nil || access == authz.AccessNone || !s.sameOwner(conn, proj.OrgID, proj.UserID) {
		return svcerr.NotFound("project")
	}
	return nil
}
