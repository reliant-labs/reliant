// Copyright (c) 2025 Reliant Labs
package connectiongrants

import (
	"context"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// MatchForTest is the live grant of exactly p on the connection.
func (s *Service) MatchForTest(ctx context.Context, connectionID string, p core.GrantPrincipal) (*core.ConnectionGrant, error) {
	return s.deps.Grants.MatchGrant(ctx, connectionID, p)
}

// ListGrantsForTest is every grant of the connection, revoked ones too.
func (s *Service) ListGrantsForTest(ctx context.Context, connectionID string) ([]core.ConnectionGrant, error) {
	return s.deps.Grants.ListGrants(ctx, connectionID, true)
}

// WithMembership is ctx with m as the membership.
func WithMembership(ctx context.Context, m authz.Membership) context.Context {
	return authz.WithMembership(ctx, m)
}

// DigestForTest is p's closure digest as the server computes it now.
func (s *Service) DigestForTest(ctx context.Context, p core.GrantPrincipal) (string, error) {
	rc, err := s.contextFor(ctx, p, "", "")
	if err != nil {
		return "", err
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return "", err
	}
	return cl.Digest, nil
}

// ReasonForTest is why p has no digest.
func (s *Service) ReasonForTest(ctx context.Context, p core.GrantPrincipal) string {
	rc, err := s.contextFor(ctx, p, "", "")
	if err != nil {
		return "error: " + err.Error()
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return "error: " + err.Error()
	}
	return cl.Reason
}

// DigestInRunForTest is p's closure digest as the server computes it in the
// context of runID's chat.
func (s *Service) DigestInRunForTest(ctx context.Context, p core.GrantPrincipal, runID string) (string, error) {
	rc, err := s.contextFor(ctx, p, runID, "")
	if err != nil {
		return "", err
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return "", err
	}
	return cl.Digest, nil
}
