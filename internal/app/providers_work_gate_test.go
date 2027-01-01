// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// grantStore is a token authority that holds no entitlements, as the
// self-hosted stores do. Its Authority is nil: the gate calls none of it.
type grantStore struct{ tokenauthority.Authority }

// grantingStore is control-plane's: it answers which orgs hold a feature, the
// same way for every feature asked, and records what was asked.
type grantingStore struct {
	tokenauthority.Authority
	orgs  []string
	err   error
	asked []string
}

func (s *grantingStore) ResolveEntitledOrgs(_ context.Context, feature string) ([]string, error) {
	s.asked = append(s.asked, feature)
	return s.orgs, s.err
}

// Work comes from control-plane's entitlements and fails closed. Nothing about
// that source changes any other feature: GTM answers from the deployment's own
// settings whether the source is absent, failing or granting everything.
func TestNewFeatureGateWorkIsEntitledAndNothingElseIs(t *testing.T) {
	ctx := context.Background()
	resolver := orgs.New(gtmMembers{})
	for name, tc := range map[string]struct {
		authority  tokenauthority.Authority
		membership *orgs.Resolver
		work       bool
	}{
		"no token authority":            {membership: resolver},
		"a store with no entitlements":  {authority: grantStore{}, membership: resolver},
		"the entitlement ask fails":     {authority: &grantingStore{orgs: []string{gtmTestOrg}, err: errors.New("control plane is down")}, membership: resolver},
		"granted to nobody":             {authority: &grantingStore{}, membership: resolver},
		"granted to another org":        {authority: &grantingStore{orgs: []string{"org-other"}}, membership: resolver},
		"granted to this org":           {authority: &grantingStore{orgs: []string{gtmTestOrg}}, membership: resolver, work: true},
		"granted, but no organizations": {authority: &grantingStore{orgs: []string{gtmTestOrg}}},
	} {
		for _, gtm := range []struct {
			name string
			cfg  *configv1.GtmConfig
			on   bool
		}{
			{name: "gtm listed", cfg: gtmConfig(gtmTestOrg), on: true},
			{name: "gtm unset", cfg: &configv1.GtmConfig{}},
		} {
			t.Run(name+", "+gtm.name, func(t *testing.T) {
				gate, err := NewFeatureGate(FeatureGateDeps{Gtm: gtm.cfg, Membership: tc.membership, Authority: tc.authority})
				require.NoError(t, err)

				// GTM needs organizations too, whatever grants them.
				gtmOn := gtm.on && tc.membership != nil
				for feature, want := range map[featuregate.Feature]bool{
					featuregate.Work:   tc.work,
					featuregate.GTM:    gtmOn,
					featuregate.Wait:   false,
					featuregate.Engine: false,
				} {
					got, err := gate.Allowed(ctx, feature, gtmTestUser, gtmTestOrg)
					require.NoError(t, err, feature)
					assert.Equal(t, want, got, "Allowed %s", feature)

					got, err = gate.AllowedForUser(ctx, feature, gtmTestUser)
					require.NoError(t, err, feature)
					assert.Equal(t, want, got, "AllowedForUser %s", feature)

					got, err = gate.Allowed(ctx, feature, gtmOtherUser, gtmTestOrg)
					require.NoError(t, err, feature)
					assert.False(t, got, "a non-member is never allowed %s", feature)
				}
				if s, ok := tc.authority.(*grantingStore); ok {
					for _, asked := range s.asked {
						assert.Equal(t, string(featuregate.Work), asked, "only work is asked of control-plane")
					}
				}
			})
		}
	}
}
