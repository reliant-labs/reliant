// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Access is the caller and the connection they act on.
type Access struct {
	Caller string
	// OrgHint is the owner_org_id a request names. It must agree with the
	// connection's own organization; it decides nothing.
	OrgHint string
	// ProjectHint is the project whose catalog an ACCOUNT workflow's
	// sub-workflows resolve against, as a run in that project would: an
	// account workflow that runs other workflows has a digest only inside a
	// project. Optional; it is checked like the workflow itself (it must
	// belong with the connection and be readable by the caller).
	ProjectHint string
}

// Grant is the workflow a request grants, as the wire names it.
type Grant struct {
	Principal core.GrantPrincipal
	// ReviewedDigest is the digest the administrator reviewed. A grant is
	// refused (ReasonReviewRequired) without it, and with one that is not the
	// workflow's current digest (ReasonDigestChanged): an administrator
	// grants exactly what they were shown.
	ReviewedDigest string
}

// ListGrants lists the connection's grants. Only a person who administers it.
func (s *Service) ListGrants(ctx context.Context, a Access, connectionID string, includeRevoked bool) (*core.Connection, []core.ConnectionGrant, error) {
	conn, err := s.administered(ctx, a.Caller, connectionID, a.OrgHint, false)
	if err != nil {
		return nil, nil, err
	}
	grants, err := s.deps.Grants.ListGrants(ctx, conn.ID, includeRevoked)
	return conn, grants, err
}

// GrantWorkflow lets one workflow version use the connection. The digest is
// computed now, from the workflow the principal names; a missing
// ReviewedDigest, or one that is not it, refuses the grant. A workflow that already holds a live grant has
// it replaced in one transaction.
func (s *Service) GrantWorkflow(ctx context.Context, a Access, connectionID string, g Grant) (*core.ConnectionGrant, error) {
	conn, err := s.administered(ctx, a.Caller, connectionID, a.OrgHint, true)
	if err != nil {
		return nil, err
	}
	p := g.Principal
	p.Kind, p.Digest = core.GrantPrincipalWorkflow, ""
	if err := s.gateRoot(ctx, a.Caller, conn, p); err != nil {
		return nil, err
	}
	if err := s.gateProjectHint(ctx, a, conn, p); err != nil {
		return nil, err
	}
	if g.ReviewedDigest == "" {
		return nil, reviewRequired()
	}
	rc, err := s.contextFor(ctx, p, "", a.ProjectHint)
	if err != nil {
		return nil, err
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return nil, wrapRead(err)
	}
	if err := s.gateClosure(ctx, a.Caller, conn, cl, ""); err != nil {
		return nil, err
	}
	if g.ReviewedDigest != cl.Digest {
		return nil, digestChanged("the workflow changed since you reviewed it; review it again")
	}
	p.Digest = cl.Digest
	grant := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: p, GrantedBy: a.Caller}
	if _, err := s.deps.Grants.SupersedeGrant(ctx, grant); err != nil {
		return nil, wrapGrantErr(err)
	}
	return grant, nil
}

// gateClosure refuses a closure with no digest, and checks its children
// belong with the connection and may be read (gateChildren).
func (s *Service) gateClosure(ctx context.Context, caller string, conn *core.Connection, cl *Closure, requestedBy string) error {
	if cl.Digest == "" {
		return noDigest(cl.Reason)
	}
	return s.gateChildren(ctx, caller, conn, cl, requestedBy)
}

// RevokeGrant ends a grant of the connection. A grant id of another
// connection is NotFound whatever organization the request names: the store
// scopes the grant by the connection the caller was just shown to administer.
func (s *Service) RevokeGrant(ctx context.Context, a Access, connectionID, grantID string) (*core.ConnectionGrant, error) {
	conn, err := s.administered(ctx, a.Caller, connectionID, a.OrgHint, true)
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Grants.RevokeGrant(ctx, conn.ID, grantID, a.Caller)
	if err != nil {
		return nil, wrapGrantErr(err)
	}
	return got, nil
}

// SetAttendedAgentAccess turns on or off the connection's use by members'
// agent chats: the attended_agent grant.
func (s *Service) SetAttendedAgentAccess(ctx context.Context, a Access, connectionID string, enabled bool) (*core.ConnectionGrant, error) {
	conn, err := s.administered(ctx, a.Caller, connectionID, a.OrgHint, true)
	if err != nil {
		return nil, err
	}
	p := core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}
	live, err := s.deps.Grants.MatchGrant(ctx, conn.ID, p)
	switch {
	case err == nil:
		if enabled {
			return live, nil
		}
		if _, err := s.deps.Grants.RevokeGrant(ctx, conn.ID, live.ID, a.Caller); err != nil {
			return nil, wrapGrantErr(err)
		}
		return nil, nil
	case !errors.Is(err, core.ErrGrantNotFound):
		return nil, err
	case !enabled:
		return nil, nil
	}
	grant := &core.ConnectionGrant{ConnectionID: conn.ID, Principal: p, GrantedBy: a.Caller}
	if err := s.deps.Grants.CreateGrant(ctx, grant); err != nil {
		if errors.Is(err, core.ErrGrantLive) {
			// Turned on by a concurrent call: it is on.
			return s.deps.Grants.MatchGrant(ctx, conn.ID, p)
		}
		return nil, wrapGrantErr(err)
	}
	return grant, nil
}

// wrapGrantErr maps a store refusal onto what the caller reads.
func wrapGrantErr(err error) error {
	switch {
	case errors.Is(err, core.ErrGrantNotFound):
		return svcerr.NotFound("connection grant")
	case errors.Is(err, core.ErrGrantConnectionNotGrantsMode):
		return svcerr.FailedPrecondition("this connection is not host-pinned, so it takes no grants")
	}
	return err
}

// wrapRead is a failure to read a workflow, as the caller reads it.
func wrapRead(err error) error {
	if svcerr.IsNotFound(err) || svcerr.IsInvalidArgument(err) || svcerr.IsFailedPrecondition(err) {
		return err
	}
	return svcerr.WithCause(svcerr.Unavailable("could not read the workflow; try again"), err)
}

func digestChanged(msg string) error {
	return svcerr.WithReason(svcerr.FailedPrecondition(msg), ReasonDigestChanged)
}

// noDigest is the refusal of a workflow whose closure has no digest, with
// what to do about its reason.
func noDigest(reason string) error {
	msg := "this workflow cannot be granted a connection: "
	switch reason {
	case "dynamic_ref":
		msg += "it runs workflows chosen at run time, so what it can run is not known"
	case "unresolvable_ref":
		msg += "a workflow it runs cannot be found or does not parse"
	case "closure_too_large":
		msg += "it runs too many workflows, or nests them too deep, to review"
	case "unfrozen_catalog":
		msg += "the workflows it runs are only fixed for a run inside a project: preview or request it with the project it runs in"
	case "builtin_refs_user_workflow":
		msg += "a builtin workflow it runs runs one of yours"
	case "presets_unreadable":
		msg += "the project's presets could not be read"
	case "shadowed":
		msg += "another workflow of the same name takes its place when it runs"
	default:
		msg += "its definition cannot be digested"
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(msg), ReasonDigestUnavailable)
}
