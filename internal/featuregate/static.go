// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"errors"
	"slices"

	"github.com/reliant-labs/reliant/internal/authz"
)

type staticGate struct {
	// features maps each enabled feature to its orgs, in config order.
	features   map[Feature][]string
	membership Membership
}

// memberOf is authz.OrgMemberDenial over membership, bounded by
// checkTimeout: so a credential bound to another org is refused here exactly
// as it is at every org resource. err is set only for an outage (or a check
// that ran out of time); any other refusal is (false, nil).
func memberOf(ctx context.Context, membership Membership, userID, orgID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	switch err := authz.OrgMemberDenial(authz.WithMembership(ctx, membership), userID, orgID); {
	case err == nil:
		return true, nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return false, err
	default:
		return false, nil
	}
}

// Allowed checks membership BEFORE the allowlist, so a refusal looks the same
// whether or not orgID is listed: a credential bound to another org is
// refused (and recorded as refused) for a listed and an unlisted org alike,
// and nothing about a refusal reveals which orgs have the feature. Callers
// should bound ctx; each check is bounded by checkTimeout regardless.
func (g *staticGate) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	if userID == "" || orgID == "" {
		return false, nil
	}
	member, err := memberOf(ctx, g.membership, userID, orgID)
	if err != nil || !member {
		return false, err
	}
	return slices.Contains(g.features[f], orgID), nil
}

// AllowedForUser asks, one entitled org at a time, the same check Allowed
// asks (so a credential bound to an unlisted org gets "no"), and stops at the
// first yes. The checks run on a fork of the credential binding: a refusal of
// a listed org the caller never named is not recorded on the caller's ctx,
// where the edge would report it, naming that org, on a later refusal of the
// same request. An outage on one org does not hide a yes from another; with no
// yes, the first outage is returned. Every check together is bounded by
// allowedForUserTimeout: once it passes, the orgs not yet asked are skipped
// and the answer is "no". Callers should bound ctx as well.
func (g *staticGate) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	return anyMember(ctx, g.membership, userID, g.features[f])
}

// anyMember reports whether userID is a live member of one of orgs, asking
// one org at a time and stopping at the first yes. The checks run on a fork
// of the credential binding (staticGate.AllowedForUser has why), and are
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
