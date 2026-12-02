// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/authz"
)

// memberOf is authz.OrgMembershipDenial over membership, bounded by
// checkTimeout: so a credential bound to another org is refused here exactly
// as it is at every org resource. err is set only for an outage (or a check
// that ran out of time); any other refusal is (false, nil).
func memberOf(ctx context.Context, membership Membership, userID, orgID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	switch err := authz.OrgMembershipDenial(authz.WithMembership(ctx, membership), userID, orgID); {
	case err == nil:
		return true, nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return false, err
	default:
		return false, nil
	}
}

// anyMember reports whether userID is a live member of one of orgs, asking
// one org at a time and stopping at the first yes. The checks run on a fork
// of the credential binding (gate.AllowedForUser has why), and are
// bounded together by allowedForUserTimeout.
func anyMember(ctx context.Context, membership Membership, userID string, orgs []string) (bool, error) {
	if bound, _, _ := authz.CredentialRefusal(ctx); bound != "" {
		ctx = authz.WithCredentialOrg(ctx, bound)
	}
	ctx, cancel := context.WithTimeout(ctx, allowedForUserTimeout)
	defer cancel()
	var firstErr error
	for _, orgID := range orgs {
		if err := ctx.Err(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			break
		}
		member, err := memberOf(ctx, membership, userID, orgID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if member {
			return true, nil
		}
	}
	return false, firstErr
}
