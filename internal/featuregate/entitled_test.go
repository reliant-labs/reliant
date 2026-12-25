// Copyright (c) 2026 Reliant Labs

package featuregate_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/authz"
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

func TestEntitledGateEndUserAdmissionPreservesConfinement(t *testing.T) {
	members := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + otherOrg: true}}
	ctx := authz.WithEndUser(authz.WithCredentialOrg(context.Background(), tenantZero), "end-user")
	gate := featuregate.NewEntitled(entitledSource(nil, tenantZero, otherOrg), members)
	allowed, err := gate.Allowed(ctx, featuregate.Engine, member, tenantZero)
	require.NoError(t, err)
	require.True(t, allowed)
	require.ErrorIs(t, authz.OrgMemberDenial(authz.WithMembership(ctx, members), member, tenantZero), authz.ErrDenied)
	allowed, err = gate.Allowed(ctx, featuregate.Engine, member, otherOrg)
	require.NoError(t, err)
	require.False(t, allowed)
	allowed, err = gate.Allowed(ctx, featuregate.Engine, outsider, tenantZero)
	require.NoError(t, err)
	require.False(t, allowed)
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

// accesstokenclient.Service is the entitled-orgs source internal/app hands New.
var _ featuregate.EntitledOrgs = (accesstokenclient.Service)(nil)

const entitledOrg = "org-entitled"

// fakeEntitled answers control-plane's ResolveEntitledOrgs from a fixed list;
// err, when set, is the outage every call returns, and block waits for the
// context to end.
type fakeEntitled struct {
	mu    sync.Mutex
	orgs  map[string][]string
	err   error
	block bool
	calls int
	asked []string
}

func (f *fakeEntitled) ResolveEntitledOrgs(ctx context.Context, feature string) ([]string, error) {
	f.mu.Lock()
	f.calls++
	f.asked = append(f.asked, feature)
	f.mu.Unlock()
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.orgs[feature], nil
}

func (f *fakeEntitled) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func grants(orgs ...string) *fakeEntitled {
	return &fakeEntitled{orgs: map[string][]string{"gtm": orgs}}
}

// GTM is on in an org that holds the gtm entitlement OR is in the deprecated
// list, for its live members only; an entitlement outage costs the orgs the
// list does not name their GTM, and never a listed org.
func TestGateAllowedEntitlementOrList(t *testing.T) {
	ctx := context.Background()
	members := func() *fakeMembership {
		return &fakeMembership{members: map[string]bool{
			member + "/" + tenantZero:  true,
			member + "/" + entitledOrg: true,
			member + "/" + otherOrg:    true,
		}}
	}
	outage := &fakeEntitled{err: errors.New("control plane unreachable")}
	cases := []struct {
		name      string
		list      []string
		entitled  featuregate.EntitledOrgs
		user, org string
		want      bool
		wantErr   bool
	}{
		{name: "entitlement only", entitled: grants(entitledOrg), user: member, org: entitledOrg, want: true},
		{name: "list only", list: []string{tenantZero}, entitled: grants(), user: member, org: tenantZero, want: true},
		{name: "list only, no entitled source", list: []string{tenantZero}, user: member, org: tenantZero, want: true},
		{name: "both", list: []string{tenantZero}, entitled: grants(tenantZero), user: member, org: tenantZero, want: true},
		{name: "neither", list: []string{tenantZero}, entitled: grants(entitledOrg), user: member, org: otherOrg},
		{name: "neither, empty list", entitled: grants(entitledOrg), user: member, org: otherOrg},
		{name: "entitled non-member", entitled: grants(entitledOrg), user: outsider, org: entitledOrg},
		{name: "listed non-member", list: []string{tenantZero}, entitled: grants(), user: outsider, org: tenantZero},
		{name: "entitlement outage, unlisted org", entitled: outage, user: member, org: entitledOrg, wantErr: true},
		{name: "entitlement outage, listed org", list: []string{tenantZero}, entitled: outage, user: member, org: tenantZero, want: true},
		{name: "control plane without entitlements", entitled: &fakeEntitled{err: fmt.Errorf("%w: ResolveEntitledOrgs: 404", accesstokenclient.ErrUnsupported)}, user: member, org: entitledOrg},
		{name: "control plane without entitlements, listed org", list: []string{tenantZero}, entitled: &fakeEntitled{err: accesstokenclient.ErrUnsupported}, user: member, org: tenantZero, want: true},
		{name: "untrimmed entitled org", entitled: grants(" " + entitledOrg + " "), user: member, org: entitledOrg, want: true},
		{name: "empty org id", entitled: grants(entitledOrg), user: member, org: ""},
		{name: "empty user id", entitled: grants(entitledOrg), user: "", org: entitledOrg},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := featuregate.New(gtmConfig(tc.list...), members(), tc.entitled)
			got, err := gate.Allowed(ctx, featuregate.GTM, tc.user, tc.org)
			if tc.wantErr {
				require.ErrorIs(t, err, featuregate.ErrEntitlementsUnavailable)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("no membership denies an entitled org", func(t *testing.T) {
		got, err := featuregate.New(nil, nil, grants(entitledOrg)).Allowed(ctx, featuregate.GTM, member, entitledOrg)
		require.NoError(t, err)
		assert.False(t, got)
	})
	t.Run("membership outage denies an entitled org", func(t *testing.T) {
		got, err := featuregate.New(nil, &fakeMembership{err: errors.New("down")}, grants(entitledOrg)).Allowed(ctx, featuregate.GTM, member, entitledOrg)
		require.Error(t, err)
		assert.False(t, got)
	})
}

// Membership is asked before the entitlements, so a refusal reveals nothing
// about which orgs are entitled: a non-member never causes an entitlement
// read, and a listed org never needs one.
func TestGateEntitlementsAskedOnlyForAMemberOfAnUnlistedOrg(t *testing.T) {
	ctx := context.Background()
	m := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + entitledOrg: true}}
	e := grants(entitledOrg)
	gate := featuregate.New(gtmConfig(tenantZero), m, e)

	got, err := gate.Allowed(ctx, featuregate.GTM, outsider, entitledOrg)
	require.NoError(t, err)
	assert.False(t, got)
	got, err = gate.Allowed(ctx, featuregate.GTM, member, tenantZero)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Zero(t, e.callCount(), "neither a non-member nor a listed org reads the entitlements")

	got, err = gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, []string{"gtm"}, e.asked, "the entitlement key is the feature")

	// A feature no entitlement turns on is never asked about.
	got, err = gate.Allowed(ctx, "other", member, entitledOrg)
	require.NoError(t, err)
	assert.False(t, got)
	assert.Equal(t, 1, e.callCount())
}

// The entitled orgs are read once per EntitledCacheTTL; an outage is never
// cached (the next check asks again), and a control plane without
// entitlements is an answer, cached like one.
func TestGateEntitledCache(t *testing.T) {
	ctx := context.Background()
	m := &fakeMembership{members: map[string]bool{member + "/" + entitledOrg: true}}
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("answers are cached for the TTL", func(t *testing.T) {
		e := grants(entitledOrg)
		gate := featuregate.NewWithClockForTest(nil, m, e, clock)
		for range 3 {
			got, err := gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
			require.NoError(t, err)
			assert.True(t, got)
		}
		assert.Equal(t, 1, e.callCount())

		// A revoke reaches the gate once the TTL passes.
		e.mu.Lock()
		e.orgs["gtm"] = nil
		e.mu.Unlock()
		now = now.Add(featuregate.EntitledCacheTTL)
		got, err := gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
		require.NoError(t, err)
		assert.False(t, got)
		assert.Equal(t, 2, e.callCount())
	})

	t.Run("an outage is not cached", func(t *testing.T) {
		e := &fakeEntitled{err: errors.New("down"), orgs: map[string][]string{"gtm": {entitledOrg}}}
		gate := featuregate.NewWithClockForTest(nil, m, e, clock)
		_, err := gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
		require.ErrorIs(t, err, featuregate.ErrEntitlementsUnavailable)
		e.mu.Lock()
		e.err = nil
		e.mu.Unlock()
		got, err := gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
		require.NoError(t, err)
		assert.True(t, got, "the check after the outage asks again")
		assert.Equal(t, 2, e.callCount())
	})

	t.Run("no entitlements at control-plane is cached", func(t *testing.T) {
		e := &fakeEntitled{err: accesstokenclient.ErrUnsupported}
		gate := featuregate.NewWithClockForTest(nil, m, e, clock)
		for range 2 {
			got, err := gate.Allowed(ctx, featuregate.GTM, member, entitledOrg)
			require.NoError(t, err)
			assert.False(t, got)
		}
		assert.Equal(t, 1, e.callCount())
	})
}

// AllowedForUser asks the listed orgs and the entitled ones; an entitlement
// outage does not hide a yes from a listed org, and with no yes it is the
// error.
func TestGateAllowedForUserEntitled(t *testing.T) {
	ctx := context.Background()
	outage := func() *fakeEntitled { return &fakeEntitled{err: errors.New("down")} }
	cases := []struct {
		name     string
		list     []string
		entitled featuregate.EntitledOrgs
		members  map[string]bool
		want     bool
		wantErr  bool
	}{
		{name: "member of an entitled org", entitled: grants(entitledOrg), members: map[string]bool{member + "/" + entitledOrg: true}, want: true},
		{name: "member of a listed org", list: []string{tenantZero}, entitled: grants(entitledOrg), members: map[string]bool{member + "/" + tenantZero: true}, want: true},
		{name: "member of neither", list: []string{tenantZero}, entitled: grants(entitledOrg), members: map[string]bool{member + "/" + otherOrg: true}},
		{name: "outage, member of a listed org", list: []string{tenantZero}, entitled: outage(), members: map[string]bool{member + "/" + tenantZero: true}, want: true},
		{name: "outage, member of no listed org", list: []string{tenantZero}, entitled: outage(), members: map[string]bool{member + "/" + entitledOrg: true}, wantErr: true},
		{name: "outage, no list", entitled: outage(), members: map[string]bool{member + "/" + entitledOrg: true}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := featuregate.New(gtmConfig(tc.list...), &fakeMembership{members: tc.members}, tc.entitled)
			got, err := gate.AllowedForUser(ctx, featuregate.GTM, member)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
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

// A read of the entitled orgs that does not answer in time is "no", with the
// outage as the error (the fake blocks until its context ends, so returning
// at all proves the bound), and a listed org is still admitted.
func TestGateEntitlementTimeout(t *testing.T) {
	featuregate.SetTimeoutsForTest(t, 20*time.Millisecond, 50*time.Millisecond)
	m := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true, member + "/" + entitledOrg: true}}
	e := &fakeEntitled{block: true}
	gate := featuregate.New(gtmConfig(tenantZero), m, e)

	got, err := gate.Allowed(context.Background(), featuregate.GTM, member, entitledOrg)
	assert.False(t, got)
	require.ErrorIs(t, err, featuregate.ErrEntitlementsUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	got, err = gate.AllowedForUser(context.Background(), featuregate.GTM, member)
	require.NoError(t, err)
	assert.True(t, got, "the listed org answers despite the entitlement read timing out")
}

// A caller deadline shorter than an entitlement read must not prevent an
// immediately verifiable legacy-listed member from being admitted.
func TestGateListedMemberBeforeBlockedEntitlementRead(t *testing.T) {
	featuregate.SetTimeoutsForTest(t, time.Second, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	m := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true}}
	e := &fakeEntitled{block: true}
	gate := featuregate.New(gtmConfig(tenantZero), m, e)

	got, err := gate.AllowedForUser(ctx, featuregate.GTM, member)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, 1, m.calls)
	assert.Zero(t, e.callCount(), "listed admission must not attempt the blocked entitlement read")
}

// New allows nothing without a membership, and nothing when it has neither a
// list nor an entitled source.
func TestNewFailsClosed(t *testing.T) {
	ctx := context.Background()
	m := &fakeMembership{members: map[string]bool{member + "/" + tenantZero: true}}
	for name, gate := range map[string]featuregate.Gate{
		"no membership":            featuregate.New(gtmConfig(tenantZero), nil, grants(tenantZero)),
		"no list, no entitlements": featuregate.New(gtmConfig(), m, nil),
		"nil config, no source":    featuregate.New(nil, m, nil),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := gate.Allowed(ctx, featuregate.GTM, member, tenantZero)
			require.NoError(t, err)
			assert.False(t, got)
			got, err = gate.AllowedForUser(ctx, featuregate.GTM, member)
			require.NoError(t, err)
			assert.False(t, got)
		})
	}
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
