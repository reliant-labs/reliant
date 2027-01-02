// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"slices"

	"github.com/reliant-labs/reliant/internal/authz"
)

// Public are the features every organization is offered: their live members
// use them with no grant (NewMembers), and surfaces that know no caller (the
// public tool reference, workflow validation) name their tools. A deployment
// can still refuse one (no orgs, or the feature's off switch), so a caller's
// own surfaces ask the Gate.
var Public = []Feature{Work}

// IsPublic reports whether f is one of Public.
func IsPublic(f Feature) bool { return slices.Contains(Public, f) }

// NewMembers returns the Gate of the Public features: on for every org, for
// its live members only. A feature outside Public is never on. A nil
// membership or defaults gives a Gate that allows nothing.
func NewMembers(membership Membership, defaults DefaultOrgs) Gate {
	if membership == nil || defaults == nil {
		return DenyAll()
	}
	return &membersGate{membership: membership, defaults: defaults}
}

type membersGate struct {
	membership Membership
	defaults   DefaultOrgs
}

func (g *membersGate) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	if userID == "" || orgID == "" || !IsPublic(f) {
		return false, nil
	}
	return memberOf(ctx, g.membership, userID, orgID)
}

// AllowedForUser asks about one org: the credential's when it is bound to one,
// else the user's default org. Everyone who belongs to some org has a default
// one, so this never has to walk their orgs.
func (g *membersGate) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	if userID == "" || !IsPublic(f) {
		return false, nil
	}
	orgID, bound := authz.CredentialOrg(ctx)
	if !bound {
		askCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		var err error
		if orgID, err = g.defaults.DefaultOrg(askCtx, userID); err != nil || orgID == "" {
			return false, err
		}
	}
	return anyMember(ctx, g.membership, userID, []string{orgID})
}
