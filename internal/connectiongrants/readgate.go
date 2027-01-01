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
// anyway (their own, or one shared with the organization) can be previewed,
// granted or approved. The apps no longer offer to share a saved workflow, so
// for another member's the request is the way in.
//
// It widens no read anywhere else: nothing here changes a workflow's
// visibility, and the definition is returned only to the administrator of the
// connection the request was made on, and only by the grant rpcs.
const adminReadsRequestedWorkflows = true

// errNotShared is the refusal of a workflow the caller may not read.
func errNotShared() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"only its owner can put this workflow up for review: they run it once so it files an access request"),
		ReasonWorkflowNotReadable)
}

// mayReadWorkflow is whether caller, who administers conn, may read the
// workflow p names, which belongs to ownerID, as readable says the rest of the
// world would (its owner, or shared).
//
// This is the single place the read rule lives (see
// adminReadsRequestedWorkflows).
func (s *Service) mayReadWorkflow(ctx context.Context, conn *core.Connection, p core.GrantPrincipal, ownerID string, readable bool) error {
	if readable {
		return nil
	}
	if !adminReadsRequestedWorkflows {
		return errNotShared()
	}
	asked, err := s.requestedOrGranted(ctx, conn.ID, p, ownerID)
	if err != nil {
		return err
	}
	if !asked {
		return errNotShared()
	}
	return nil
}

// requestedOrGranted is whether the workflow's owner has put exactly p's
// workflow (any version) up for review on the connection: a request of theirs
// is pending, or a live grant of it came of a request of theirs. Only the
// owner's own request counts, since it is the owner who puts the workflow up
// for review: no one else's ask opens it to the administrator, and neither
// does a grant an administrator made directly, which carries no consent.
func (s *Service) requestedOrGranted(ctx context.Context, connectionID string, p core.GrantPrincipal, ownerID string) (bool, error) {
	asked, err := s.deps.Requests.HasPendingGrantRequestBy(ctx, connectionID, p, ownerID)
	if err != nil || asked {
		return asked, err
	}
	return s.deps.Grants.HasLiveWorkflowGrantFrom(ctx, connectionID, p, ownerID)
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
		if !s.sameOwner(ctx, conn, d.OrgID, d.UserID) {
			return svcerr.NotFound("workflow")
		}
		access, derr := authz.ReadWorkflowAccess(authz.WithViewerReads(ctx), caller, d)
		return s.mayReadWorkflow(ctx, conn, p, d.UserID, derr == nil && access != authz.AccessNone)
	case core.WorkflowSourceProject:
		return s.gateProjectRoot(ctx, caller, conn, p)
	}
	return svcerr.InvalidArgument("a workflow is an account or a project workflow")
}

func (s *Service) gateProjectRoot(ctx context.Context, caller string, conn *core.Connection, p core.GrantPrincipal) error {
	proj, err := s.deps.Projects.GetProject(ctx, p.ProjectID)
	if err != nil || proj == nil {
		if err == nil || svcerr.IsNotFound(err) {
			return svcerr.NotFound("workflow")
		}
		return err
	}
	if !s.sameOwner(ctx, conn, proj.OrgID, proj.UserID) {
		return svcerr.NotFound("workflow")
	}
	access, derr := authz.ReadProjectAccess(authz.WithViewerReads(ctx), caller, proj)
	return s.mayReadWorkflow(ctx, conn, p, proj.UserID, derr == nil && readsProjectDefinitions(access, proj))
}

// readsProjectDefinitions reports whether access, a decided read of proj,
// reaches what the project defines (its workflows and presets) for a
// connection's purposes. Being named on the project is not enough: that reads
// the project and the chats that follow it, and asks no connection for it.
func readsProjectDefinitions(access authz.Access, proj *core.Project) bool {
	return access != authz.AccessNone && !authz.ReadsProjectByGrantOnly(access, proj)
}

// sameOwner is whether something owned by userID in org belongs with conn: an
// organization's connection takes only that organization's workflows and
// projects, a personal one its owner's.
func (s *Service) sameOwner(ctx context.Context, conn *core.Connection, org *string, userID string) bool {
	if conn.OwnerKind == core.ConnectionOwnerOrg {
		return conn.OrgID != nil && org != nil && *org == *conn.OrgID
	}
	return authz.CanAccessPersonal(ctx, userID, conn.UserID)
}

// gateChildren checks every definition of the closure but the root, which
// gateRoot has already passed. A child belongs with the connection, and the
// administrator may read it: a workflow of another organization, or another
// account, that the root runs is never shown, and a grant that depends on it
// is refused rather than approved unseen.
//
// A saved workflow of the root's owner is read as any saved workflow is: by
// its owner, or when shared with the organization. A private one is read only
// under its owner's consent, which is a request of theirs (requestedBy, when
// the closure is one a request was made for and is being reviewed or decided)
// or, with no request in hand, a pending request or live grant of the root
// by that same owner. Sharing the root shares only the root.
func (s *Service) gateChildren(ctx context.Context, caller string, conn *core.Connection, cl *Closure, requestedBy string) error {
	for i := 1; i < len(cl.Defs); i++ {
		d := cl.Defs[i]
		switch d.Source {
		case workflowref.SourceUser:
			slug := workflowref.ProjectSlug(d.Resolved.Ref.Name)
			draft, err := s.deps.Drafts.FindWorkflowDraftBySlug(ctx, cl.OwnerID, slug)
			if err != nil {
				return err
			}
			if draft == nil || !s.sameOwner(ctx, conn, draft.OrgID, draft.UserID) {
				return svcerr.WithReason(svcerr.FailedPrecondition(
					"the workflow runs another workflow that does not belong to this connection's "+ownerWord(conn)+"; it cannot be granted"),
					ReasonWorkflowNotReadable)
			}
			access, derr := authz.ReadWorkflowAccess(authz.WithViewerReads(ctx), caller, draft)
			if derr == nil && access != authz.AccessNone {
				continue
			}
			ok, err := s.consented(ctx, conn, cl, requestedBy, draft.UserID)
			if err != nil {
				return err
			}
			if !ok {
				return errChildNotShared()
			}
		case workflowref.SourceProject:
			proj, err := s.deps.Projects.GetProject(ctx, cl.ProjectID)
			if err != nil || proj == nil || !s.sameOwner(ctx, conn, proj.OrgID, proj.UserID) {
				return svcerr.WithReason(svcerr.FailedPrecondition(
					"the workflow runs a workflow of a project that does not belong to this connection's "+ownerWord(conn)+"; it cannot be granted"),
					ReasonWorkflowNotReadable)
			}
			// A project's workflows are its catalog's: read as its presets are
			// (mayReadCatalog), or under its owner's consent.
			if s.mayReadCatalog(ctx, caller, conn, cl.ProjectID) {
				continue
			}
			ok, err := s.consented(ctx, conn, cl, requestedBy, proj.UserID)
			if err != nil {
				return err
			}
			if !ok {
				return errChildNotShared()
			}
		}
	}
	return nil
}

// consented is whether ownerID, whose private workflow the closure runs, has
// put the closure's root up for review: their request is the one in hand
// (requestedBy, when a request is being previewed or decided), or, with none
// in hand, one of theirs is pending or a grant of the root came of one.
func (s *Service) consented(ctx context.Context, conn *core.Connection, cl *Closure, requestedBy, ownerID string) (bool, error) {
	if requestedBy != "" {
		return requestedBy == ownerID, nil
	}
	return s.rootOpenedBy(ctx, conn.ID, cl, ownerID)
}

// requestConsentBy preserves the original requester's implicit consent for
// older requests, but prefers an owner's later explicit ask.
func requestConsentBy(req *core.ConnectionGrantRequest) string {
	if req.OwnerConsentBy != "" {
		return req.OwnerConsentBy
	}
	return req.RequestedBy
}

// errChildNotShared is the refusal of a private workflow that a shared one runs.
func errChildNotShared() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"it runs a private workflow of its owner; the owner runs the workflow once so it files an access request"),
		ReasonWorkflowNotReadable)
}

// rootOpenedBy is whether the closure's root was opened to review by ownerID
// (requestedOrGranted).
func (s *Service) rootOpenedBy(ctx context.Context, connectionID string, cl *Closure, ownerID string) (bool, error) {
	root := cl.Root()
	p := core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: ""}
	if root.Draft != nil {
		p.WorkflowID = root.Draft.ID
	} else {
		p.Source, p.ProjectID, p.Path = core.WorkflowSourceProject, cl.ProjectID, root.Path
	}
	return s.requestedOrGranted(ctx, connectionID, p, ownerID)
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
	if derr != nil || !readsProjectDefinitions(access, proj) || !s.sameOwner(ctx, conn, proj.OrgID, proj.UserID) {
		return svcerr.NotFound("project")
	}
	return nil
}
