// Copyright (c) 2026 Reliant Labs
package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countedMembership struct {
	err            error
	asks, defaults int
}

func (m *countedMembership) IsMember(_ context.Context, _, orgID string) (bool, bool, error) {
	m.asks++
	return orgID == "home", true, m.err
}

func (m *countedMembership) DefaultOrg(context.Context, string) (string, error) {
	m.defaults++
	return "home", m.err
}

func TestWithMembershipOnce_AsksOncePerOrgAndRemembersFailures(t *testing.T) {
	for _, err := range []error{nil, errors.New("down")} {
		m := &countedMembership{err: err}
		ctx := WithMembershipOnce(WithMembership(context.Background(), m))
		for range 3 {
			for _, org := range []string{"home", "acme"} {
				member, ok, got := membershipOf(ctx).IsMember(ctx, "alice", org)
				assert.Equal(t, org == "home", member)
				assert.True(t, ok)
				assert.Equal(t, err, got)
			}
			def, got := membershipOf(ctx).(defaultOrgs).DefaultOrg(ctx, "alice")
			assert.Equal(t, "home", def)
			assert.Equal(t, err, got)
		}
		assert.Equal(t, 2, m.asks)
		assert.Equal(t, 1, m.defaults)
		_, _, _ = membershipOf(ctx).IsMember(ctx, "bob", "home")
		assert.Equal(t, 3, m.asks, "another user's answer is their own")
	}
}

// A membership that names no default org must not come to look like one that does.
func TestWithMembershipOnce_AddsNothing(t *testing.T) {
	ctx := WithMembershipOnce(WithMembership(context.Background(), &grants{}))
	_, ok := membershipOf(ctx).(defaultOrgs)
	require.False(t, ok)
}
