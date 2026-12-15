// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// WorkflowVersion is one workflow version as a request for a hosted secret
// names it (internal/secretrequests): the digest a run of it starting now
// would record, the ref a run of it is started with (and so the name its
// runs record), and its display name.
type WorkflowVersion struct {
	Digest string
	Ref    string
	Name   string
}

// WorkflowVersionOf is p's current version, computed by the rules an access
// request's digest is (closureOf), in the context of projectHint's project.
// It reads the workflow as its owner's: the caller decides who may ask. A
// workflow whose digest cannot be computed is FailedPrecondition
// (ReasonDigestUnavailable), naming why.
func (s *Service) WorkflowVersionOf(ctx context.Context, p core.GrantPrincipal, projectHint string) (WorkflowVersion, error) {
	p.Kind, p.Digest = core.GrantPrincipalWorkflow, ""
	rc, err := s.contextFor(ctx, p, "", projectHint)
	if err != nil {
		return WorkflowVersion{}, err
	}
	c, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return WorkflowVersion{}, err
	}
	if c.Digest == "" {
		return WorkflowVersion{}, svcerr.WithReason(svcerr.FailedPrecondition(
			"this workflow's version cannot be pinned ("+c.Reason+"), so it cannot be granted a secret"), ReasonDigestUnavailable)
	}
	v := WorkflowVersion{Digest: c.Digest, Name: c.Name}
	switch p.Source {
	case core.WorkflowSourceAccount:
		if root := c.Root(); root.Draft != nil {
			v.Ref = root.Draft.Slug
		}
	case core.WorkflowSourceProject:
		if v.Ref, err = s.projectRef(ctx, p); err != nil {
			return WorkflowVersion{}, err
		}
	}
	return v, nil
}
