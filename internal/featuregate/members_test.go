// Copyright (c) 2026 Reliant Labs

package featuregate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

var _ featuregate.DefaultOrgs = defaultOrgMembership{}

func membersGate(m *fakeMembership, defaults map[string]string) featuregate.Gate {
	return featuregate.NewMembers(m, defaultOrgMembership{fakeMembership: m, defaults: defaults})
}

// A Public feature is on for every live member of every org, with no grant, and
// for nobody else.
func TestMembersGateAllowed(t *testing.T) {
	members := map[string]bool{member + "/" + otherOrg: true}
	for _, tc := range []struct {
		name    string
		m       *fakeMembership
		feature featuregate.Feature
		user    string
		org     string
		want    bool
		wantErr bool
	}{
		{name: "a live member", m: &fakeMembership{members: members}, feature: featuregate.Work, user: member, org: otherOrg, want: true},
		{name: "a non-member", m: &fakeMembership{members: members}, feature: featuregate.Work, user: outsider, org: otherOrg},
		{name: "a member of another org", m: &fakeMembership{members: members}, feature: featuregate.Work, user: member, org: secondOrg},
		{name: "no user", m: &fakeMembership{members: members}, feature: featuregate.Work, org: otherOrg},
		{name: "no org", m: &fakeMembership{members: members}, feature: featuregate.Work, user: member},
		{name: "a deployment with no orgs", m: &fakeMembership{noOrgs: true}, feature: featuregate.Work, user: member, org: otherOrg},
		{name: "a membership outage", m: &fakeMembership{err: errors.New("down")}, feature: featuregate.Work, user: member, org: otherOrg, wantErr: true},
		{name: "a feature that is not Public", m: &fakeMembership{members: members}, feature: featuregate.GTM, user: member, org: otherOrg},
		{name: "nor Engine", m: &fakeMembership{members: members}, feature: featuregate.Engine, user: member, org: otherOrg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := membersGate(tc.m, nil).Allowed(context.Background(), tc.feature, tc.user, tc.org)
			assert.Equal(t, tc.wantErr, err != nil, "err = %v", err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// With no org named, the answer is about the credential's org, else the user's
// default one, checked for live membership.
func TestMembersGateAllowedForUser(t *testing.T) {
	members := map[string]bool{member + "/" + otherOrg: true}
	defaults := map[string]string{member: otherOrg, outsider: otherOrg}
	ask := func(ctx context.Context, m *fakeMembership, f featuregate.Feature, user string) (bool, error) {
		return membersGate(m, defaults).AllowedForUser(ctx, f, user)
	}
	ctx := context.Background()

	got, err := ask(ctx, &fakeMembership{members: members}, featuregate.Work, member)
	require.NoError(t, err)
	assert.True(t, got, "a member of their default org")

	for name, tc := range map[string]struct {
		feature featuregate.Feature
		user    string
		ctx     context.Context
	}{
		"no user":                           {feature: featuregate.Work, ctx: ctx},
		"a feature that is not Public":      {feature: featuregate.GTM, user: member, ctx: ctx},
		"a default org they have left":      {feature: featuregate.Work, user: outsider, ctx: ctx},
		"no default org":                    {feature: featuregate.Work, user: "user-no-org", ctx: ctx},
		"a credential of an org not theirs": {feature: featuregate.Work, user: member, ctx: authz.WithCredentialOrg(ctx, secondOrg)},
	} {
		got, err := ask(tc.ctx, &fakeMembership{members: members}, tc.feature, tc.user)
		require.NoError(t, err, name)
		assert.False(t, got, name)
	}

	// A credential bound to an org the user is in answers for that org, and
	// records no refusal of another.
	bound := authz.WithCredentialOrg(ctx, secondOrg)
	got, err = ask(bound, &fakeMembership{members: map[string]bool{member + "/" + secondOrg: true}}, featuregate.Work, member)
	require.NoError(t, err)
	assert.True(t, got)
	_, refused, _ := authz.CredentialRefusal(bound)
	assert.Empty(t, refused)

	_, err = ask(ctx, &fakeMembership{err: errors.New("down")}, featuregate.Work, member)
	require.Error(t, err)

	got, err = featuregate.NewMembers(&fakeMembership{members: members}, failingDefaults{}).AllowedForUser(ctx, featuregate.Work, member)
	require.Error(t, err)
	assert.False(t, got)
}

type failingDefaults struct{}

func (failingDefaults) DefaultOrg(context.Context, string) (string, error) {
	return "", errors.New("control plane unreachable")
}

func TestMembersGateBoundsTheMembershipCheck(t *testing.T) {
	featuregate.SetTimeoutsForTest(t, 20*time.Millisecond, 50*time.Millisecond)
	got, err := membersGate(&fakeMembership{block: true}, nil).Allowed(context.Background(), featuregate.Work, member, otherOrg)
	require.Error(t, err)
	assert.False(t, got)
}

func TestNewMembersFailsClosed(t *testing.T) {
	m := &fakeMembership{members: map[string]bool{member + "/" + otherOrg: true}}
	for name, gate := range map[string]featuregate.Gate{
		"no membership": featuregate.NewMembers(nil, failingDefaults{}),
		"no defaults":   featuregate.NewMembers(m, nil),
	} {
		got, err := gate.Allowed(context.Background(), featuregate.Work, member, otherOrg)
		require.NoError(t, err, name)
		assert.False(t, got, name)
	}
}

func TestPublicFeatures(t *testing.T) {
	assert.True(t, featuregate.IsPublic(featuregate.Work))
	for _, f := range []featuregate.Feature{featuregate.GTM, featuregate.Engine, featuregate.Wait, ""} {
		assert.False(t, featuregate.IsPublic(f), f)
	}
}
