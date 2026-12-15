// Copyright (c) 2026 Reliant Labs

package featuregate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

// optIns is the orgs whose admins turned GTM on; err is an outage.
type listedOptIns struct {
	*featuregate.MockOptIns
	orgs []string
	err  error
}

func (s *listedOptIns) OptedInOrgs(context.Context, featuregate.Feature) ([]string, error) {
	return s.orgs, s.err
}

func optIns(err error, orgs ...string) *listedOptIns {
	on := map[string]bool{}
	for _, o := range orgs {
		on[o] = true
	}
	return &listedOptIns{orgs: orgs, err: err, MockOptIns: &featuregate.MockOptIns{OptedInFunc: func(_ context.Context, f featuregate.Feature, orgID string) (bool, error) {
		if err != nil {
			return false, err
		}
		return f == featuregate.GTM && on[orgID], nil
	}}}
}

// defaultOrgMembership is fakeMembership that also names each user's default
// org (featuregate.DefaultOrgs).
type defaultOrgMembership struct {
	*fakeMembership
	defaults map[string]string
}

func (d defaultOrgMembership) DefaultOrg(_ context.Context, userID string) (string, error) {
	return d.defaults[userID], nil
}

func TestOptInGateAllowed(t *testing.T) {
	ctx := context.Background()
	members := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + otherOrg: true}}
	down := errors.New("database down")
	for name, tc := range map[string]struct {
		gate      featuregate.Gate
		f         featuregate.Feature
		user, org string
		want      bool
		wantErr   error
	}{
		"a member of an org that turned it on": {gate: featuregate.NewOptIn(optIns(nil, tenantZero), members), f: featuregate.GTM, user: member, org: tenantZero, want: true},
		"an org that did not":                  {gate: featuregate.NewOptIn(optIns(nil, tenantZero), members), f: featuregate.GTM, user: member, org: otherOrg},
		"a non-member of an org that did":      {gate: featuregate.NewOptIn(optIns(nil, tenantZero), members), f: featuregate.GTM, user: outsider, org: tenantZero},
		"a feature that is not self-serve":     {gate: featuregate.NewOptIn(optIns(nil, tenantZero), members), f: featuregate.Engine, user: member, org: tenantZero},
		"an outage is no, with its error":      {gate: featuregate.NewOptIn(optIns(down), members), f: featuregate.GTM, user: member, org: tenantZero, wantErr: down},
		"no source":                            {gate: featuregate.NewOptIn(nil, members), f: featuregate.GTM, user: member, org: tenantZero},
		"no membership":                        {gate: featuregate.NewOptIn(optIns(nil, tenantZero), nil), f: featuregate.GTM, user: member, org: tenantZero},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.gate.Allowed(ctx, tc.f, tc.user, tc.org)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// The switch is asked only after membership: a non-member never reaches it.
func TestOptInGateAsksMembershipFirst(t *testing.T) {
	src := optIns(nil, tenantZero)
	got, err := featuregate.NewOptIn(src, &fakeMembership{}).Allowed(context.Background(), featuregate.GTM, outsider, tenantZero)
	require.NoError(t, err)
	assert.False(t, got)
	assert.Empty(t, src.OptedInCalls())
}

func TestOptInGateAllowedForUserFindsAnyEnabledOrg(t *testing.T) {
	ctx := context.Background()
	members := defaultOrgMembership{
		fakeMembership: &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + otherOrg: true}},
		defaults:       map[string]string{member: tenantZero},
	}
	got, err := featuregate.NewOptIn(optIns(nil, tenantZero), members).AllowedForUser(ctx, featuregate.GTM, member)
	require.NoError(t, err)
	assert.True(t, got)

	// The default org is off, but another live membership is enabled.
	gate := featuregate.NewOptIn(optIns(nil, otherOrg), members)
	got, err = gate.AllowedForUser(ctx, featuregate.GTM, member)
	require.NoError(t, err)
	assert.True(t, got)

	// Discovery must not bypass credential binding or record a candidate's refusal.
	bound := authz.WithCredentialOrg(ctx, tenantZero)
	got, err = gate.AllowedForUser(bound, featuregate.GTM, member)
	require.NoError(t, err)
	assert.False(t, got)
	_, refused, _ := authz.CredentialRefusal(bound)
	assert.Empty(t, refused)

	got, err = gate.AllowedForUser(ctx, featuregate.GTM, outsider)
	require.NoError(t, err)
	assert.False(t, got)
}

func TestAnyOf(t *testing.T) {
	ctx := context.Background()
	down := errors.New("down")
	yes := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return true, nil }}
	no := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return false, nil }}
	broken := &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return false, down }}

	got, err := featuregate.AnyOf(broken, yes).Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.NoError(t, err, "an outage of one gate does not hide another's yes")
	assert.True(t, got)

	got, err = featuregate.AnyOf(no, broken).Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.ErrorIs(t, err, down)
	assert.False(t, got)

	unasked := &featuregate.MockGate{}
	got, err = featuregate.AnyOf(yes, unasked).Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Zero(t, unasked.CallCount("Allowed"), "the first yes stops the asking")

	got, err = featuregate.AnyOf().Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.NoError(t, err)
	assert.False(t, got)
}
