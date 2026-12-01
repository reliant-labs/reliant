// Copyright (c) 2026 Reliant Labs

package featuregate_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

// *accesstokenclient.Client is the source internal/app hands NewEntitled.
var _ featuregate.EntitledOrgs = (*accesstokenclient.Client)(nil)

func entitledSource(err error, orgs ...string) *featuregate.MockEntitledOrgs {
	return &featuregate.MockEntitledOrgs{ResolveEntitledOrgsFunc: func(_ context.Context, feature string) ([]string, error) {
		if err != nil {
			return nil, err
		}
		if feature != string(featuregate.Engine) {
			return nil, nil
		}
		return orgs, nil
	}}
}

func TestEntitledGateAllowed(t *testing.T) {
	ctx := context.Background()
	members := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + otherOrg: true}}
	for _, tc := range []struct {
		name       string
		source     featuregate.EntitledOrgs
		membership featuregate.Membership
		user, org  string
		want       bool
		wantErr    bool
	}{
		{name: "granted org, member", source: entitledSource(nil, tenantZero), membership: members, user: member, org: tenantZero, want: true},
		{name: "granted org, non-member", source: entitledSource(nil, tenantZero), membership: members, user: outsider, org: tenantZero},
		{name: "member of an org not granted", source: entitledSource(nil, tenantZero), membership: members, user: member, org: otherOrg},
		{name: "no org granted", source: entitledSource(nil), membership: members, user: member, org: tenantZero},
		{name: "control plane predates the rpc", source: entitledSource(fmt.Errorf("%w: x", accesstokenclient.ErrUnsupported)), membership: members, user: member, org: tenantZero},
		{name: "control plane does not know the feature", source: entitledSource(fmt.Errorf("%w: x", accesstokenclient.ErrUnknownFeature)), membership: members, user: member, org: tenantZero},
		{name: "control plane down", source: entitledSource(errors.New("connection refused")), membership: members, user: member, org: tenantZero},
		{name: "membership outage", source: entitledSource(nil, tenantZero), membership: &fakeMembership{err: errors.New("down")}, user: member, org: tenantZero, wantErr: true},
		{name: "no source", source: nil, membership: members, user: member, org: tenantZero},
		{name: "no membership", source: entitledSource(nil, tenantZero), membership: nil, user: member, org: tenantZero},
		{name: "empty org", source: entitledSource(nil, tenantZero), membership: members, user: member, org: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := featuregate.NewEntitled(tc.source, tc.membership)
			got, err := gate.Allowed(ctx, featuregate.Engine, tc.user, tc.org)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// The grants are read once per TTL, not per call; a grant of another feature
// is not this one's.
func TestEntitledGateCachesAndKeepsFeaturesApart(t *testing.T) {
	ctx := context.Background()
	src := entitledSource(nil, tenantZero)
	gate := featuregate.NewEntitled(src, &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true}})
	for range 3 {
		ok, err := gate.Allowed(ctx, featuregate.Engine, member, tenantZero)
		require.NoError(t, err)
		require.True(t, ok)
	}
	require.Len(t, src.ResolveEntitledOrgsCalls(), 1)
	ok, err := gate.Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.NoError(t, err)
	require.False(t, ok, "Engine's grant is not GTM's")

	ok, err = gate.AllowedForUser(ctx, featuregate.Engine, member)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = gate.AllowedForUser(ctx, featuregate.Engine, outsider)
	require.NoError(t, err)
	require.False(t, ok)
}

// The org-only answer reads the same grants with no person: an org holds a
// feature or it does not, and every failure is "no".
func TestOrgEntitlements(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		source  featuregate.EntitledOrgs
		feature featuregate.Feature
		org     string
		want    bool
	}{
		{name: "granted org", source: entitledSource(nil, tenantZero), feature: featuregate.Engine, org: tenantZero, want: true},
		{name: "org not granted", source: entitledSource(nil, tenantZero), feature: featuregate.Engine, org: otherOrg},
		{name: "another feature's grant", source: entitledSource(nil, tenantZero), feature: featuregate.GTM, org: tenantZero},
		{name: "control plane predates the rpc", source: entitledSource(fmt.Errorf("%w: x", accesstokenclient.ErrUnsupported)), feature: featuregate.Engine, org: tenantZero},
		{name: "control plane down", source: entitledSource(errors.New("connection refused")), feature: featuregate.Engine, org: tenantZero},
		{name: "no source", source: nil, feature: featuregate.Engine, org: tenantZero},
		{name: "empty org", source: entitledSource(nil, tenantZero), feature: featuregate.Engine, org: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := featuregate.NewOrgEntitlements(tc.source).OrgEntitled(ctx, tc.feature, tc.org)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
