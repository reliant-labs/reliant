// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"slices"
)

// SelfServe are the features an org's owners or admins may turn on for the
// org themselves, on a deployment that offers it (GtmConfig.all_orgs for
// GTM). Engine is not one: only staff grant it.
var SelfServe = []Feature{GTM}

// NewOptIn returns the Gate of the self-serve switch: a feature in SelfServe
// is on in an org whose owners or admins turned it on (optIns), for the
// org's live members only. Membership is checked before the switch, as
// every Gate here does, so a refusal looks the same either way. A feature
// outside SelfServe is never on. A nil optIns or membership gives a Gate
// that allows nothing.
//
// AllowedForUser (CatalogService.ListTools, the one caller with no org) asks
// only the user's default org, when membership can name it (DefaultOrgs):
// the orgs that turned a feature on are not listed per user, and asking
// every one of them is a control-plane round trip each. A member of several
// orgs whose default one has not turned it on is told "no" there; every
// check that names an org (Allowed) is exact.
func NewOptIn(optIns OptIns, membership Membership) Gate {
	if optIns == nil || membership == nil {
		return DenyAll()
	}
	return &optInGate{optIns: optIns, membership: membership}
}

type optInGate struct {
	optIns     OptIns
	membership Membership
}

func (g *optInGate) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	if userID == "" || orgID == "" || !slices.Contains(SelfServe, f) {
		return false, nil
	}
	member, err := memberOf(ctx, g.membership, userID, orgID)
	if err != nil || !member {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	on, err := g.optIns.OptedIn(ctx, f, orgID)
	if err != nil {
		return false, err
	}
	return on, nil
}

func (g *optInGate) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	if userID == "" || !slices.Contains(SelfServe, f) {
		return false, nil
	}
	defaults, ok := g.membership.(DefaultOrgs)
	if !ok {
		return false, nil
	}
	askCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	orgID, err := defaults.DefaultOrg(askCtx, userID)
	cancel()
	if err != nil || orgID == "" {
		return false, err
	}
	// anyMember checks on a fork of the credential binding: a refusal of
	// an org the caller never named is not recorded on ctx.
	member, err := anyMember(ctx, g.membership, userID, []string{orgID})
	if err != nil || !member {
		return false, err
	}
	ctx, cancel = context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	return g.optIns.OptedIn(ctx, f, orgID)
}

// AnyOf returns the Gate that allows what any of gates allows, asked in
// order and stopping at the first yes. An error from one gate does not hide
// another's yes; with no yes, the first error is returned. A nil gate is
// skipped, and AnyOf of none allows nothing.
func AnyOf(gates ...Gate) Gate {
	var live []Gate
	for _, g := range gates {
		if g != nil {
			live = append(live, g)
		}
	}
	switch len(live) {
	case 0:
		return DenyAll()
	case 1:
		return live[0]
	}
	return anyOf(live)
}

type anyOf []Gate

func (a anyOf) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	return a.first(func(g Gate) (bool, error) { return g.Allowed(ctx, f, userID, orgID) })
}

func (a anyOf) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	return a.first(func(g Gate) (bool, error) { return g.AllowedForUser(ctx, f, userID) })
}

func (a anyOf) first(ask func(Gate) (bool, error)) (bool, error) {
	var errs []error
	for _, g := range a {
		ok, err := ask(g)
		if ok {
			return true, nil
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return false, errs[0]
	}
	return false, nil
}
