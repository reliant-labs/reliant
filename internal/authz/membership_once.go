// Copyright (c) 2026 Reliant Labs
package authz

import (
	"context"
	"sync"
)

// WithMembershipOnce returns ctx with its membership asked at most once per
// user and org, a failure remembered like an answer. For a request that decides
// many rows: during a control-plane outage, which no resolver caches, each row
// would otherwise ask again. Keep it to the one request; it never expires. It
// answers membership and default orgs only, not the roles or scopes a resolver
// may also know.
func WithMembershipOnce(ctx context.Context) context.Context {
	m := membershipOf(ctx)
	if m == nil {
		return ctx
	}
	once := &membershipOnce{Membership: m, members: map[[2]string]memberAnswer{}}
	if defaults, ok := m.(defaultOrgs); ok {
		// Only a membership that names default orgs may look like one.
		return WithMembership(ctx, &membershipOnceDefaults{membershipOnce: once, of: defaults, orgs: map[string]defaultAnswer{}})
	}
	return WithMembership(ctx, once)
}

type memberAnswer struct {
	member, ok bool
	err        error
}

type membershipOnce struct {
	Membership
	mu      sync.Mutex
	members map[[2]string]memberAnswer
}

// IsMember implements Membership.
func (m *membershipOnce) IsMember(ctx context.Context, userID, orgID string) (bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]string{userID, orgID}
	a, asked := m.members[key]
	if !asked {
		a.member, a.ok, a.err = m.Membership.IsMember(ctx, userID, orgID)
		m.members[key] = a
	}
	return a.member, a.ok, a.err
}

type defaultAnswer struct {
	org string
	err error
}

type membershipOnceDefaults struct {
	*membershipOnce
	of   defaultOrgs
	orgs map[string]defaultAnswer
}

// DefaultOrg implements defaultOrgs.
func (m *membershipOnceDefaults) DefaultOrg(ctx context.Context, userID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, asked := m.orgs[userID]
	if !asked {
		a.org, a.err = m.of.DefaultOrg(ctx, userID)
		m.orgs[userID] = a
	}
	return a.org, a.err
}
