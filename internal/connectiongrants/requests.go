// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// File records that a run was refused the connection, for the workflow
// version it ran as, and tells the run's chat. It is what the resolver calls
// when a grants-mode connection has no grant for the principal; it asks no
// one, so the run's refusal never waits on it.
//
// principal comes from the run's own record (never from a request): its
// digest is the one the run recorded. Asking again for the same version
// returns the request that is already pending, with no second card. The
// request is made on behalf of the person whose chat the run is in.
func (s *Service) File(ctx context.Context, connectionID string, principal core.GrantPrincipal, runID, chatID string) (*core.ConnectionGrantRequest, error) {
	principal.Kind = core.GrantPrincipalWorkflow
	if err := principal.Validate(); err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	conn, err := s.deps.Connections.GetLiveConnection(ctx, connectionID)
	if err != nil {
		if errors.Is(err, core.ErrConnectionNotFound) {
			return nil, notFoundConnection()
		}
		return nil, err
	}
	chat, err := s.chatOf(ctx, runID, chatID)
	if err != nil {
		return nil, err
	}
	if chat == nil {
		return nil, svcerr.FailedPrecondition("an access request needs the run's chat to name who asked")
	}
	// A deduplicated request keeps its original requester. Record the run
	// owner's consent separately, verified against the workflow's own row.
	consentBy := ""
	switch principal.Source {
	case core.WorkflowSourceAccount:
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, principal.WorkflowID)
		if err != nil {
			return nil, err
		}
		if authz.CanAccessPersonal(ctx, chat.UserID, d.UserID) {
			consentBy = chat.UserID
		}
	case core.WorkflowSourceProject:
		p, err := s.deps.Projects.GetProject(ctx, principal.ProjectID)
		if err != nil {
			return nil, err
		}
		if authz.CanAccessPersonal(ctx, chat.UserID, p.UserID) {
			consentBy = chat.UserID
		}
	}
	req, _, err := s.deps.Requests.UpsertGrantRequest(ctx, &core.ConnectionGrantRequest{
		ConnectionID: conn.ID, Workflow: principal, RequestedBy: chat.UserID, RunID: runID, Context: contextOfChat(chat), OwnerConsentBy: consentBy,
	})
	if err != nil {
		return nil, err
	}
	if err := s.raiseCard(ctx, conn, req, chat, runID); err != nil {
		// The request stands, and an administrator finds it under
		// Settings → Integrations → the connection → Requests: a card that
		// could not be raised must not fail the run's refusal.
		s.log.WarnContext(ctx, "could not raise the card of a connection access request", "request_id", req.ID, "error", err)
	}
	return req, nil
}

// chatOf is the chat a request is made from: the run's, when one is named,
// else chatID. A run and a chat that disagree name no chat.
func (s *Service) chatOf(ctx context.Context, runID, chatID string) (*core.Chat, error) {
	if runID != "" {
		run, err := s.deps.Runs.LoadWorkflow(ctx, runID)
		if err != nil || run == nil {
			if err != nil && !svcerr.IsNotFound(err) {
				return nil, err
			}
			return nil, nil
		}
		if chatID != "" && chatID != run.ChatID {
			return nil, nil
		}
		chatID = run.ChatID
	}
	if chatID == "" {
		return nil, nil
	}
	chat, err := s.deps.Chats.GetChat(ctx, chatID)
	if err != nil {
		if svcerr.IsNotFound(err) || errors.Is(err, core.ErrChatNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return chat, nil
}

// RequestAccess is a member's ask (the web "Request access"): the server
// computes the workflow's digest, so what is asked for is what is there now.
// The caller must be a live member of the connection's organization (or its
// owner) and may read the workflow. A run, when named, must be the caller's.
func (s *Service) RequestAccess(ctx context.Context, a Access, connectionID string, p core.GrantPrincipal, runID string) (*core.ConnectionGrantRequest, error) {
	conn, err := s.connection(ctx, connectionID, a.OrgHint)
	if err != nil {
		return nil, err
	}
	if err := s.member(ctx, a.Caller, conn); err != nil {
		return nil, err
	}
	if conn.AccessMode != core.ConnectionAccessGrants {
		return nil, svcerr.FailedPrecondition("this connection is not host-pinned, so it takes no access requests")
	}
	p.Kind, p.Digest = core.GrantPrincipalWorkflow, ""
	if err := s.readableByCaller(ctx, a.Caller, conn, p); err != nil {
		return nil, err
	}
	var chat *core.Chat
	if runID != "" {
		if c, err := s.chatOf(ctx, runID, ""); err == nil && c != nil && authz.CanOwnChat(ctx, a.Caller, c) {
			chat = c
		} else {
			runID = ""
		}
	}
	if err := s.gateProjectHint(ctx, a, conn, p); err != nil {
		return nil, err
	}
	rc, err := s.contextFor(ctx, p, runID, a.ProjectHint)
	if err != nil {
		return nil, err
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return nil, wrapRead(err)
	}
	if cl.Digest == "" {
		return nil, noDigest(cl.Reason)
	}
	p.Digest = cl.Digest
	consentBy := ""
	if cl.OwnerID == a.Caller {
		consentBy = a.Caller
	}
	req, _, err := s.deps.Requests.UpsertGrantRequest(ctx, &core.ConnectionGrantRequest{
		ConnectionID: conn.ID, Workflow: p, RequestedBy: a.Caller, RunID: runID, Context: rc, OwnerConsentBy: consentBy,
	})
	if err != nil {
		return nil, err
	}
	if chat != nil {
		if err := s.raiseCard(ctx, conn, req, chat, runID); err != nil {
			s.log.WarnContext(ctx, "could not raise the card of a connection access request", "request_id", req.ID, "error", err)
		}
	}
	return req, nil
}

// readableByCaller is whether a plain member may read the workflow they ask
// access for: their own, or one shared with the organization. There is no
// administrator exception here: a member asks about what is theirs.
func (s *Service) readableByCaller(ctx context.Context, caller string, conn *core.Connection, p core.GrantPrincipal) error {
	switch p.Source {
	case core.WorkflowSourceAccount:
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, p.WorkflowID)
		if err != nil {
			if svcerr.IsNotFound(err) {
				return svcerr.NotFound("workflow")
			}
			return err
		}
		access, derr := authz.ReadWorkflowAccess(authz.WithViewerReads(ctx), caller, d)
		if derr != nil || access == authz.AccessNone || !s.sameOwner(ctx, conn, d.OrgID, d.UserID) {
			return svcerr.NotFound("workflow")
		}
	case core.WorkflowSourceProject:
		return s.projectReadableByCaller(ctx, caller, conn, p.ProjectID)
	default:
		return svcerr.InvalidArgument("a workflow is an account or a project workflow")
	}
	return nil
}

func (s *Service) projectReadableByCaller(ctx context.Context, caller string, conn *core.Connection, projectID string) error {
	proj, err := s.deps.Projects.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		if err == nil || svcerr.IsNotFound(err) {
			return svcerr.NotFound("workflow")
		}
		return err
	}
	access, derr := authz.ReadProjectAccess(authz.WithViewerReads(ctx), caller, proj)
	if derr != nil || access == authz.AccessNone || !s.sameOwner(ctx, conn, proj.OrgID, proj.UserID) {
		return svcerr.NotFound("workflow")
	}
	return nil
}

// RequestFilter selects the requests ListRequests returns.
type RequestFilter struct {
	// ConnectionID keeps one connection's requests. Unset lists those of
	// every connection the caller administers in the organization the Access
	// names (or their own personal ones, with none).
	ConnectionID string
	// Status is core.GrantRequest*; empty lists pending ones.
	Status string
	Limit  int
	// After is the last request of the previous page.
	After *core.ConnectionGrantRequest
}

// ListRequests lists the access requests the caller can decide, newest
// first. The connection ids it lists are built from connections the caller
// was shown to administer, never from the request, and an empty set lists
// nothing (the store refuses an unscoped read).
func (s *Service) ListRequests(ctx context.Context, a Access, f RequestFilter) ([]core.ConnectionGrantRequest, map[string]*core.Connection, error) {
	var conns []*core.Connection
	switch {
	case f.ConnectionID != "":
		c, err := s.administered(ctx, a.Caller, f.ConnectionID, a.OrgHint, true)
		if err != nil {
			return nil, nil, err
		}
		conns = []*core.Connection{c}
	case a.OrgHint != "":
		if err := s.requireAdmin(ctx, a.Caller, &a.OrgHint); err != nil {
			return nil, nil, err
		}
		all, err := s.deps.Connections.ListOwnedConnections(ctx, core.OrgConnectionOwner(a.OrgHint), "")
		if err != nil {
			return nil, nil, err
		}
		conns = all
	default:
		if a.Caller == "" {
			return nil, nil, svcerr.Unauthenticated("user ID not found in context")
		}
<<<<<<< HEAD
=======
		if err := requirePerson(ctx, "list connection access requests"); err != nil {
			return nil, nil, err
		}
>>>>>>> refs/remotes/origin/main
		all, err := s.deps.Connections.ListOwnedConnections(ctx, core.UserConnectionOwner(a.Caller), "")
		if err != nil {
			return nil, nil, err
		}
		conns = all
	}
	byID := make(map[string]*core.Connection, len(conns))
	ids := make([]string, 0, len(conns))
	for _, c := range conns {
		if c.AccessMode == core.ConnectionAccessGrants {
			byID[c.ID] = c
			ids = append(ids, c.ID)
		}
	}
	status := f.Status
	if status == "" {
		status = core.GrantRequestPending
	}
	filter := core.GrantRequestFilter{ConnectionIDs: ids, Status: status, Limit: f.Limit}
	if f.After != nil {
		filter.BeforeCreatedAt, filter.BeforeID = f.After.CreatedAt, f.After.ID
	}
	reqs, err := s.deps.Requests.ListGrantRequests(ctx, filter)
	return reqs, byID, err
}

// Decision is the answer to a request.
type Decision struct {
	// RequestID names the request; the connection it is for is read from the
	// request itself.
	RequestID string
	Approve   bool
	// ReviewedDigest is the digest the administrator reviewed. An approval is
	// refused (ReasonReviewRequired) without it, and unless it is both the
	// request's and the workflow's current one: an administrator approves
	// exactly what they were shown. A denial needs none.
	ReviewedDigest string
}

// Decide approves or denies a pending request, as a person who administers
// its connection.
//
// The connection is the one the request is for, read from the request; the
// caller is judged against that connection's own organization, so a request
// of another organization, or one named with the wrong owner_org_id, is not
// found. An approval re-computes the workflow's digest NOW, by the function
// and rules a run uses: a workflow that changed since the request marks it
// stale and refuses; the grant that follows binds exactly the digest
// computed. Making the grant, deciding the request and closing its card are
// one transaction, so the old version stops working the moment the new one is
// approved, and a request is decided once.
func (s *Service) Decide(ctx context.Context, a Access, d Decision) (*core.ConnectionGrantRequest, *core.ConnectionGrant, error) {
	connectionID, err := s.deps.Requests.GrantRequestConnectionID(ctx, d.RequestID)
	if err != nil {
		if errors.Is(err, core.ErrGrantRequestNotFound) {
			return nil, nil, requestNotFound()
		}
		return nil, nil, err
	}
	// The role is judged first, whatever the credential: whoever does not
	// administer the connection finds no request, an agent's credential
	// included. Only a person who does is then told human_only.
	conn, err := s.administeredByRole(ctx, a.Caller, connectionID, a.OrgHint)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, nil, requestNotFound()
		}
		return nil, nil, err
	}
	if err := requirePerson(ctx, "manage who may use a connection"); err != nil {
		return nil, nil, err
	}
	req, err := s.deps.Requests.GetGrantRequest(ctx, conn.ID, d.RequestID)
	if err != nil {
		if errors.Is(err, core.ErrGrantRequestNotFound) {
			return nil, nil, requestNotFound()
		}
		return nil, nil, err
	}
	if req.Status != core.GrantRequestPending {
		// A card still open for a decided request is closed by the attempt.
		if err := s.closeStaleCard(ctx, req, a.Caller); err != nil {
			s.log.WarnContext(ctx, "could not close the card of a decided access request", "request_id", req.ID, "error", err)
		}
		return nil, nil, core.ErrGrantRequestNotPending
	}
	if !d.Approve {
		var out *core.ConnectionGrantRequest
		err := s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
			var err error
			if out, err = s.deps.Requests.DecideGrantRequest(ctx, conn.ID, req.ID, core.GrantRequestDenied, a.Caller); err != nil {
				return err
			}
			return s.closeCard(ctx, out, "denied", a.Caller)
		})
		return out, nil, wrapDecideErr(err)
	}

	p := req.Workflow
	if d.ReviewedDigest == "" {
		return nil, nil, reviewRequired()
	}
	if d.ReviewedDigest != p.Digest {
		return nil, nil, reviewedMismatch()
	}
	if err := s.gateRoot(ctx, a.Caller, conn, p); err != nil {
		return nil, nil, err
	}
	rc, err := s.requestContext(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if rc.ProjectID != "" {
		// The project the digest was computed in is gone: nothing can be
		// recomputed in it, and a run in it can never be started again.
		if _, perr := s.deps.Projects.GetProject(ctx, rc.ProjectID); perr != nil {
			if !svcerr.IsNotFound(perr) {
				return nil, nil, wrapRead(perr)
			}
			if err := s.markStale(ctx, conn.ID, req, a.Caller); err != nil {
				return nil, nil, err
			}
			return nil, nil, svcerr.WithReason(svcerr.FailedPrecondition(
				"the project this request was made in no longer exists; the next run will file a new one"), ReasonRequestStale)
		}
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return nil, nil, wrapRead(err)
	}
	if cl.Digest == "" {
		// Not computable now (a missing catalog, a ref that no longer
		// resolves, an outage): the request stays pending, since nothing
		// shows the workflow changed.
		return nil, nil, noDigest(cl.Reason)
	}
	if cl.Digest != p.Digest {
		if err := s.markStale(ctx, conn.ID, req, a.Caller); err != nil {
			return nil, nil, err
		}
		return nil, nil, svcerr.WithReason(svcerr.FailedPrecondition(
			"the workflow changed since this request; the next run will file a new one"), ReasonRequestStale)
	}
	if err := s.gateChildren(ctx, a.Caller, conn, cl, requestConsentBy(req)); err != nil {
		return nil, nil, err
	}

	var out *core.ConnectionGrantRequest
	grant := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: p, GrantedBy: a.Caller, RequestID: req.ID}
	err = s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		var err error
		if out, err = s.deps.Requests.DecideGrantRequest(ctx, conn.ID, req.ID, core.GrantRequestApproved, a.Caller); err != nil {
			return err
		}
		if _, err = s.deps.Grants.SupersedeGrant(ctx, grant); err != nil {
			return err
		}
		return s.closeCard(ctx, out, "approved", a.Caller)
	})
	if err != nil {
		return nil, nil, wrapDecideErr(err)
	}
	return out, grant, nil
}

// markStale records that the workflow moved on from the request, so no one
// approves it later and the card closes. It is its own transaction: the
// refusal that follows must not undo it.
func (s *Service) markStale(ctx context.Context, connectionID string, req *core.ConnectionGrantRequest, by string) error {
	return s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		out, err := s.deps.Requests.DecideGrantRequest(ctx, connectionID, req.ID, core.GrantRequestStale, by)
		if err != nil {
			if errors.Is(err, core.ErrGrantRequestNotPending) {
				return nil
			}
			return err
		}
		return s.closeCard(ctx, out, "stale", by)
	})
}

// requestContext is the context a request's digest was computed in. A request
// filed before the context was recorded has none: it is the run's own as it is
// now, or the workflow's default.
func (s *Service) requestContext(ctx context.Context, req *core.ConnectionGrantRequest) (core.GrantRequestContext, error) {
	if req.Context != (core.GrantRequestContext{}) {
		return req.Context, nil
	}
	return s.contextFor(ctx, req.Workflow, req.RunID, "")
}

// closeStaleCard closes the open card of a request that is already decided, in
// the state the request is in, so a card never outlives its request.
func (s *Service) closeStaleCard(ctx context.Context, req *core.ConnectionGrantRequest, by string) error {
	outcome := req.Status
	switch outcome {
	case core.GrantRequestApproved, core.GrantRequestDenied, core.GrantRequestStale:
	default:
		return nil
	}
	return s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		return s.closeCard(ctx, req, outcome, by)
	})
}

func requestNotFound() error { return svcerr.NotFound("connection grant request") }

func reviewRequired() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"review the workflow first: an access request is approved only against the version you were shown"),
		ReasonReviewRequired)
}

func reviewedMismatch() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"the version you reviewed is not the version of this request or of the workflow now; review it again"),
		ReasonReviewedDigestMismatch)
}

func wrapDecideErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, core.ErrGrantRequestNotFound):
		return requestNotFound()
	}
	return wrapGrantErr(err)
}

// DisplayName is a workflow's name for display: a saved workflow's own, or a
// project workflow's file.
func (s *Service) DisplayName(ctx context.Context, p core.GrantPrincipal) string {
	if p.Source == core.WorkflowSourceAccount && p.WorkflowID != "" {
		if d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, p.WorkflowID); err == nil && d != nil {
			return d.Name
		}
		return ""
	}
	return p.Path
}

// DecideFromCard is Decide for Approve or Deny on a request's chat card: the
// decider is the person who administers the request's connection, not the
// chat's owner as such, and the same checks and the same transaction apply.
// The card's own state is closed by Decide, with the request. A card carries
// no review of the workflow, so Approve from it is refused with
// ReasonReviewRequired, whoever asks: an administrator approves a request
// after reviewing it (PreviewWorkflowDigest), with the digest they saw.
// Deny needs no review.
func (s *Service) DecideFromCard(ctx context.Context, caller, requestID string, approve bool) error {
	_, _, err := s.Decide(ctx, Access{Caller: caller}, Decision{RequestID: requestID, Approve: approve})
	return err
}

// Filer is the resolver's way to file an access request: Service.File without
// its result, which the refused run does not wait on. It satisfies
// connections.GrantRequestFiler.
type Filer struct{ svc *Service }

// Filer is s as the resolver's GrantRequestFiler.
func (s *Service) Filer() Filer { return Filer{svc: s} }

// File files the request, and returns only whether that failed.
func (f Filer) File(ctx context.Context, connectionID string, principal core.GrantPrincipal, runID, chatID string) error {
	_, err := f.svc.File(ctx, connectionID, principal, runID, chatID)
	return err
}
